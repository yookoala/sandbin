package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/http/httptest"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yookoala/sandbin/internal/version"
	"gopkg.in/yaml.v3"
)

type fakeBin struct {
	password    string
	title       string
	description string
	createdAt   string
}

type fakeFile struct {
	body      string
	updatedAt string
}

type fakeRecord struct {
	method string
	path   string
	body   string
	header http.Header
}

type fakeServer struct {
	apiKey     string
	bodyLimit  int64
	log        io.Writer
	createBody string

	unpack       bool
	putFail      int
	putFailBody  string
	putFailAfter int
	pageSize     int

	mu            sync.Mutex
	requests      int
	puts          int
	patches       int
	deletes       int
	failures      int
	listGets      []string
	inspectPaths  []string
	keyPaths      []string
	creates       []fakeRecord
	putRawQueries []string
	putPaths      []string
	deletePaths   []string
	deleteAuths   []string
	patchCalls    []fakeRecord
	bins          map[string]fakeBin
	files         map[string]fakeFile
}

func fakeCreatedAt(seq int) string {
	return time.Date(2026, 1, seq, 0, 0, 0, 0, time.UTC).Format(time.RFC3339)
}

const fakeFileUpdatedAt = "2026-01-01T12:00:00Z"

type fakeBinAnswer struct {
	Bin         string `json:"bin"`
	URL         string `json:"url"`
	Title       string `json:"title"`
	Description string `json:"description"`
	HasPassword bool   `json:"has_password"`
	CreatedAt   string `json:"created_at"`
}

func fakeBinJSON(hash string, b fakeBin) fakeBinAnswer {
	return fakeBinAnswer{
		Bin:         hash,
		URL:         "/" + hash + "/",
		Title:       b.title,
		Description: b.description,
		HasPassword: b.password != "",
		CreatedAt:   b.createdAt,
	}
}

func fakeCursor(createdAt, hash string) string {
	return base64.RawURLEncoding.EncodeToString([]byte(createdAt + "\x1f" + hash))
}

func writeFakeJSON(w http.ResponseWriter, status int, v any) {
	out, err := json.Marshal(v)
	if err != nil {
		http.Error(w, "could not answer", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	w.Write(append(out, '\n'))
}

func newFake(t *testing.T, apiKey string) *fakeServer {
	t.Helper()
	f := &fakeServer{apiKey: apiKey, bodyLimit: maxBodyBytes, bins: map[string]fakeBin{}, files: map[string]fakeFile{}}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	t.Setenv("SANDBIN_URL", srv.URL)
	t.Setenv("SANDBIN_API_KEY", apiKey)
	t.Setenv("SANDBIN_BIN_PASSWORD", "")
	t.Chdir(t.TempDir())
	return f
}

func newFakeAt(t *testing.T, apiKey string) (*fakeServer, string) {
	t.Helper()
	f := &fakeServer{apiKey: apiKey, bodyLimit: maxBodyBytes, bins: map[string]fakeBin{}, files: map[string]fakeFile{}}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	return f, srv.URL
}

func (f *fakeServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.requests++
	if r.Method == http.MethodPut {
		f.puts++
		f.putRawQueries = append(f.putRawQueries, r.URL.RawQuery)
		f.putPaths = append(f.putPaths, r.URL.Path)
	}
	if r.Method == http.MethodPatch {
		f.patches++
	}
	if r.Method == http.MethodDelete {
		f.deletes++
		f.deletePaths = append(f.deletePaths, r.URL.Path)
		user, _, ok := r.BasicAuth()
		if !ok {
			user = ""
		}
		f.deleteAuths = append(f.deleteAuths, user)
	}
	if r.URL.Path == "/api/key" {
		f.keyPaths = append(f.keyPaths, r.URL.Path)
	}
	if r.URL.Path == "/api/bins" && r.Method == http.MethodGet {
		f.listGets = append(f.listGets, r.URL.Path)
	}
	if strings.HasPrefix(r.URL.Path, "/api/bins/") && r.Method == http.MethodGet {
		f.inspectPaths = append(f.inspectPaths, r.URL.Path)
	}
	if f.log != nil {
		fmt.Fprintln(f.log, "request", r.Method)
	}

	if r.URL.Path == "/api/health" && r.Method == http.MethodGet {
		writeFakeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
		return
	}

	keyChecked := r.Method == http.MethodPost || r.Method == http.MethodPut ||
		r.Method == http.MethodPatch || r.Method == http.MethodDelete ||
		(r.Method == http.MethodGet && r.URL.Path == "/api/bins")
	if keyChecked && f.failures > 0 {
		f.failures++
		w.Header().Set("Retry-After", fmt.Sprintf("%d", 1800*f.failures))
		http.Error(w, "too many bad API keys", http.StatusTooManyRequests)
		return
	}
	if keyChecked && r.Header.Get("X-API-Key") != f.apiKey {
		f.failures++
		http.Error(w, "invalid API key", http.StatusForbidden)
		return
	}

	if r.URL.Path == "/api/key" {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte("{\"status\":\"ok\"}\n"))
		return
	}
	if r.URL.Path == "/api/bins" && r.Method == http.MethodPost {
		f.serveCreateBin(w, r)
		return
	}
	if r.URL.Path == "/api/bins" && r.Method == http.MethodGet {
		f.serveListBins(w, r)
		return
	}
	if hash, ok := strings.CutPrefix(r.URL.Path, "/api/bins/"); ok && hash != "" && !strings.Contains(hash, "/") {
		switch r.Method {
		case http.MethodGet:
			f.serveInspectBin(w, r, hash)
		case http.MethodPatch:
			f.servePatchBin(w, r, hash)
		case http.MethodDelete:
			f.serveDeleteBin(w, r, hash)
		default:
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		}
		return
	}

	if r.Method == http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	first, rest, found := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
	if !found || first == "" {
		http.Error(w, "unknown bin", http.StatusNotFound)
		return
	}
	bin, known := f.bins[first]
	if !known {
		http.Error(w, "unknown bin", http.StatusNotFound)
		return
	}
	if r.Method == http.MethodPut {
		f.servePut(w, r, first, rest, bin)
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead && r.Method != http.MethodDelete {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !f.binAuthorized(w, r, bin) {
		return
	}
	switch r.Method {
	case http.MethodGet, http.MethodHead:
		if rest == "" {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			if r.Method == http.MethodGet {
				io.WriteString(w, "<!doctype html>\n<title>/"+first+"/</title>\n")
			}
			return
		}
		stored, ok := f.files[first+"/"+rest]
		if !ok {
			http.Error(w, "unknown path", http.StatusNotFound)
			return
		}
		ct := fakeContentType(rest, []byte(stored.body))
		w.Header().Set("Content-Type", ct)
		w.Header().Set("Content-Length", strconv.Itoa(len(stored.body)))
		if r.Method == http.MethodGet {
			io.WriteString(w, stored.body)
		}
		return
	case http.MethodDelete:
		if rest == "" {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		body, err := io.ReadAll(io.LimitReader(r.Body, 4097))
		if err != nil {
			http.Error(w, "could not read body", http.StatusBadRequest)
			return
		}
		if len(body) > 0 {
			http.Error(w, "delete takes no body", http.StatusBadRequest)
			return
		}
		folder := strings.HasSuffix(rest, "/")
		sub := strings.TrimSuffix(rest, "/")
		var deleted []string
		if folder {
			prefix := first + "/" + sub + "/"
			for key := range f.files {
				if strings.HasPrefix(key, prefix) {
					deleted = append(deleted, strings.TrimPrefix(key, first+"/"))
				}
			}
			sort.Strings(deleted)
			for _, name := range deleted {
				delete(f.files, first+"/"+name)
			}
		} else if _, stored := f.files[first+"/"+sub]; stored {
			delete(f.files, first+"/"+sub)
			deleted = []string{sub}
		}
		if len(deleted) == 0 {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusNotFound)
			io.WriteString(w, `{"status":"error","code":404,"message":"path not found"}`+"\n")
			return
		}
		out, err := json.Marshal(struct {
			Deleted []string `json:"deleted"`
		}{deleted})
		if err != nil {
			http.Error(w, "could not answer the delete", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		w.Write(append(out, '\n'))
		return
	}
	http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
}

func fakeContentType(subPath string, content []byte) string {
	ext := strings.ToLower(path.Ext(subPath))
	switch ext {
	case ".md":
		return "text/plain; charset=utf-8"
	case ".ansi":
	default:
		if ext != "" {
			if ct := mime.TypeByExtension(ext); ct != "" {
				return ct
			}
		}
	}
	if bytes.IndexByte(content, 0) >= 0 {
		return "application/octet-stream"
	}
	return "text/plain; charset=utf-8"
}

func (f *fakeServer) record(r *http.Request) fakeRecord {
	return fakeRecord{method: r.Method, path: r.URL.Path, header: r.Header.Clone()}
}

func (f *fakeServer) binAuthorized(w http.ResponseWriter, r *http.Request, bin fakeBin) bool {
	if bin.password == "" {
		return true
	}
	_, password, ok := r.BasicAuth()
	if !ok || password != bin.password {
		w.Header().Set("WWW-Authenticate", `Basic realm="sandbin"`)
		http.Error(w, "bin password required", http.StatusUnauthorized)
		return false
	}
	return true
}

func (f *fakeServer) serveCreateBin(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(io.LimitReader(r.Body, 4097))
	if err != nil {
		http.Error(w, "could not read body", http.StatusBadRequest)
		return
	}
	rec := f.record(r)
	rec.body = string(body)
	f.creates = append(f.creates, rec)

	var fields struct {
		Title       string `json:"title"`
		Description string `json:"description"`
		Password    string `json:"password"`
	}
	if len(body) > 0 {
		if err := json.Unmarshal(body, &fields); err != nil {
			http.Error(w, "could not read JSON", http.StatusBadRequest)
			return
		}
	}
	if f.createBody != "" {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		io.WriteString(w, f.createBody)
		return
	}
	hash := fmt.Sprintf("a0b0%04x", len(f.bins)+1)
	b := fakeBin{
		password:    fields.Password,
		title:       fields.Title,
		description: fields.Description,
		createdAt:   fakeCreatedAt(len(f.bins) + 1),
	}
	f.bins[hash] = b
	writeFakeJSON(w, http.StatusCreated, struct {
		Status string `json:"status"`
		fakeBinAnswer
	}{"ok", fakeBinJSON(hash, b)})
}

func (f *fakeServer) serveListBins(w http.ResponseWriter, r *http.Request) {
	type row struct {
		hash string
		bin  fakeBin
	}
	rows := make([]row, 0, len(f.bins))
	for h, b := range f.bins {
		rows = append(rows, row{h, b})
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].bin.createdAt != rows[j].bin.createdAt {
			return rows[i].bin.createdAt > rows[j].bin.createdAt
		}
		return rows[i].hash > rows[j].hash
	})

	start := 0
	if raw := r.URL.Query().Get("cursor"); raw != "" {
		decoded, err := base64.RawURLEncoding.DecodeString(raw)
		if err != nil {
			http.Error(w, "invalid cursor", http.StatusBadRequest)
			return
		}
		createdAt, hash, ok := strings.Cut(string(decoded), "\x1f")
		if !ok {
			http.Error(w, "invalid cursor", http.StatusBadRequest)
			return
		}
		for start < len(rows) && (rows[start].bin.createdAt > createdAt || (rows[start].bin.createdAt == createdAt && rows[start].hash >= hash)) {
			start++
		}
	}

	limit := 100
	if f.pageSize > 0 {
		limit = f.pageSize
	}
	end := start + limit
	nextCursor := ""
	if end < len(rows) {
		last := rows[end-1]
		nextCursor = fakeCursor(last.bin.createdAt, last.hash)
	} else {
		end = len(rows)
	}

	page := make([]fakeBinAnswer, 0, end-start)
	for _, r := range rows[start:end] {
		page = append(page, fakeBinJSON(r.hash, r.bin))
	}
	writeFakeJSON(w, http.StatusOK, struct {
		Status     string          `json:"status"`
		Bins       []fakeBinAnswer `json:"bins"`
		NextCursor string          `json:"next_cursor,omitempty"`
	}{"ok", page, nextCursor})
}

func (f *fakeServer) serveInspectBin(w http.ResponseWriter, r *http.Request, hash string) {
	bin, known := f.bins[hash]
	if !known {
		http.Error(w, "unknown bin", http.StatusNotFound)
		return
	}
	if !f.binAuthorized(w, r, bin) {
		return
	}
	var names []string
	prefix := hash + "/"
	for key := range f.files {
		if strings.HasPrefix(key, prefix) {
			names = append(names, strings.TrimPrefix(key, prefix))
		}
	}
	sort.Strings(names)
	files := make([]fileInfo, 0, len(names))
	for _, name := range names {
		entry := f.files[prefix+name]
		files = append(files, fileInfo{Path: name, Size: int64(len(entry.body)), UpdatedAt: entry.updatedAt})
	}
	writeFakeJSON(w, http.StatusOK, struct {
		Status string `json:"status"`
		fakeBinAnswer
		Files []fileInfo `json:"files"`
	}{"ok", fakeBinJSON(hash, bin), files})
}

func (f *fakeServer) servePatchBin(w http.ResponseWriter, r *http.Request, hash string) {
	body, err := io.ReadAll(io.LimitReader(r.Body, 4097))
	if err != nil {
		http.Error(w, "could not read body", http.StatusBadRequest)
		return
	}
	rec := f.record(r)
	rec.body = string(body)
	f.patchCalls = append(f.patchCalls, rec)

	bin, known := f.bins[hash]
	if !known {
		http.Error(w, "unknown bin", http.StatusNotFound)
		return
	}
	var fields map[string]*string
	if err := json.Unmarshal(body, &fields); err != nil {
		http.Error(w, "could not read JSON", http.StatusBadRequest)
		return
	}
	if v, ok := fields["title"]; ok {
		if v == nil {
			bin.title = ""
		} else {
			bin.title = *v
		}
	}
	if v, ok := fields["description"]; ok {
		if v == nil {
			bin.description = ""
		} else {
			bin.description = *v
		}
	}
	if v, ok := fields["password"]; ok {
		if v == nil {
			bin.password = ""
		} else {
			bin.password = *v
		}
	}
	f.bins[hash] = bin
	writeFakeJSON(w, http.StatusOK, struct {
		Status string `json:"status"`
		fakeBinAnswer
	}{"ok", fakeBinJSON(hash, bin)})
}

func (f *fakeServer) serveDeleteBin(w http.ResponseWriter, _ *http.Request, hash string) {
	if _, known := f.bins[hash]; !known {
		writeFakeJSON(w, http.StatusNotFound, map[string]any{"status": "error", "code": 404, "message": "bin not found"})
		return
	}
	delete(f.bins, hash)
	prefix := hash + "/"
	for key := range f.files {
		if strings.HasPrefix(key, prefix) {
			delete(f.files, key)
		}
	}
	writeFakeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (f *fakeServer) servePut(w http.ResponseWriter, r *http.Request, first, rest string, bin fakeBin) {
	if !f.binAuthorized(w, r, bin) {
		return
	}
	if f.putFail != 0 && f.puts > f.putFailAfter {
		body := "injected failure"
		if f.putFailBody != "" {
			body = f.putFailBody
		}
		http.Error(w, body, f.putFail)
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, f.bodyLimit+1))
	if err != nil {
		http.Error(w, "could not read body", http.StatusBadRequest)
		return
	}
	if int64(len(body)) > f.bodyLimit {
		http.Error(w, "body too large", http.StatusRequestEntityTooLarge)
		return
	}
	if f.unpack && !r.URL.Query().Has("raw") && strings.HasSuffix(rest, ".tar.gz") {
		created, replaced, err := f.unpackTarGz(first, rest, body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		status := http.StatusOK
		if created > 0 {
			status = http.StatusCreated
		}
		writeFakeJSON(w, status, struct {
			Status   string `json:"status"`
			Created  int    `json:"created"`
			Replaced int    `json:"replaced"`
		}{"ok", created, replaced})
		return
	}

	key := first + "/" + rest
	_, existed := f.files[key]
	f.files[key] = fakeFile{body: string(body), updatedAt: fakeFileUpdatedAt}
	status := http.StatusCreated
	if existed {
		status = http.StatusOK
	}
	writeFakeJSON(w, status, struct {
		Status string `json:"status"`
		fileInfo
	}{"ok", fileInfo{Path: rest, Size: int64(len(body)), UpdatedAt: fakeFileUpdatedAt}})
}

func (f *fakeServer) addBin(password string) string {
	return f.addBinMeta(password, "", "")
}

func (f *fakeServer) addBinMeta(password, title, description string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	hash := fmt.Sprintf("a0b0%04x", len(f.bins)+1)
	f.bins[hash] = fakeBin{password: password, title: title, description: description, createdAt: fakeCreatedAt(len(f.bins) + 1)}
	return hash
}

func (f *fakeServer) binMeta(hash string) (string, string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	b := f.bins[hash]
	return b.title, b.description
}

func (f *fakeServer) binCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.bins)
}

func binHashOf(t *testing.T, stdout string) string {
	t.Helper()
	// Matches "created <hash> (<url>)" from bins create.
	fields := strings.Fields(stdout)
	if len(fields) >= 2 && fields[0] == "created" {
		return fields[1]
	}
	t.Fatalf("could not parse bin hash from %q", stdout)
	return ""
}

func (f *fakeServer) requestsSeen() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.requests
}

func (f *fakeServer) putsSeen() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.puts
}

func (f *fakeServer) stored(key string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.files[key].body
}

func (f *fakeServer) setUnpack(on bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.unpack = on
}

func (f *fakeServer) setPageSize(size int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.pageSize = size
}

func (f *fakeServer) putQueries() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.putRawQueries...)
}

func (f *fakeServer) putOrder() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.putPaths...)
}

func (f *fakeServer) listRequests() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.listGets)
}

func (f *fakeServer) keyRequestPaths() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.keyPaths...)
}

func (f *fakeServer) patchRecords() []fakeRecord {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]fakeRecord(nil), f.patchCalls...)
}

func (f *fakeServer) unpackTarGz(bin, sub string, body []byte) (created, replaced int, err error) {
	gz, err := gzip.NewReader(bytes.NewReader(body))
	if err != nil {
		return 0, 0, err
	}
	defer gz.Close()
	prefix := ""
	if dir := path.Dir(sub); dir != "." && dir != "" {
		prefix = dir + "/"
	}
	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return 0, 0, err
		}
		if hdr.Typeflag != tar.TypeReg {
			continue
		}
		content, err := io.ReadAll(tr)
		if err != nil {
			return 0, 0, err
		}
		key := bin + "/" + prefix + hdr.Name
		if _, existed := f.files[key]; existed {
			replaced++
		} else {
			created++
		}
		f.files[key] = fakeFile{body: string(content), updatedAt: fakeFileUpdatedAt}
	}
	return created, replaced, nil
}

func (f *fakeServer) seedFile(key, body string) {
	f.seedFileAt(key, body, fakeFileUpdatedAt)
}

func (f *fakeServer) seedFileAt(key, body, updatedAt string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.files[key] = fakeFile{body: body, updatedAt: updatedAt}
}

func runClient(t *testing.T, stdin io.Reader, args ...string) (string, string, error) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	err := run(args, stdin, &stdout, &stderr)
	return stdout.String(), stderr.String(), err
}

func writeWorkDirFile(t *testing.T, name, body string) {
	t.Helper()
	if dir := filepath.Dir(name); dir != "." {
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(name, []byte(body), 0644); err != nil {
		t.Fatal(err)
	}
}

func readConfigFile(t *testing.T) ([]byte, os.FileInfo) {
	t.Helper()
	raw, err := os.ReadFile(configFileName)
	if err != nil {
		t.Fatalf("read %s: %v", configFileName, err)
	}
	info, err := os.Stat(configFileName)
	if err != nil {
		t.Fatalf("stat %s: %v", configFileName, err)
	}
	return raw, info
}

func withClientLimits(t *testing.T, body, extract int64) {
	t.Helper()
	prevBody, prevExtract := maxBodyBytes, maxExtractTotal
	maxBodyBytes, maxExtractTotal = body, extract
	t.Cleanup(func() {
		maxBodyBytes, maxExtractTotal = prevBody, prevExtract
	})
}

// --- Tests ---

func TestVersionAndHelp(t *testing.T) {
	stdout, stderr, err := runClient(t, nil, "--version")
	if err != nil {
		t.Fatalf("sandbin --version: %v; stderr %s", err, stderr)
	}
	if got := strings.TrimSpace(stdout); got != "sandbin version "+version.String() {
		t.Errorf("--version = %q, want %q", got, "sandbin version "+version.String())
	}

	for _, args := range [][]string{
		{"help"},
		{"h"},
		{"--help"},
		{"bins", "--help"},
		{"bin", "--help"},
		{"ping", "--help"},
		{"bins", "create", "--help"},
		{"bin", "upload", "--help"},
	} {
		out, errOut, err := runClient(t, nil, args...)
		if err != nil {
			t.Errorf("%v returned %v; stderr %s", args, err, errOut)
		}
		if !strings.Contains(out, "sandbin") {
			t.Errorf("%v stdout = %q, want help output", args, out)
		}
	}
}

func TestConfigInheritance(t *testing.T) {
	t.Run("closest parent wins and root stops walk", func(t *testing.T) {
		base := t.TempDir()
		top := filepath.Join(base, "top")
		mid := filepath.Join(top, "mid")
		leaf := filepath.Join(mid, "leaf")
		if err := os.MkdirAll(leaf, 0755); err != nil {
			t.Fatal(err)
		}

		// top has url + key; mid has root:true + bin; base (above root) has conflicting values.
		if err := writeConfig(base, clientConfig{URL: "http://above-root", APIKey: "above-key", Bin: "ffffffff"}); err != nil {
			t.Fatal(err)
		}
		if err := writeConfig(top, clientConfig{Root: true, URL: "http://top", APIKey: "top-key", Bin: "11111111"}); err != nil {
			t.Fatal(err)
		}
		if err := writeConfig(mid, clientConfig{APIKey: "mid-key", Bin: "22222222", Protected: true}); err != nil {
			t.Fatal(err)
		}

		cfg, found, err := readInheritedConfig(leaf)
		if err != nil {
			t.Fatalf("readInheritedConfig: %v", err)
		}
		if !found {
			t.Fatal("expected found=true")
		}
		if cfg.URL != "http://top" {
			t.Errorf("URL = %q, want http://top", cfg.URL)
		}
		if cfg.APIKey != "mid-key" {
			t.Errorf("APIKey = %q, want mid-key (closest)", cfg.APIKey)
		}
		if cfg.Bin != "22222222" || !cfg.Protected {
			t.Errorf("Bin/Protected = %q/%v, want 22222222/true", cfg.Bin, cfg.Protected)
		}
	})

	t.Run("root true stops before parent", func(t *testing.T) {
		parent := t.TempDir()
		child := filepath.Join(parent, "child")
		if err := os.MkdirAll(child, 0755); err != nil {
			t.Fatal(err)
		}
		if err := writeConfig(parent, clientConfig{URL: "http://parent", APIKey: "parent-key"}); err != nil {
			t.Fatal(err)
		}
		if err := writeConfig(child, clientConfig{Root: true, URL: "http://child"}); err != nil {
			t.Fatal(err)
		}
		cfg, found, err := readInheritedConfig(child)
		if err != nil || !found {
			t.Fatalf("readInheritedConfig: found=%v err=%v", found, err)
		}
		if cfg.APIKey != "" {
			t.Errorf("APIKey = %q, want empty because root:true stopped before parent", cfg.APIKey)
		}
	})

	t.Run("bin and protected not inherited across sandbin_url change", func(t *testing.T) {
		parent := t.TempDir()
		child := filepath.Join(parent, "child")
		if err := os.MkdirAll(child, 0755); err != nil {
			t.Fatal(err)
		}
		if err := writeConfig(parent, clientConfig{
			URL: "http://server-a", APIKey: "key-a", Bin: "aaaaaaaa", Protected: true,
		}); err != nil {
			t.Fatal(err)
		}
		if err := writeConfig(child, clientConfig{URL: "http://server-b"}); err != nil {
			t.Fatal(err)
		}
		cfg, found, err := readInheritedConfig(child)
		if err != nil || !found {
			t.Fatalf("readInheritedConfig: found=%v err=%v", found, err)
		}
		if cfg.URL != "http://server-b" {
			t.Errorf("URL = %q, want http://server-b", cfg.URL)
		}
		if cfg.Bin != "" || cfg.Protected {
			t.Errorf("Bin/Protected = %q/%v, want empty/false when sandbin_url changed", cfg.Bin, cfg.Protected)
		}
	})

	t.Run("invalid YAML fails loudly", func(t *testing.T) {
		parent := t.TempDir()
		child := filepath.Join(parent, "child")
		if err := os.MkdirAll(child, 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(parent, configFileName), []byte(":\n\t[invalid"), 0600); err != nil {
			t.Fatal(err)
		}
		if _, _, err := readInheritedConfig(child); err == nil {
			t.Fatal("expected error for invalid YAML in parent, got nil")
		}
	})
}

func TestColorAndJSONFlags(t *testing.T) {
	f := newFake(t, "test-key")
	bin := f.addBin("")

	// --color=always and --color=yes emit ANSI codes.
	for _, flag := range []string{"--color=always", "--color=yes"} {
		stdout, _, err := runClient(t, nil, "ping", flag)
		if err != nil {
			t.Fatalf("ping %s: %v", flag, err)
		}
		if !strings.Contains(stdout, "\x1b[") {
			t.Errorf("ping %s stdout = %q, want ANSI escape codes", flag, stdout)
		}
	}

	// --color=no emits no ANSI codes.
	stdout, _, err := runClient(t, nil, "ping", "--color=no")
	if err != nil {
		t.Fatalf("ping --color=no: %v", err)
	}
	if strings.Contains(stdout, "\x1b[") {
		t.Errorf("ping --color=no stdout = %q, want no ANSI codes", stdout)
	}

	// --color=always with --json suppresses ANSI codes and prints valid clientReport JSON.
	stdout, _, err = runClient(t, nil, "bins", "info", "--bin", bin, "--color=always", "--json")
	if err != nil {
		t.Fatalf("bins info --json: %v", err)
	}
	if strings.Contains(stdout, "\x1b[") {
		t.Errorf("--json stdout = %q, want no ANSI codes", stdout)
	}
	var rep clientReport
	if err := json.Unmarshal([]byte(stdout), &rep); err != nil {
		t.Fatalf("invalid JSON: %v; stdout %q", err, stdout)
	}
	if rep.Status != "ok" || rep.Bin != bin || len(rep.Actions) != 1 {
		t.Errorf("rep = %+v, want status=ok bin=%s actions=1", rep, bin)
	}

	// Invalid --color value fails.
	if _, stderr, err := runClient(t, nil, "ping", "--color=bogus"); err == nil || !strings.Contains(stderr, "invalid --color") {
		t.Errorf("invalid --color: err=%v stderr=%q", err, stderr)
	}
}

func TestPing(t *testing.T) {
	f := newFake(t, "secret-key")
	t.Setenv("SANDBIN_API_KEY", "") // ping must not require an API key

	stdout, stderr, err := runClient(t, nil, "ping", "--color=no")
	if err != nil {
		t.Fatalf("ping: %v; stderr %s", err, stderr)
	}
	if !strings.HasPrefix(stdout, "ok "+os.Getenv("SANDBIN_URL")) {
		t.Errorf("ping stdout = %q, want ok <url> (...)", stdout)
	}
	if f.requestsSeen() != 1 {
		t.Errorf("requests = %d, want 1", f.requestsSeen())
	}

	// Missing URL fails.
	t.Setenv("SANDBIN_URL", "")
	if _, stderr, err := runClient(t, nil, "ping"); err == nil || !strings.Contains(stderr, "no server URL") {
		t.Errorf("ping without URL: err=%v stderr=%q", err, stderr)
	}
}

func TestBinsCommands(t *testing.T) {
	f := newFake(t, "test-key")
	f.setPageSize(1)

	// Pre-populate local .sandbin.yaml with url and root to verify bins create does not clobber them.
	if err := writeConfig(".", clientConfig{Root: true, URL: os.Getenv("SANDBIN_URL")}); err != nil {
		t.Fatal(err)
	}

	// bins create
	stdout, stderr, err := runClient(t, nil, "bins", "create", "--title", "My Bin", "--desc", "Notes", "--password", "pw", "--color=no")
	if err != nil {
		t.Fatalf("bins create: %v; stderr %s", err, stderr)
	}
	if !strings.HasPrefix(stdout, "created a0b00001 ") {
		t.Errorf("bins create stdout = %q", stdout)
	}
	raw, _ := readConfigFile(t)
	var saved clientConfig
	if err := yaml.Unmarshal(raw, &saved); err != nil {
		t.Fatal(err)
	}
	if !saved.Root || saved.URL != os.Getenv("SANDBIN_URL") || saved.Bin != "a0b00001" || !saved.Protected {
		t.Errorf("saved config = %+v, want Root=true, URL preserved, Bin=a0b00001, Protected=true", saved)
	}
	if _, err := os.Stat(gitignoreFileName); err != nil {
		t.Errorf("expected .gitignore created: %v", err)
	}

	// Create a second bin for pagination check.
	if _, _, err := runClient(t, nil, "bins", "create", "--title", "Second"); err != nil {
		t.Fatalf("second bins create: %v", err)
	}

	// bins list (paginated across 2 pages)
	stdout, stderr, err = runClient(t, nil, "bins", "list", "--color=no")
	if err != nil {
		t.Fatalf("bins list: %v; stderr %s", err, stderr)
	}
	if !strings.Contains(stdout, "a0b00001") || !strings.Contains(stdout, "a0b00002") || !strings.Contains(stdout, "[protected]") {
		t.Errorf("bins list stdout = %q", stdout)
	}
	if f.listRequests() != 2 {
		t.Errorf("listRequests = %d, want 2 (paginated)", f.listRequests())
	}

	// bins info (never leaks password)
	f.seedFile("a0b00001/hello.txt", "hi")
	t.Setenv("SANDBIN_BIN_PASSWORD", "pw")
	stdout, stderr, err = runClient(t, nil, "bins", "info", "--bin", "a0b00001", "--color=no")
	if err != nil {
		t.Fatalf("bins info: %v; stderr %s", err, stderr)
	}
	if strings.Contains(stdout, "pw") {
		t.Errorf("bins info leaked password: %q", stdout)
	}
	if !strings.Contains(stdout, "protected: yes") || !strings.Contains(stdout, "hello.txt") {
		t.Errorf("bins info stdout = %q", stdout)
	}

	// bins edit (--title, --desc, --no-password clears password and updates local protected)
	t.Setenv("SANDBIN_BIN_PASSWORD", "")
	_, stderr, err = runClient(t, nil, "bins", "edit", "--bin", "a0b00001", "--title", "Renamed", "--no-password", "--color=no")
	if err != nil {
		t.Fatalf("bins edit: %v; stderr %s", err, stderr)
	}
	title, _ := f.binMeta("a0b00001")
	if title != "Renamed" {
		t.Errorf("title = %q, want Renamed", title)
	}
	// Verify a0b00001 is now open (inspect without password succeeds).
	if _, _, err := runClient(t, nil, "bins", "info", "--bin", "a0b00001", "--color=no"); err != nil {
		t.Errorf("bins info after --no-password failed: %v", err)
	}

	// bins edit rejecting --password + --no-password
	if _, stderr, err := runClient(t, nil, "bins", "edit", "--bin", "a0b00001", "--password", "x", "--no-password"); err == nil || !strings.Contains(stderr, "cannot use both") {
		t.Errorf("expected conflict error, got err=%v stderr=%q", err, stderr)
	}

	// bins delete clears matching bin from local .sandbin.yaml.
	_, stderr, err = runClient(t, nil, "bins", "delete", "--color=no")
	if err != nil {
		t.Fatalf("bins delete: %v; stderr %s", err, stderr)
	}
	raw, _ = readConfigFile(t)
	var afterDelete clientConfig
	if err := yaml.Unmarshal(raw, &afterDelete); err != nil {
		t.Fatal(err)
	}
	if afterDelete.Bin != "" || afterDelete.Protected {
		t.Errorf("after delete config = %+v, want Bin cleared", afterDelete)
	}
}

func TestBinUploadInfoDelete(t *testing.T) {
	f := newFake(t, "test-key")

	// bin upload requires a bin (does not auto-create).
	writeWorkDirFile(t, "a/hello.txt", "hello")
	if _, stderr, err := runClient(t, nil, "bin", "upload", "a/hello.txt"); err == nil || !strings.Contains(stderr, "no bin configured") {
		t.Fatalf("expected no bin configured error, got err=%v stderr=%q", err, stderr)
	}

	bin := f.addBin("")

	// Single-file mode discards relative directory paths, honors --path.
	writeWorkDirFile(t, "nested/dir/page.html", "<h1>hi</h1>")
	stdout, stderr, err := runClient(t, nil, "bin", "upload", "--bin", bin, "--path", "v1", "--color=no", "nested/dir/page.html")
	if err != nil {
		t.Fatalf("bin upload: %v; stderr %s", err, stderr)
	}
	if got := f.stored(bin + "/v1/page.html"); got != "<h1>hi</h1>" {
		t.Errorf("stored = %q, want <h1>hi</h1>", got)
	}
	if !strings.Contains(stdout, "/"+bin+"/v1/page.html") {
		t.Errorf("stdout = %q", stdout)
	}

	// Duplicate target basenames rejected in preflight.
	writeWorkDirFile(t, "d1/dup.txt", "1")
	writeWorkDirFile(t, "d2/dup.txt", "2")
	putsBefore := f.putsSeen()
	if _, stderr, err := runClient(t, nil, "bin", "upload", "--bin", bin, "d1/dup.txt", "d2/dup.txt"); err == nil || !strings.Contains(stderr, "duplicate target filename") {
		t.Errorf("expected duplicate error, got err=%v stderr=%q", err, stderr)
	}
	if f.putsSeen() != putsBefore {
		t.Errorf("duplicate preflight should make 0 PUTs")
	}

	// --rename on single file works, on multiple files errors.
	if _, stderr, err := runClient(t, nil, "bin", "upload", "--bin", bin, "--rename", "renamed.txt", "d1/dup.txt"); err != nil {
		t.Fatalf("bin upload --rename: %v; stderr %s", err, stderr)
	}
	if got := f.stored(bin + "/renamed.txt"); got != "1" {
		t.Errorf("stored renamed.txt = %q, want 1", got)
	}
	if _, stderr, err := runClient(t, nil, "bin", "upload", "--bin", bin, "--rename", "x.txt", "d1/dup.txt", "d2/dup.txt"); err == nil || !strings.Contains(stderr, "--rename can only be used") {
		t.Errorf("expected --rename multi-file error, got err=%v stderr=%q", err, stderr)
	}

	// Piped stdin with --name or --rename.
	if _, stderr, err := runClient(t, strings.NewReader("# Notes\n"), "bin", "upload", "--bin", bin, "--path", "docs", "--name", "notes.md"); err != nil {
		t.Fatalf("stdin upload: %v; stderr %s", err, stderr)
	}
	if got := f.stored(bin + "/docs/notes.md"); got != "# Notes\n" {
		t.Errorf("stored docs/notes.md = %q", got)
	}

	// bin info uses GET /api/bins/{hash} + HEAD /{bin}/{path}?raw=1.
	stdout, stderr, err = runClient(t, nil, "bin", "info", "--bin", bin, "--color=no", "docs/notes.md")
	if err != nil {
		t.Fatalf("bin info: %v; stderr %s", err, stderr)
	}
	for _, want := range []string{
		"path: docs/notes.md",
		"size: 8",
		"content_type: text/plain; charset=utf-8",
		"updated_at: " + fakeFileUpdatedAt,
	} {
		if !strings.Contains(stdout, want) {
			t.Errorf("bin info stdout = %q, want %q", stdout, want)
		}
	}

	// bin info --json
	stdout, _, err = runClient(t, nil, "bin", "info", "--bin", bin, "--json", "docs/notes.md")
	if err != nil {
		t.Fatalf("bin info --json: %v", err)
	}
	var rep clientReport
	if err := json.Unmarshal([]byte(stdout), &rep); err != nil {
		t.Fatal(err)
	}
	if rep.Status != "ok" || len(rep.Actions) != 2 {
		t.Errorf("bin info --json rep = %+v, want 2 actions", rep)
	}

	// bin delete multiple files and -r folder (with -r after path to test reordering).
	f.seedFile(bin+"/dir/a.txt", "a")
	f.seedFile(bin+"/dir/b.txt", "b")
	stdout, stderr, err = runClient(t, nil, "bin", "delete", "--bin", bin, "--color=no", "renamed.txt", "docs/notes.md")
	if err != nil {
		t.Fatalf("bin delete files: %v; stderr %s", err, stderr)
	}
	if !strings.Contains(stdout, "renamed.txt") || !strings.Contains(stdout, "docs/notes.md") {
		t.Errorf("bin delete stdout = %q", stdout)
	}
	if _, stderr, err := runClient(t, nil, "bin", "delete", "--bin", bin, "dir", "-r"); err != nil {
		t.Fatalf("bin delete -r: %v; stderr %s", err, stderr)
	}
	if f.stored(bin+"/dir/a.txt") != "" || f.stored(bin+"/dir/b.txt") != "" {
		t.Errorf("expected dir/* deleted")
	}
}

func TestConfigInheritanceIntegrationWithCommands(t *testing.T) {
	f := newFake(t, "test-key")
	t.Setenv("SANDBIN_URL", "")
	t.Setenv("SANDBIN_API_KEY", "")

	rootDir := t.TempDir()
	subDir := filepath.Join(rootDir, "apps", "web")
	if err := os.MkdirAll(subDir, 0755); err != nil {
		t.Fatal(err)
	}
	bin := f.addBin("")
	srvURL := ""
	// Recover server URL by spinning up a second fake or reading from a temp? Wait: newFake set SANDBIN_URL before we cleared it.
	// Actually let's use newFakeAt so we have the URL directly.
	_ = f
	f2, srvURL := newFakeAt(t, "parent-key")
	bin = f2.addBin("")
	if err := writeConfig(rootDir, clientConfig{
		Root:   true,
		URL:    srvURL,
		APIKey: "parent-key",
		Bin:    bin,
	}); err != nil {
		t.Fatal(err)
	}

	t.Chdir(subDir)
	writeWorkDirFile(t, "index.html", "from child dir")
	stdout, stderr, err := runClient(t, nil, "bin", "upload", "--color=no", "index.html")
	if err != nil {
		t.Fatalf("inherited bin upload: %v; stderr %s", err, stderr)
	}
	if !strings.Contains(stdout, srvURL+"/"+bin+"/index.html") {
		t.Errorf("stdout = %q, want %s/%s/index.html", stdout, srvURL, bin)
	}
	if got := f2.stored(bin + "/index.html"); got != "from child dir" {
		t.Errorf("stored = %q, want from child dir", got)
	}
}

func TestBinList(t *testing.T) {
	f, srvURL := newFakeAt(t, "test-key")
	t.Setenv("SANDBIN_URL", srvURL)
	t.Setenv("SANDBIN_API_KEY", "test-key")
	t.Chdir(t.TempDir())
	bin := f.addBin("")

	// Empty bin prints (no files).
	stdout, stderr, err := runClient(t, nil, "bin", "list", "--bin", bin, "--color=no")
	if err != nil {
		t.Fatalf("bin list empty: %v; stderr %s", err, stderr)
	}
	if strings.TrimSpace(stdout) != "(no files)" {
		t.Errorf("bin list empty stdout = %q, want %q", stdout, "(no files)")
	}

	// Happy path with files.
	f.seedFile(bin+"/index.html", "<h1>hi</h1>")
	f.seedFile(bin+"/docs/notes.md", "# Notes\n")
	stdout, stderr, err = runClient(t, nil, "bin", "list", "--bin", bin, "--color=no")
	if err != nil {
		t.Fatalf("bin list: %v; stderr %s", err, stderr)
	}
	for _, want := range []string{
		"docs/notes.md  (8 bytes)  " + fakeFileUpdatedAt,
		srvURL + "/" + bin + "/docs/notes.md",
		"index.html  (11 bytes)  " + fakeFileUpdatedAt,
		srvURL + "/" + bin + "/index.html",
	} {
		if !strings.Contains(stdout, want) {
			t.Errorf("bin list stdout = %q, want substring %q", stdout, want)
		}
	}

	// --json output.
	stdout, _, err = runClient(t, nil, "bin", "list", "--bin", bin, "--json")
	if err != nil {
		t.Fatalf("bin list --json: %v", err)
	}
	var rep clientReport
	if err := json.Unmarshal([]byte(stdout), &rep); err != nil {
		t.Fatal(err)
	}
	if rep.Status != "ok" || rep.Bin != bin || rep.URL != srvURL+"/"+bin+"/" || len(rep.Actions) != 1 {
		t.Errorf("bin list --json rep = %+v", rep)
	}
	if !strings.Contains(string(rep.Actions[0].Result), "docs/notes.md") {
		t.Errorf("bin list --json action result = %s, want docs/notes.md", rep.Actions[0].Result)
	}

	// Extra positional arguments rejected.
	_, _, err = runClient(t, nil, "bin", "list", "--bin", bin, "extra")
	if err == nil || !strings.Contains(err.Error(), "takes no arguments") {
		t.Errorf("bin list extra arg err = %v, want 'takes no arguments'", err)
	}

	// Missing bin configuration rejected.
	_, _, err = runClient(t, nil, "bin", "list")
	if err == nil || !strings.Contains(err.Error(), "no bin configured") {
		t.Errorf("bin list missing bin err = %v, want 'no bin configured'", err)
	}
}

// Verify compile-time check that reflect is used if needed; remove unused if not.
var _ = reflect.DeepEqual
