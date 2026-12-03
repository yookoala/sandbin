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
	"net/http"
	"net/http/httptest"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yookoala/sandbin/internal/version"
	"gopkg.in/yaml.v3"
)

// fakeBin mirrors the real server's contract so the client is tested without a
// network or the server binary: one 403 for the first bad API key and then 429 with
// a growing Retry-After for every later key-checked request (every write and the bin
// listing; a per-bin inspect is not key-checked), 404 for an unknown bin, 401 for a
// missing bin password, 413 for an oversized body, and 201 or 200 according to
// whether the path was new. It counts requests, which is how these tests prove the
// client never retries. Its answers are the JSON bodies the shipped API answers.
type fakeBin struct {
	password    string
	title       string
	description string
	createdAt   string
}

// fakeFile is one stored upload: the body and the updated_at the inspect answer
// reports for it.
type fakeFile struct {
	body      string
	updatedAt string
}

// fakeRecord notes one API request as it arrived — method, path, raw body and
// headers — which is how the JSON-body tests say what actually went on the wire.
type fakeRecord struct {
	method string
	path   string
	body   string
	header http.Header
}

type fakeServer struct {
	apiKey     string
	bodyLimit  int64
	log        io.Writer // optional sink that notes each arriving request
	createBody string    // when set, POST /api/bins answers with this instead of the bin JSON

	// Archive knobs for the archive tests: unpack makes a PUT without the ?raw
	// query extract a gzipped tar body the way the real server does, and putFail,
	// when non-zero, answers every PUT with that status. putFailBody answers those
	// injected refusals with this body instead of the injected-failure line, and
	// putFailAfter lets that many PUTs through before putFail starts answering —
	// together they refuse, say, the third file of a run with a pinned body.
	// pageSize is the GET /api/bins page size, 100 when unset.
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
	listGets      []string     // each GET /api/bins path, in arrival order
	inspectPaths  []string     // each GET /api/bins/{hash} path, in arrival order
	keyPaths      []string     // each /api/key request path, in arrival order
	creates       []fakeRecord // each POST /api/bins, in arrival order
	putRawQueries []string     // each PUT's raw query, in arrival order
	putPaths      []string     // each PUT's URL path, in arrival order
	deletePaths   []string     // each DELETE's URL path, in arrival order
	deleteAuths   []string     // each DELETE's Basic Auth user name, "" when it sent none
	patchCalls    []fakeRecord // each PATCH /api/bins/{hash}, in arrival order
	bins          map[string]fakeBin
	files         map[string]fakeFile
}

// fakeCreatedAt stamps every fake bin a distinct sortable UTC stamp, so the list
// walk's newest-first order and describe's created line are deterministic.
func fakeCreatedAt(seq int) string {
	return time.Date(2026, 1, seq, 0, 0, 0, 0, time.UTC).Format(time.RFC3339)
}

// fakeFileUpdatedAt is the updated_at every stored upload carries, so an inspect
// answer for an uploaded file is deterministic too.
const fakeFileUpdatedAt = "2026-01-01T12:00:00Z"

// fakeBinAnswer is the bin object every JSON answer about a bin carries.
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

// fakeCursor spells a keyset position the way the real server does: unpadded
// URL-safe base64 over the created_at, the unit separator and the hash.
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

// newFake starts a fake server, exports its url and key as the client's env, and
// runs the test in a private working directory.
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

// newFakeAt starts a second fake server without moving the test's working directory
// or env, for the precedence and bin-reuse tests that need two servers.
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

	// The real server's charge rule: every write plus the bin listing runs
	// requireKey; a per-bin GET does not.
	keyChecked := r.Method == http.MethodPost || r.Method == http.MethodPut ||
		r.Method == http.MethodPatch || r.Method == http.MethodDelete ||
		(r.Method == http.MethodGet && r.URL.Path == "/api/bins")
	if keyChecked && f.failures > 0 {
		// An attempt while blocked is another failure, so the wait walks up.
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
		// The real server's contract: only POST answers, and the key guard above is
		// what charged any wrong key before this point. A good key creates nothing,
		// charges nothing and answers 200 with {"status":"ok"}.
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
		default:
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		}
		return
	}

	if r.Method == http.MethodPost {
		// POST / retired: creation lives at POST /api/bins, so the root answers a
		// write with the plain 405 every other known path gives a method it does not take.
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
	if r.Method != http.MethodGet && r.Method != http.MethodDelete {
		// PATCH on a bin path retired with the header PATCH: the plain 405.
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !f.binAuthorized(w, r, bin) {
		return
	}
	switch r.Method {
	case http.MethodGet:
		// The bin base still answers its listing page; the X-Bin-Title/
		// X-Bin-Description response headers retired with the header PATCH.
		if rest != "" {
			http.Error(w, "unknown path", http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		io.WriteString(w, "<!doctype html>\n<title>/"+first+"/</title>\n")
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
		// The real server's rule: the trailing slash marks the folder, and a folder is
		// every path under it, answered sorted.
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
			// The live server answers an unknown delete path with the envelope.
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

// record snapshots what arrived on the wire before the handler touches the request.
func (f *fakeServer) record(r *http.Request) fakeRecord {
	return fakeRecord{method: r.Method, path: r.URL.Path, header: r.Header.Clone()}
}

// binAuthorized is the bin's own password gate: Basic opens it, a miss is the 401
// that charges nothing.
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

// serveCreateBin mirrors POST /api/bins: the JSON body's title, description and
// password make the bin, and 201 answers the bin object with its Location.
func (f *fakeServer) serveCreateBin(w http.ResponseWriter, r *http.Request) {
	rec := f.record(r)
	body, err := io.ReadAll(io.LimitReader(r.Body, 4097))
	if err != nil {
		http.Error(w, "could not read the request", http.StatusBadRequest)
		return
	}
	rec.body = string(body)
	f.creates = append(f.creates, rec)

	var req struct {
		Title       string `json:"title"`
		Description string `json:"description"`
		Password    string `json:"password"`
	}
	if len(body) > 0 {
		if err := json.Unmarshal(body, &req); err != nil {
			http.Error(w, "could not read the request", http.StatusBadRequest)
			return
		}
	}
	seq := len(f.bins) + 1
	hash := fmt.Sprintf("bin%04d", seq)
	f.bins[hash] = fakeBin{
		password:    req.Password,
		title:       req.Title,
		description: req.Description,
		createdAt:   fakeCreatedAt(seq),
	}
	w.Header().Set("Location", "/api/bins/"+hash)
	if f.createBody != "" {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		io.WriteString(w, f.createBody)
		return
	}
	writeFakeJSON(w, http.StatusCreated, fakeBinJSON(hash, f.bins[hash]))
}

// serveListBins mirrors GET /api/bins: newest-first pages of bin objects, the
// next_cursor naming the page's last row only when a further row exists.
func (f *fakeServer) serveListBins(w http.ResponseWriter, r *http.Request) {
	type row struct{ createdAt, hash string }
	rows := []row{}
	for hash, b := range f.bins {
		rows = append(rows, row{b.createdAt, hash})
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].createdAt != rows[j].createdAt {
			return rows[i].createdAt > rows[j].createdAt
		}
		return rows[i].hash > rows[j].hash
	})
	if raw := r.URL.Query().Get("cursor"); raw != "" {
		decoded, err := base64.RawURLEncoding.DecodeString(raw)
		if err != nil {
			http.Error(w, "invalid cursor", http.StatusBadRequest)
			return
		}
		cutAt, cutHash, found := strings.Cut(string(decoded), "\x1f")
		if !found || cutAt == "" || cutHash == "" {
			http.Error(w, "invalid cursor", http.StatusBadRequest)
			return
		}
		after := []row{}
		for _, one := range rows {
			if one.createdAt < cutAt || (one.createdAt == cutAt && one.hash < cutHash) {
				after = append(after, one)
			}
		}
		rows = after
	}
	size := f.pageSize
	if size == 0 {
		size = 100
	}
	hasMore := len(rows) > size
	if hasMore {
		rows = rows[:size]
	}
	answer := struct {
		Bins       []fakeBinAnswer `json:"bins"`
		NextCursor string          `json:"next_cursor,omitempty"`
	}{Bins: make([]fakeBinAnswer, 0, len(rows))}
	for _, one := range rows {
		answer.Bins = append(answer.Bins, fakeBinJSON(one.hash, f.bins[one.hash]))
	}
	if hasMore {
		last := rows[len(rows)-1]
		answer.NextCursor = fakeCursor(last.createdAt, last.hash)
	}
	writeFakeJSON(w, http.StatusOK, answer)
}

// serveInspectBin mirrors GET /api/bins/{hash}: no API key, the bin object plus
// every file it holds sorted by path.
func (f *fakeServer) serveInspectBin(w http.ResponseWriter, r *http.Request, hash string) {
	bin, known := f.bins[hash]
	if !known {
		http.Error(w, "unknown bin", http.StatusNotFound)
		return
	}
	if !f.binAuthorized(w, r, bin) {
		return
	}
	type fileAnswer struct {
		Path      string `json:"path"`
		Size      int64  `json:"size"`
		UpdatedAt string `json:"updated_at"`
	}
	prefix := hash + "/"
	var files []fileAnswer
	for key, file := range f.files {
		if name, ok := strings.CutPrefix(key, prefix); ok {
			files = append(files, fileAnswer{Path: name, Size: int64(len(file.body)), UpdatedAt: file.updatedAt})
		}
	}
	sort.Slice(files, func(i, j int) bool { return files[i].Path < files[j].Path })
	if files == nil {
		files = []fileAnswer{}
	}
	answer := struct {
		fakeBinAnswer
		Files []fileAnswer `json:"files"`
	}{fakeBinJSON(hash, bin), files}
	writeFakeJSON(w, http.StatusOK, answer)
}

// servePatchBin mirrors PATCH /api/bins/{hash}: a field the body names replaces its
// value (the empty string clears it), a field it does not name stays, and 200
// answers the row as it now stands.
func (f *fakeServer) servePatchBin(w http.ResponseWriter, r *http.Request, hash string) {
	bin, known := f.bins[hash]
	if !known {
		http.Error(w, "unknown bin", http.StatusNotFound)
		return
	}
	if !f.binAuthorized(w, r, bin) {
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 4097))
	if err != nil {
		http.Error(w, "could not read the request", http.StatusBadRequest)
		return
	}
	rec := f.record(r)
	rec.body = string(body)
	f.patchCalls = append(f.patchCalls, rec)
	if len(body) == 0 {
		http.Error(w, "could not read the request", http.StatusBadRequest)
		return
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(body, &fields); err != nil {
		http.Error(w, "could not read the request", http.StatusBadRequest)
		return
	}
	for name, target := range map[string]*string{"title": &bin.title, "description": &bin.description} {
		raw, given := fields[name]
		if !given {
			continue
		}
		var value string
		if err := json.Unmarshal(raw, &value); err != nil {
			http.Error(w, "could not read the request", http.StatusBadRequest)
			return
		}
		*target = value
	}
	f.bins[hash] = bin
	writeFakeJSON(w, http.StatusOK, fakeBinJSON(hash, bin))
}

// servePut mirrors the file PUT: the ?raw query is the extraction opt-out, a
// gzipped tar body otherwise lands as its entries, and every success answers JSON
// — the stored row for one file, the created/replaced counts for an archive.
func (f *fakeServer) servePut(w http.ResponseWriter, r *http.Request, first, rest string, bin fakeBin) {
	if rest == "" {
		http.Error(w, "empty path", http.StatusBadRequest)
		return
	}
	if !f.binAuthorized(w, r, bin) {
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, f.bodyLimit+1))
	if err != nil {
		http.Error(w, "could not read body", http.StatusBadRequest)
		return
	}
	if int64(len(body)) > f.bodyLimit {
		http.Error(w, "body over 100 MiB", http.StatusRequestEntityTooLarge)
		return
	}
	if f.putFail != 0 && f.puts > f.putFailAfter {
		if f.putFailBody != "" {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(f.putFail)
			io.WriteString(w, f.putFailBody)
			return
		}
		http.Error(w, "injected failure", f.putFail)
		return
	}

	// The archive branch mirrors the real server's contract: a raw query parameter
	// present at all stores the body raw, and otherwise a gzipped tar body is
	// unpacked into files whose names carry the archive name's directory prefix —
	// the archive name itself is never stored.
	if _, keepRaw := r.URL.Query()["raw"]; !keepRaw && f.unpack && len(body) > 0 && body[0] == 0x1f && body[1] == 0x8b {
		created, replaced, err := f.unpackTarGz(first, rest, body)
		if err != nil {
			http.Error(w, "corrupt tar.gz archive", http.StatusBadRequest)
			return
		}
		status := http.StatusOK
		if created > 0 {
			status = http.StatusCreated
		}
		writeFakeJSON(w, status, struct {
			Created  int `json:"created"`
			Replaced int `json:"replaced"`
		}{created, replaced})
		return
	}

	key := first + "/" + rest
	_, replaced := f.files[key]
	f.files[key] = fakeFile{body: string(body), updatedAt: fakeFileUpdatedAt}
	if replaced {
		writeFakeJSON(w, http.StatusOK, struct {
			Path      string `json:"path"`
			Size      int64  `json:"size"`
			UpdatedAt string `json:"updated_at"`
		}{rest, int64(len(body)), fakeFileUpdatedAt})
		return
	}
	w.Header().Set("Location", "/"+key)
	writeFakeJSON(w, http.StatusCreated, struct {
		Path      string `json:"path"`
		Size      int64  `json:"size"`
		UpdatedAt string `json:"updated_at"`
	}{rest, int64(len(body)), fakeFileUpdatedAt})
}

// addBin registers a bin with the fake without going through POST, for the test that
// names one with --bin.
func (f *fakeServer) addBin(password string) string {
	return f.addBinMeta(password, "", "")
}

// addBinMeta registers a bin with its metadata too, so an inspect answer can be
// pinned without any upload.
func (f *fakeServer) addBinMeta(password, title, description string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	seq := len(f.bins) + 1
	hash := fmt.Sprintf("bin%04d", seq)
	f.bins[hash] = fakeBin{password: password, title: title, description: description, createdAt: fakeCreatedAt(seq)}
	return hash
}

// binMeta reads back what the fake holds for a bin, which is how the metadata tests say
// what the server actually stored.
func (f *fakeServer) binMeta(hash string) (string, string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	bin := f.bins[hash]
	return bin.title, bin.description
}

func (f *fakeServer) requestsSeen() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.requests
}

// putsSeen counts only the uploads, which is the number a no-retry assertion cares
// about: the create-bin POST is a separate request.
func (f *fakeServer) putsSeen() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.puts
}

// patchesSeen counts the PATCHes, which is how a test says a created bin took no second
// request and an existing one took exactly one.
func (f *fakeServer) patchesSeen() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.patches
}

func (f *fakeServer) binCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.bins)
}

func (f *fakeServer) stored(key string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.files[key].body
}

// setBodyLimit and setLog change the fake from the test goroutine, so the change
// goes through the lock the handler reads under.
func (f *fakeServer) setBodyLimit(limit int64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.bodyLimit = limit
}

// setUnpack turns the fake's archive branch on, and setPutFail answers every PUT
// with the given status. Both change from the test goroutine under the handler's lock.
func (f *fakeServer) setUnpack(on bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.unpack = on
}

func (f *fakeServer) setPutFail(status int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.putFail = status
}

// setPutFailBody answers the injected PUT refusals with this body, which is how a
// --json test hands the client a real error envelope. setPutFailAfter lets that
// many PUTs succeed first, which is how a test refuses a run's third file and not
// its first. Both change from the test goroutine under the handler's lock.
func (f *fakeServer) setPutFailBody(body string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.putFailBody = body
}

func (f *fakeServer) setPutFailAfter(n int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.putFailAfter = n
}

// setPageSize sizes the fake's GET /api/bins pages, which is how a list test forces
// a cursor walk across more than one page.
func (f *fakeServer) setPageSize(size int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.pageSize = size
}

// putQueries is each PUT's raw query in arrival order, "" when it carried none,
// which is how the archive tests assert the ?raw=1 opt-out is sent.
func (f *fakeServer) putQueries() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.putRawQueries...)
}

// putOrder is each PUT's URL path in arrival order, which is how the archive tests
// assert the upload order of a combined run.
func (f *fakeServer) putOrder() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.putPaths...)
}

// listRequests counts the GET /api/bins hits, which is how a list test says the
// cursor walk made one request per page and no more.
func (f *fakeServer) listRequests() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.listGets)
}

// inspectPathsSeen is each GET /api/bins/{hash} path in arrival order, which is how
// the describe tests pin the inspect route.
func (f *fakeServer) inspectPathsSeen() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.inspectPaths...)
}

// keyRequestPaths is each /api/key request path in arrival order, which is how the
// verify tests pin the key-check route.
func (f *fakeServer) keyRequestPaths() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.keyPaths...)
}

// createRecords is each POST /api/bins as it arrived, which is how the creation tests
// assert the JSON body fields and the absence of the retired X-Bin-* headers.
func (f *fakeServer) createRecords() []fakeRecord {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]fakeRecord(nil), f.creates...)
}

// patchRecords is each PATCH /api/bins/{hash} as it arrived, which is how the
// metadata tests assert the JSON patch body and the retired headers.
func (f *fakeServer) patchRecords() []fakeRecord {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]fakeRecord(nil), f.patchCalls...)
}

// deletesSeen counts the DELETEs, which is how a delete test says the client made exactly
// one request per path and never retried a refusal.
func (f *fakeServer) deletesSeen() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.deletes
}

// deleteOrder is each DELETE's URL path in arrival order.
func (f *fakeServer) deleteOrder() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.deletePaths...)
}

// deleteAuthNames is each DELETE's Basic Auth user name, "" when the request sent none.
func (f *fakeServer) deleteAuthNames() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.deleteAuths...)
}

// unpackTarGz runs under ServeHTTP's lock. Entries land under the upload name's
// parent directory like the real server puts them, and the counts answer how many
// entries were new and how many replaced a stored file.
func (f *fakeServer) unpackTarGz(bin, sub string, body []byte) (created, replaced int, err error) {
	gz, err := gzip.NewReader(bytes.NewReader(body))
	if err != nil {
		return 0, 0, err
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	prefix := path.Dir(sub) // "." for an archive at the bin root
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			return created, replaced, nil
		}
		if err != nil {
			return 0, 0, err
		}
		if hdr.Typeflag == tar.TypeDir {
			continue
		}
		name := hdr.Name
		if prefix != "." {
			name = path.Join(prefix, name)
		}
		content, err := io.ReadAll(tr)
		if err != nil {
			return 0, 0, err
		}
		key := bin + "/" + name
		if _, seen := f.files[key]; seen {
			replaced++
		} else {
			created++
		}
		f.files[key] = fakeFile{body: string(content), updatedAt: fakeFileUpdatedAt}
	}
}

func (f *fakeServer) setLog(w io.Writer) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.log = w
}

// setCreateBody makes POST /api/bins answer this body instead of the bin object,
// which is how a test hands the client an answer it must refuse.
func (f *fakeServer) setCreateBody(body string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.createBody = body
}

// runClient runs the client with its env already pointed at the fake and returns
// what it wrote to stdout and stderr.
func runClient(t *testing.T, stdin io.Reader, args ...string) (string, string, error) {
	t.Helper()
	var out, errs bytes.Buffer
	err := run(args, stdin, &out, &errs)
	return out.String(), errs.String(), err
}

// writeWorkDirFile writes a file into the test's working directory, making its
// parent directory when the name has one.
func writeWorkDirFile(t *testing.T, name, body string) {
	t.Helper()
	if dir := filepath.Dir(name); dir != "." {
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatalf("mkdir %s: %v", dir, err)
		}
	}
	if err := os.WriteFile(name, []byte(body), 0644); err != nil {
		t.Fatalf("write %s: %v", name, err)
	}
}

// readConfigFile reads .sandbin.yaml from the test's working directory.
func readConfigFile(t *testing.T) ([]byte, os.FileInfo) {
	t.Helper()
	info, err := os.Stat(configFileName)
	if err != nil {
		t.Fatalf("stat %s: %v", configFileName, err)
	}
	raw, err := os.ReadFile(configFileName)
	if err != nil {
		t.Fatalf("read %s: %v", configFileName, err)
	}
	return raw, info
}

// binHashOf pulls the hash out of the bin base URL the client printed last.
func binHashOf(t *testing.T, stdout string) string {
	t.Helper()
	lines := strings.Split(strings.TrimSuffix(stdout, "\n"), "\n")
	base := lines[len(lines)-1]
	hash := strings.Trim(strings.TrimPrefix(base, os.Getenv("SANDBIN_URL")+"/"), "/")
	if hash == "" || strings.Contains(hash, "/") {
		t.Fatalf("last stdout line %q is not a bin base URL", base)
	}
	return hash
}

func TestUploadsFilesAndPrintsTheBinURLLast(t *testing.T) {
	f := newFake(t, "test-key")
	for _, name := range []string{"index.html", "app.js", "style.css"} {
		writeWorkDirFile(t, name, "body of "+name)
	}

	stdout, stderr, err := runClient(t, nil, "upload", "index.html", "app.js", "style.css")
	if err != nil {
		t.Fatalf("run: %v; stderr %s", err, stderr)
	}
	if stderr != "" {
		t.Errorf("stderr = %q, want nothing on a successful run", stderr)
	}

	base := os.Getenv("SANDBIN_URL")
	want := "created " + base + "/bin0001/index.html\n" +
		"created " + base + "/bin0001/app.js\n" +
		"created " + base + "/bin0001/style.css\n" +
		base + "/bin0001/\n"
	if stdout != want {
		t.Errorf("stdout =\n%s\nwant\n%s", stdout, want)
	}
	if f.requestsSeen() != 4 {
		t.Errorf("requests = %d, want 1 POST and 3 PUTs", f.requestsSeen())
	}
	if got := f.stored("bin0001/app.js"); got != "body of app.js" {
		t.Errorf("stored app.js = %q, want the file's bytes", got)
	}
}

func TestSecondRunReusesTheConfigFileAndReportsUpdated(t *testing.T) {
	f := newFake(t, "test-key")
	writeWorkDirFile(t, "index.html", "<h1>First</h1>")

	stdout, stderr, err := runClient(t, nil, "upload", "index.html")
	if err != nil {
		t.Fatalf("first run: %v; stderr %s", err, stderr)
	}
	hash := binHashOf(t, stdout)

	writeWorkDirFile(t, "index.html", "<h1>Second</h1>")
	stdout, stderr, err = runClient(t, nil, "upload", "index.html")
	if err != nil {
		t.Fatalf("second run: %v; stderr %s", err, stderr)
	}

	base := os.Getenv("SANDBIN_URL")
	want := "updated " + base + "/" + hash + "/index.html\n" + base + "/" + hash + "/\n"
	if stdout != want {
		t.Errorf("second stdout =\n%s\nwant\n%s", stdout, want)
	}
	if f.binCount() != 1 {
		t.Errorf("bins = %d, want the config file's one bin", f.binCount())
	}
	if got := f.stored(hash + "/index.html"); got != "<h1>Second</h1>" {
		t.Errorf("stored index.html = %q, want the replaced bytes", got)
	}
}

func TestNewFlagCreatesASecondBin(t *testing.T) {
	f := newFake(t, "test-key")
	writeWorkDirFile(t, "index.html", "<h1>x</h1>")

	first, _, err := runClient(t, nil, "upload", "index.html")
	if err != nil {
		t.Fatalf("first run: %v", err)
	}
	oldHash := binHashOf(t, first)

	second, _, err := runClient(t, nil, "upload", "--new", "index.html")
	if err != nil {
		t.Fatalf("run with --new: %v", err)
	}
	newHash := binHashOf(t, second)
	if newHash == oldHash {
		t.Fatalf("--new reused bin %s, want a fresh bin", newHash)
	}
	if f.binCount() != 2 {
		t.Errorf("bins = %d, want 2", f.binCount())
	}

	cfgRaw, _ := readConfigFile(t)
	if !strings.Contains(string(cfgRaw), newHash) {
		t.Errorf("config file =\n%s\nwant it to remember the new bin %s", cfgRaw, newHash)
	}
	if strings.Contains(string(cfgRaw), oldHash) {
		t.Errorf("config file =\n%s\nwant the replaced bin gone", cfgRaw)
	}
}

// runAgainstRefusal runs the client's upload against a server that answers every request with
// one pinned refusal body, and hands back what the client printed. The bodies are the shapes
// the real server answers: the plain http.Error text and the JSON error envelope.
func runAgainstRefusal(t *testing.T, status int, contentType, body string) (string, string, error) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if contentType != "" {
			w.Header().Set("Content-Type", contentType)
		}
		w.WriteHeader(status)
		if body != "" {
			io.WriteString(w, body)
		}
	}))
	t.Cleanup(srv.Close)
	t.Setenv("SANDBIN_URL", srv.URL)
	t.Setenv("SANDBIN_API_KEY", "test-key")
	t.Setenv("SANDBIN_BIN_PASSWORD", "")
	t.Chdir(t.TempDir())
	writeWorkDirFile(t, "index.html", "<h1>x</h1>")
	return runClient(t, nil, "upload", "index.html")
}

// TestRelayReadsEnvelopeMessage is the client half of the JSON error envelope: a server
// answering {"status":"error","code":403,"message":"invalid API key"} relays as exactly the
// line the plain-text body used to give, never as the JSON itself.
func TestRelayReadsEnvelopeMessage(t *testing.T) {
	stdout, stderr, err := runAgainstRefusal(t, http.StatusForbidden, "application/json",
		`{"status":"error","code":403,"message":"invalid API key"}`+"\n")
	if err == nil {
		t.Fatalf("upload against a 403 envelope succeeded, want an error")
	}
	if want := "sandbin-client: 403 invalid API key\n"; stderr != want {
		t.Errorf("stderr = %q, want %q", stderr, want)
	}
	if stdout != "" {
		t.Errorf("stdout = %q, want nothing", stdout)
	}
}

// TestRelayFallsBackToPlainBody keeps the old reading for every body that is not the envelope:
// today's plain refusal text, a page from something that is not this server, and an empty body
// answering the status text instead.
func TestRelayFallsBackToPlainBody(t *testing.T) {
	for _, c := range []struct {
		status      int
		contentType string
		body        string
		want        string
	}{
		{http.StatusMethodNotAllowed, "text/plain; charset=utf-8", "method not allowed\n",
			"sandbin-client: 405 method not allowed\n"},
		{http.StatusInternalServerError, "text/html; charset=utf-8", "<h1>gone</h1>\n",
			"sandbin-client: 500 <h1>gone</h1>\n"},
		{http.StatusBadGateway, "", "",
			"sandbin-client: 502 502 Bad Gateway\n"},
	} {
		stdout, stderr, err := runAgainstRefusal(t, c.status, c.contentType, c.body)
		if err == nil {
			t.Errorf("upload against %d %q succeeded, want an error", c.status, c.body)
			continue
		}
		if stderr != c.want {
			t.Errorf("status %d body %q: stderr = %q, want %q", c.status, c.body, stderr, c.want)
		}
		if stdout != "" {
			t.Errorf("status %d: stdout = %q, want nothing", c.status, stdout)
		}
	}
}

// TestRelayEmptyEnvelopeMessageUsesStatus is ruling R5(1): an envelope whose message is empty
// is still an envelope — the relay names the status, never the raw JSON body.
func TestRelayEmptyEnvelopeMessageUsesStatus(t *testing.T) {
	stdout, stderr, err := runAgainstRefusal(t, http.StatusForbidden, "application/json",
		`{"status":"error","code":403,"message":""}`+"\n")
	if err == nil {
		t.Fatalf("upload against an empty-message envelope succeeded, want an error")
	}
	if want := "sandbin-client: 403 403 Forbidden\n"; stderr != want {
		t.Errorf("stderr = %q, want %q", stderr, want)
	}
	if stdout != "" {
		t.Errorf("stdout = %q, want nothing", stdout)
	}
}

func TestMissingAPIKeyFailsBeforeAnyRequest(t *testing.T) {
	f := newFake(t, "test-key")
	t.Setenv("SANDBIN_API_KEY", "")
	writeWorkDirFile(t, "index.html", "<h1>x</h1>")

	stdout, stderr, err := runClient(t, nil, "upload", "index.html")
	if err == nil {
		t.Fatalf("run without a key succeeded, want a startup error")
	}
	if !strings.Contains(stderr, "no API key: pass --api-key, set SANDBIN_API_KEY or run sandbin-client init") {
		t.Errorf("stderr = %q, want the refusal naming --api-key, SANDBIN_API_KEY and init", stderr)
	}
	if stdout != "" {
		t.Errorf("stdout = %q, want nothing", stdout)
	}
	if f.requestsSeen() != 0 {
		t.Errorf("requests = %d, want none", f.requestsSeen())
	}
}

func TestWrongAPIKeyReports403WithExactlyOneRequest(t *testing.T) {
	f := newFake(t, "test-key")
	t.Setenv("SANDBIN_API_KEY", "wrong-key")
	writeWorkDirFile(t, "index.html", "<h1>x</h1>")

	stdout, stderr, err := runClient(t, nil, "upload", "index.html")
	if err == nil {
		t.Fatalf("run with a wrong key succeeded, want an error")
	}
	if !strings.Contains(stderr, "403") || !strings.Contains(stderr, "invalid API key") {
		t.Errorf("stderr = %q, want 403 and the server's message", stderr)
	}
	if stdout != "" {
		t.Errorf("stdout = %q, want nothing", stdout)
	}
	// One request is the proof of no retry: a retrying client would log two here and
	// hand this address a second 30 minute penalty.
	if f.requestsSeen() != 1 {
		t.Errorf("requests = %d, want exactly 1", f.requestsSeen())
	}
	if _, err := os.Stat(configFileName); !os.IsNotExist(err) {
		t.Errorf("%s exists after a failed run, want no config file", configFileName)
	}
}

func TestBlockedAddressReports429WithTheWait(t *testing.T) {
	f := newFake(t, "test-key")
	writeWorkDirFile(t, "index.html", "<h1>x</h1>")

	t.Setenv("SANDBIN_API_KEY", "wrong-key")
	if _, _, err := runClient(t, nil, "upload", "index.html"); err == nil {
		t.Fatalf("the wrong-key run should have failed")
	}

	// The same address now holds the right key and is still blocked by its failure.
	stdout, stderr, err := runClient(t, nil, "upload", "index.html")
	if err == nil {
		t.Fatalf("the blocked run succeeded, want a 429")
	}
	if !strings.Contains(stderr, "429") || !strings.Contains(stderr, "too many bad API keys") {
		t.Errorf("stderr = %q, want 429 and the server's message", stderr)
	}
	// The fake blocks for 1800 seconds per failure, and this is the second failure.
	if !strings.Contains(stderr, "3600s") {
		t.Errorf("stderr = %q, want the Retry-After seconds", stderr)
	}
	if stdout != "" {
		t.Errorf("stdout = %q, want nothing", stdout)
	}
	if f.requestsSeen() != 2 {
		t.Errorf("requests = %d, want the wrong-key POST and the blocked POST", f.requestsSeen())
	}
}

func TestServerSide413NamesTheSizeLimit(t *testing.T) {
	withClientLimits(t, 1<<20, 4<<20)
	f := newFake(t, "test-key")
	f.setBodyLimit(8) // smaller than the client's own cap, so the server gets to answer 413
	writeWorkDirFile(t, "index.html", strings.Repeat("x", 20))

	_, stderr, err := runClient(t, nil, "upload", "index.html")
	if err == nil {
		t.Fatalf("run against an oversized body succeeded, want a 413")
	}
	if !strings.Contains(stderr, "413") || !strings.Contains(stderr, "100 MiB") {
		t.Errorf("stderr = %q, want 413 and the 100 MiB limit", stderr)
	}
	if f.putsSeen() != 1 {
		t.Errorf("PUTs = %d, want exactly 1", f.putsSeen())
	}
}

func TestMissingBinPasswordNamesTheEnvironmentVariable(t *testing.T) {
	f := newFake(t, "test-key")
	t.Setenv("SANDBIN_BIN_PASSWORD", "sesame")
	writeWorkDirFile(t, "index.html", "<h1>x</h1>")

	stdout, _, err := runClient(t, nil, "upload", "index.html")
	if err != nil {
		t.Fatalf("run with the bin password: %v", err)
	}
	hash := binHashOf(t, stdout)

	// The config file now says the bin is protected, and the password is gone.
	t.Setenv("SANDBIN_BIN_PASSWORD", "")
	_, stderr, err := runClient(t, nil, "upload", "index.html")
	if err == nil {
		t.Fatalf("run without the bin password succeeded, want a 401")
	}
	if !strings.Contains(stderr, "401") || !strings.Contains(stderr, "bin password required") {
		t.Errorf("stderr = %q, want 401 and the server's message", stderr)
	}
	if !strings.Contains(stderr, "SANDBIN_BIN_PASSWORD") {
		t.Errorf("stderr = %q, want the hint naming SANDBIN_BIN_PASSWORD", stderr)
	}
	if got := f.stored(hash + "/index.html"); got != "<h1>x</h1>" {
		t.Errorf("stored file after the 401 = %q, want the first upload intact", got)
	}
}

func TestProtectedStateWarnsBeforeTheRequest(t *testing.T) {
	f := newFake(t, "test-key")
	t.Setenv("SANDBIN_BIN_PASSWORD", "sesame")
	writeWorkDirFile(t, "index.html", "<h1>x</h1>")
	if _, _, err := runClient(t, nil, "upload", "index.html"); err != nil {
		t.Fatalf("run with the bin password: %v", err)
	}

	// The fake notes "request" into the same log the client writes to, so the order
	// of the lines says whether the warning came first.
	log := &orderLog{}
	f.setLog(log)
	t.Setenv("SANDBIN_BIN_PASSWORD", "")
	var out bytes.Buffer
	err := run([]string{"upload", "index.html"}, nil, &out, log)
	if err == nil {
		t.Fatalf("run without the bin password succeeded, want a 401")
	}

	lines := log.snapshot()
	if len(lines) < 2 {
		t.Fatalf("log = %q, want a warning and a request", lines)
	}
	if !strings.Contains(lines[0], "warning") || !strings.Contains(lines[0], "SANDBIN_BIN_PASSWORD") {
		t.Errorf("first log line = %q, want the warning naming SANDBIN_BIN_PASSWORD", lines[0])
	}
	if !strings.Contains(lines[1], "request") {
		t.Errorf("second log line = %q, want the request after the warning", lines[1])
	}
}

func TestStdinNeedsAName(t *testing.T) {
	f := newFake(t, "test-key")

	stdout, stderr, err := runClient(t, strings.NewReader("make: nothing to be done\n"), "upload")
	if err == nil {
		t.Fatalf("run with piped stdin and no --name succeeded, want an error")
	}
	if !strings.Contains(stderr, "--name") {
		t.Errorf("stderr = %q, want it to name --name", stderr)
	}
	if stdout != "" || f.requestsSeen() != 0 {
		t.Errorf("stdout = %q, requests = %d; want neither", stdout, f.requestsSeen())
	}
}

func TestNoArgumentsAndNoStdinIsAnError(t *testing.T) {
	f := newFake(t, "test-key")
	devNull, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatalf("open %s: %v", os.DevNull, err)
	}
	defer devNull.Close()

	stdout, stderr, err := runClient(t, devNull, "upload")
	if err == nil {
		t.Fatalf("run with no files and no stdin succeeded, want an error")
	}
	if !strings.Contains(stderr, "no files to upload") {
		t.Errorf("stderr = %q, want it to say there is nothing to upload", stderr)
	}
	if stdout != "" || f.requestsSeen() != 0 {
		t.Errorf("stdout = %q, requests = %d; want neither", stdout, f.requestsSeen())
	}
}

func TestNamedStdinNeedsAPipe(t *testing.T) {
	f := newFake(t, "test-key")
	devNull, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatalf("open %s: %v", os.DevNull, err)
	}
	defer devNull.Close()

	stdout, stderr, err := runClient(t, devNull, "upload", "--name", "build.ansi")
	if err == nil {
		t.Fatalf("run with --name and no stdin piped in succeeded, want an error")
	}
	if !strings.Contains(stderr, "got no stdin") {
		t.Errorf("stderr = %q, want it to say nothing was piped in", stderr)
	}
	if stdout != "" || f.requestsSeen() != 0 {
		t.Errorf("stdout = %q, requests = %d; want neither", stdout, f.requestsSeen())
	}

	// A real pipe carrying no bytes is still a deliberate empty upload.
	stdout, stderr, err = runClient(t, strings.NewReader(""), "upload", "--name", "empty.txt")
	if err != nil {
		t.Fatalf("run with an empty pipe: %v; stderr %s", err, stderr)
	}
	if !strings.Contains(stdout, "created ") {
		t.Errorf("stdout = %q, want the created line for the empty upload", stdout)
	}
}

func TestUploadsStdinAsANamedPath(t *testing.T) {
	f := newFake(t, "test-key")

	stdout, stderr, err := runClient(t, strings.NewReader("\x1b[1mmake\x1b[0m ok\n"), "upload", "--name", "build.ansi")
	if err != nil {
		t.Fatalf("run: %v; stderr %s", err, stderr)
	}
	hash := binHashOf(t, stdout)
	if !strings.HasPrefix(stdout, "created "+os.Getenv("SANDBIN_URL")+"/"+hash+"/build.ansi\n") {
		t.Errorf("stdout = %q, want a created line for build.ansi", stdout)
	}
	if got := f.stored(hash + "/build.ansi"); got != "\x1b[1mmake\x1b[0m ok\n" {
		t.Errorf("stored build.ansi = %q, want the piped bytes", got)
	}

	stdout, _, err = runClient(t, strings.NewReader("second run\n"), "upload", "--name", "build.ansi")
	if err != nil {
		t.Fatalf("second run: %v", err)
	}
	if !strings.HasPrefix(stdout, "updated "+os.Getenv("SANDBIN_URL")+"/"+hash+"/build.ansi\n") {
		t.Errorf("second stdout = %q, want an updated line", stdout)
	}
}

func TestRefusesBadNamesLocallyWithNoRequest(t *testing.T) {
	f := newFake(t, "test-key")

	for _, bad := range []struct {
		name string
		want string
	}{
		{"/etc/passwd", "path must be relative"},
		{"../secret", "path must not escape the bin"},
		{"a/../../secret", "path must not escape the bin"},
		{"a\\b", "path may not contain backslashes"},
		{strings.Repeat("x", maxPathLen+1), "path too long"},
		{strings.Repeat("a/", maxPathSegs) + "x", "path has too many segments"},
		{"", "empty path"},
		{".", "empty path"},
		{"bad\nname", "path may not contain control characters"},
	} {
		stdout, stderr, err := runClient(t, nil, "upload", bad.name)
		if err == nil {
			t.Errorf("run with %q succeeded, want a local refusal", bad.name)
			continue
		}
		if !strings.Contains(stderr, bad.want) {
			t.Errorf("stderr for %q = %q, want %q", bad.name, stderr, bad.want)
		}
		if stdout != "" {
			t.Errorf("stdout for %q = %q, want nothing", bad.name, stdout)
		}
	}
	if f.requestsSeen() != 0 {
		t.Errorf("requests = %d, want none: a bad name is refused locally", f.requestsSeen())
	}
}

func TestLengthLimitCountsTheUploadedName(t *testing.T) {
	f := newFake(t, "test-key")
	// 255 bytes, storable on disk, but 257 raw characters once "./" is added: only
	// the cleaned name, which is what the server sees, may touch the 256 limit.
	name := strings.Repeat("l", 251) + ".txt"
	writeWorkDirFile(t, name, "at the limit")

	stdout, stderr, err := runClient(t, nil, "upload", "./"+name)
	if err != nil {
		t.Fatalf("run: %v; stderr %s", err, stderr)
	}
	hash := binHashOf(t, stdout)
	if got := f.stored(hash + "/" + name); got != "at the limit" {
		t.Errorf("stored %q, want the file's bytes", got)
	}

	// One character past the limit is refused locally, measured the way the server measures it.
	_, stderr, err = runClient(t, nil, "upload", "./"+strings.Repeat("x", maxPathLen+1))
	if err == nil {
		t.Fatalf("run with a %d character name succeeded, want a local refusal", maxPathLen+1)
	}
	if !strings.Contains(stderr, "path too long") {
		t.Errorf("stderr = %q, want it to name the length limit", stderr)
	}
}

func TestDefaultClientLimitsAndTimeout(t *testing.T) {
	if maxBodyBytes != 100<<20 {
		t.Errorf("maxBodyBytes = %d, want %d (100 MiB)", maxBodyBytes, 100<<20)
	}
	if maxExtractTotal != 512<<20 {
		t.Errorf("maxExtractTotal = %d, want %d (512 MiB)", maxExtractTotal, 512<<20)
	}

	c, err := newClient("https://example.com", "test-key", "")
	if err != nil {
		t.Fatalf("newClient: %v", err)
	}
	if c.http.Timeout != 5*time.Minute {
		t.Errorf("client HTTP timeout = %v, want %v", c.http.Timeout, 5*time.Minute)
	}

	f := newFake(t, "test-key")
	payload := strings.Repeat("a", 2<<20)
	writeWorkDirFile(t, "two-mib.bin", payload)

	if _, stderr, err := runClient(t, nil, "upload", "two-mib.bin"); err != nil {
		t.Fatalf("upload 2 MiB file: %v; stderr %s", err, stderr)
	}
	if len(f.stored("bin0001/two-mib.bin")) != len(payload) {
		t.Errorf("stored size = %d, want %d", len(f.stored("bin0001/two-mib.bin")), len(payload))
	}
}

// withClientLimits temporarily scales the client's local byte caps for the duration of a test
// so boundary and archive-limit tests stay fast and memory-safe under -race.
func withClientLimits(t *testing.T, body, extract int64) {
	t.Helper()
	oldBody, oldExtract := maxBodyBytes, maxExtractTotal
	maxBodyBytes, maxExtractTotal = body, extract
	t.Cleanup(func() {
		maxBodyBytes, maxExtractTotal = oldBody, oldExtract
	})
}

func TestRefusesALargeFileLocallyWithNoRequest(t *testing.T) {
	withClientLimits(t, 1<<20, 4<<20)
	f := newFake(t, "test-key")
	writeWorkDirFile(t, "huge.txt", strings.Repeat("x", int(2*maxBodyBytes)))

	_, stderr, err := runClient(t, nil, "upload", "huge.txt")
	if err == nil {
		t.Fatalf("run with an oversized file succeeded, want a local refusal")
	}
	if !strings.Contains(stderr, "100 MiB") {
		t.Errorf("stderr = %q, want it to name the 100 MiB limit", stderr)
	}
	if f.requestsSeen() != 0 {
		t.Errorf("requests = %d, want none", f.requestsSeen())
	}
}

func TestAcceptsAFileAtTheSizeLimit(t *testing.T) {
	withClientLimits(t, 1<<20, 4<<20)
	f := newFake(t, "test-key")
	writeWorkDirFile(t, "exact.txt", strings.Repeat("x", int(maxBodyBytes)))

	if _, stderr, err := runClient(t, nil, "upload", "exact.txt"); err != nil {
		t.Fatalf("run at the body limit: %v; stderr %s", err, stderr)
	}
	if int64(len(f.stored("bin0001/exact.txt"))) != maxBodyBytes {
		t.Errorf("stored size = %d, want %d", len(f.stored("bin0001/exact.txt")), maxBodyBytes)
	}
}

func TestRefusesOversizedStdinLocallyWithNoRequest(t *testing.T) {
	withClientLimits(t, 1<<20, 4<<20)
	f := newFake(t, "test-key")

	_, stderr, err := runClient(t, strings.NewReader(strings.Repeat("x", int(2*maxBodyBytes))), "upload", "--name", "stream.txt")
	if err == nil {
		t.Fatalf("run with oversized stdin succeeded, want a local refusal")
	}
	if !strings.Contains(stderr, "100 MiB") {
		t.Errorf("stderr = %q, want it to name the 100 MiB limit", stderr)
	}
	if f.requestsSeen() != 0 {
		t.Errorf("requests = %d, want none", f.requestsSeen())
	}
}

func TestCorruptConfigFileIsAnErrorNamingIt(t *testing.T) {
	f := newFake(t, "test-key")
	writeWorkDirFile(t, "index.html", "<h1>x</h1>")
	writeWorkDirFile(t, configFileName, "not: [valid")

	_, stderr, err := runClient(t, nil, "upload", "index.html")
	if err == nil {
		t.Fatalf("run against a corrupt config file succeeded, want an error")
	}
	if !strings.Contains(stderr, configFileName) {
		t.Errorf("stderr = %q, want it to name %s", stderr, configFileName)
	}
	// The point of the error: no silent second bin for one prototype.
	if f.binCount() != 0 || f.requestsSeen() != 0 {
		t.Errorf("bins = %d, requests = %d; want a run that made no request", f.binCount(), f.requestsSeen())
	}
}

func TestConfigFileWithoutABinGetsAFreshBin(t *testing.T) {
	// A file like the one init writes — a url, no bin yet — is a legal file, not
	// a corrupt one: the run makes the bin and writes it back.
	f := newFake(t, "test-key")
	writeWorkDirFile(t, "index.html", "<h1>x</h1>")
	writeWorkDirFile(t, configFileName, "sandbin_url: "+os.Getenv("SANDBIN_URL")+"\n")

	stdout, stderr, err := runClient(t, nil, "upload", "index.html")
	if err != nil {
		t.Fatalf("run against a bin-less config file: %v; stderr %s", err, stderr)
	}
	hash := binHashOf(t, stdout)
	if f.binCount() != 1 {
		t.Errorf("bins = %d, want the one fresh bin", f.binCount())
	}
	cfgRaw, _ := readConfigFile(t)
	var cfg clientConfig
	if err := yaml.Unmarshal(cfgRaw, &cfg); err != nil {
		t.Fatalf("parse %s: %v", configFileName, err)
	}
	if cfg.Bin != hash {
		t.Errorf("%s =\n%s\nwant the file rewritten with the bin %s", configFileName, cfgRaw, hash)
	}
}

func TestConfigFileForAnotherUrlStartsAFreshBin(t *testing.T) {
	f := newFake(t, "test-key")
	writeWorkDirFile(t, "index.html", "<h1>x</h1>")
	writeWorkDirFile(t, configFileName, "sandbin_url: http://other.invalid\nbin: ffffffff\nprotected: false\n")

	stdout, _, err := runClient(t, nil, "upload", "index.html")
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	hash := binHashOf(t, stdout)
	if hash == "ffffffff" {
		t.Fatalf("the client uploaded into another server's bin, want a new bin")
	}
	if f.binCount() != 1 {
		t.Errorf("bins = %d, want 1 newly created bin", f.binCount())
	}
	cfgRaw, _ := readConfigFile(t)
	if !strings.Contains(string(cfgRaw), os.Getenv("SANDBIN_URL")) {
		t.Errorf("config file =\n%s\nwant it rewritten to the url in use", cfgRaw)
	}
}

// TestURLPrecedenceFlagEnvFileThenRefusal walks the whole url ladder: the flag beats the
// env, the env beats the file, and nothing anywhere refuses.
func TestURLPrecedenceFlagEnvFileThenRefusal(t *testing.T) {
	f1 := newFake(t, "test-key")
	url1 := os.Getenv("SANDBIN_URL")
	f2, url2 := newFakeAt(t, "test-key")
	writeWorkDirFile(t, "index.html", "<h1>x</h1>")

	// file > default: with no env the file's url is the one in use.
	t.Setenv("SANDBIN_URL", "")
	writeWorkDirFile(t, configFileName, "sandbin_url: "+url1+"\n")
	if _, stderr, err := runClient(t, nil, "upload", "index.html"); err != nil {
		t.Fatalf("file-url run: %v; stderr %s", err, stderr)
	}
	if f1.requestsSeen() != 2 || f2.requestsSeen() != 0 {
		t.Errorf("requests = f1 %d, f2 %d; want the file's server used and the other idle", f1.requestsSeen(), f2.requestsSeen())
	}

	// env > file: the env points at the other server, and the file follows it.
	t.Setenv("SANDBIN_URL", url2)
	if _, stderr, err := runClient(t, nil, "upload", "index.html"); err != nil {
		t.Fatalf("env-url run: %v; stderr %s", err, stderr)
	}
	if f1.requestsSeen() != 2 || f2.requestsSeen() != 2 {
		t.Errorf("requests = f1 %d, f2 %d; want the env's server used and the file's idle", f1.requestsSeen(), f2.requestsSeen())
	}

	// flag > env: the flag points back at the first server.
	if _, stderr, err := runClient(t, nil, "upload", "--url", url1, "index.html"); err != nil {
		t.Fatalf("flag-url run: %v; stderr %s", err, stderr)
	}
	if f1.requestsSeen() != 4 || f2.requestsSeen() != 2 {
		t.Errorf("requests = f1 %d, f2 %d; want the flag's server used", f1.requestsSeen(), f2.requestsSeen())
	}

	// no url anywhere: the refusal names the fix, and defaultURL is gone from it.
	t.Setenv("SANDBIN_URL", "")
	if err := os.Remove(configFileName); err != nil {
		t.Fatalf("remove %s: %v", configFileName, err)
	}
	_, stderr, err := runClient(t, nil, "upload", "index.html")
	if err == nil {
		t.Fatalf("run with no server url succeeded, want the refusal")
	}
	if !strings.Contains(stderr, "no server URL: pass --url, set SANDBIN_URL or run sandbin-client init") {
		t.Errorf("stderr = %q, want the refusal wording", stderr)
	}
	if strings.Contains(stderr, defaultURL) {
		t.Errorf("stderr = %q, want %s absent from the refusal", stderr, defaultURL)
	}
	if f1.requestsSeen() != 4 || f2.requestsSeen() != 2 {
		t.Errorf("requests = f1 %d, f2 %d; want neither fake server touched", f1.requestsSeen(), f2.requestsSeen())
	}
	if _, statErr := os.Stat(configFileName); !errors.Is(statErr, os.ErrNotExist) {
		t.Errorf("stat %s = %v, want no config file written", configFileName, statErr)
	}
}

// TestNoServerURLRefusesNamingInit is the fresh CI directory with neither variable:
// the upload refuses in one line naming --url, SANDBIN_URL and init, makes no request,
// and leaves no half-written setup behind.
func TestNoServerURLRefusesNamingInit(t *testing.T) {
	f := newFake(t, "test-key")
	t.Setenv("SANDBIN_URL", "")
	writeWorkDirFile(t, "index.html", "<h1>x</h1>")

	_, stderr, err := runClient(t, nil, "upload", "index.html")
	if err == nil {
		t.Fatalf("upload with no server url succeeded, want the refusal")
	}
	want := "sandbin-client: no server URL: pass --url, set SANDBIN_URL or run sandbin-client init\n"
	if stderr != want {
		t.Errorf("stderr = %q, want the refusal word-for-word:\n%q", stderr, want)
	}
	if f.requestsSeen() != 0 {
		t.Errorf("requests = %d, want none before the refusal", f.requestsSeen())
	}
	if _, err := os.Stat(configFileName); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("stat %s = %v, want no config file written", configFileName, err)
	}
}

// TestEveryVerbRefusesWithoutAServerURL runs the same fresh-directory setup through
// delete, describe and list: every verb reads settings before anything else, so each
// inherits the url refusal. The key is cleared too: describe proves it reaches the url
// refusal while still needing no key, and the other two name the url first.
func TestEveryVerbRefusesWithoutAServerURL(t *testing.T) {
	f := newFake(t, "test-key")
	t.Setenv("SANDBIN_URL", "")
	t.Setenv("SANDBIN_API_KEY", "")
	writeWorkDirFile(t, "index.html", "<h1>x</h1>")

	for _, args := range [][]string{{"delete", "index.html"}, {"describe"}, {"list"}} {
		_, stderr, err := runClient(t, nil, args...)
		if err == nil {
			t.Fatalf("%s with no server url succeeded, want the refusal", args[0])
		}
		if !strings.Contains(stderr, "no server URL: pass --url, set SANDBIN_URL or run sandbin-client init") {
			t.Errorf("%s: stderr = %q, want the url refusal wording", args[0], stderr)
		}
		if f.requestsSeen() != 0 {
			t.Errorf("%s: requests = %d, want none before the refusal", args[0], f.requestsSeen())
		}
	}
}

// TestSettingsRefusalDoesNotConsumeStdin: a piped upload the url refusal stops leaves
// its stream untouched — reading settings never reads stdin.
func TestSettingsRefusalDoesNotConsumeStdin(t *testing.T) {
	f := newFake(t, "test-key")
	t.Setenv("SANDBIN_URL", "")

	stdin := strings.NewReader("piped body\n")
	stdout, stderr, err := runClient(t, stdin, "upload", "--name", "build.ansi")
	if err == nil {
		t.Fatalf("piped upload with no server url succeeded, want the refusal")
	}
	want := "sandbin-client: no server URL: pass --url, set SANDBIN_URL or run sandbin-client init\n"
	if stderr != want {
		t.Errorf("stderr = %q, want the refusal line only:\n%q", stderr, want)
	}
	if stdout != "" {
		t.Errorf("stdout = %q, want nothing", stdout)
	}
	if f.requestsSeen() != 0 {
		t.Errorf("requests = %d, want none", f.requestsSeen())
	}
	if rest, readErr := io.ReadAll(stdin); readErr != nil || string(rest) != "piped body\n" {
		t.Errorf("stdin left %q (read err %v), want the pipe untouched", rest, readErr)
	}
	if _, err := os.Stat(configFileName); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("stat %s = %v, want nothing written", configFileName, err)
	}
}

// TestEmptyFlagURLIsNoURLAtAll: --url "" contributes nothing, it is not "the empty
// string is my server".
func TestEmptyFlagURLIsNoURLAtAll(t *testing.T) {
	f := newFake(t, "test-key")
	t.Setenv("SANDBIN_URL", "")
	writeWorkDirFile(t, "index.html", "<h1>x</h1>")

	_, stderr, err := runClient(t, nil, "upload", "--url", "", "index.html")
	if err == nil {
		t.Fatalf(`upload --url "" with no other url succeeded, want the refusal`)
	}
	if !strings.Contains(stderr, "no server URL: pass --url, set SANDBIN_URL or run sandbin-client init") {
		t.Errorf("stderr = %q, want the url refusal wording", stderr)
	}
	if f.requestsSeen() != 0 {
		t.Errorf("requests = %d, want none", f.requestsSeen())
	}
	if _, err := os.Stat(configFileName); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("stat %s = %v, want nothing written", configFileName, err)
	}
}

// TestAPIKeyPrecedenceFlagEnvFile walks the key ladder: the flag beats the env, the
// env beats the file, and a file key alone is enough to run.
func TestAPIKeyPrecedenceFlagEnvFile(t *testing.T) {
	f := newFake(t, "test-key")
	url1 := os.Getenv("SANDBIN_URL")
	writeWorkDirFile(t, "index.html", "<h1>x</h1>")

	// file alone: with no env the file's key is the one sent.
	t.Setenv("SANDBIN_API_KEY", "")
	writeWorkDirFile(t, configFileName, "sandbin_url: "+url1+"\napi_key: test-key\n")
	if _, stderr, err := runClient(t, nil, "upload", "index.html"); err != nil {
		t.Fatalf("file-key run: %v; stderr %s", err, stderr)
	}
	if f.requestsSeen() != 2 {
		t.Errorf("requests = %d, want the file key accepted", f.requestsSeen())
	}

	// env > file: the file holds a wrong key, the env the right one.
	writeWorkDirFile(t, configFileName, "sandbin_url: "+url1+"\napi_key: wrong-file-key\n")
	t.Setenv("SANDBIN_API_KEY", "test-key")
	if _, stderr, err := runClient(t, nil, "upload", "index.html"); err != nil {
		t.Fatalf("env-key run: %v; stderr %s", err, stderr)
	}
	if f.requestsSeen() != 4 {
		t.Errorf("requests = %d, want the env key accepted over the file key", f.requestsSeen())
	}

	// flag > env: the env holds a wrong key, the flag the right one.
	t.Setenv("SANDBIN_API_KEY", "wrong-env-key")
	if _, stderr, err := runClient(t, nil, "upload", "--api-key", "test-key", "index.html"); err != nil {
		t.Fatalf("flag-key run: %v; stderr %s", err, stderr)
	}
	// One PUT only: the flag key is accepted and the file's bin is the one reused.
	if f.requestsSeen() != 5 || f.binCount() != 2 {
		t.Errorf("requests = %d, bins = %d; want the flag key accepted over the env key reusing the file's bin", f.requestsSeen(), f.binCount())
	}
}

// TestEnvUrlOverrideDoesNotReuseTheConfigBin is the URL-match rule for real: a bin
// made for one server is never carried to another, and the new server gets its own bin.
func TestEnvUrlOverrideDoesNotReuseTheConfigBin(t *testing.T) {
	f1 := newFake(t, "test-key")
	url1 := os.Getenv("SANDBIN_URL")
	writeWorkDirFile(t, "index.html", "<h1>x</h1>")

	first, _, err := runClient(t, nil, "upload", "index.html")
	if err != nil {
		t.Fatalf("first run: %v", err)
	}
	if !strings.Contains(first, url1) {
		t.Fatalf("first stdout =\n%s\nwant it under %s", first, url1)
	}

	f2, url2 := newFakeAt(t, "test-key")
	t.Setenv("SANDBIN_URL", url2)
	second, stderr, err := runClient(t, nil, "upload", "index.html")
	if err != nil {
		t.Fatalf("run on the other url: %v; stderr %s", err, stderr)
	}
	if !strings.Contains(second, url2) || strings.Contains(second, url1) {
		t.Fatalf("second stdout =\n%s\nwant it under %s alone, never the file's old server", second, url2)
	}
	hash2 := binHashOf(t, second)
	if f1.requestsSeen() != 2 {
		t.Errorf("requests at the file's server = %d, want the override run to leave it alone", f1.requestsSeen())
	}
	if f2.binCount() != 1 {
		t.Errorf("bins at the override server = %d, want one fresh bin", f2.binCount())
	}

	// Back under the file's url the new bin is reused as the file's own.
	t.Setenv("SANDBIN_URL", "")
	third, _, err := runClient(t, nil, "upload", "index.html")
	if err != nil {
		t.Fatalf("run back on the file's url: %v", err)
	}
	if want := "updated " + url2 + "/" + hash2 + "/index.html\n"; !strings.HasPrefix(third, want) {
		t.Errorf("stdout =\n%s\nwant %s", third, want)
	}
	if f2.binCount() != 1 {
		t.Errorf("bins = %d, want the file's bin reused", f2.binCount())
	}
}

// TestNewRunKeepsTheConfigFileAPIKey: --new replaces url/bin/protected, and the key
// a previous init left in the file survives untouched.
func TestNewRunKeepsTheConfigFileAPIKey(t *testing.T) {
	f := newFake(t, "test-key")
	url1 := os.Getenv("SANDBIN_URL")
	writeWorkDirFile(t, "index.html", "<h1>x</h1>")
	writeWorkDirFile(t, configFileName, "sandbin_url: "+url1+"\napi_key: test-key\n")
	t.Setenv("SANDBIN_API_KEY", "") // the key must come from the file for the run to work at all

	first, _, err := runClient(t, nil, "upload", "index.html")
	if err != nil {
		t.Fatalf("first run: %v", err)
	}
	hash1 := binHashOf(t, first)

	second, _, err := runClient(t, nil, "upload", "--new", "index.html")
	if err != nil {
		t.Fatalf("run with --new: %v", err)
	}
	hash2 := binHashOf(t, second)
	if hash2 == hash1 {
		t.Fatalf("--new reused bin %s", hash2)
	}
	if f.binCount() != 2 {
		t.Errorf("bins = %d, want the first bin and the --new bin", f.binCount())
	}

	cfgRaw, _ := readConfigFile(t)
	var cfg clientConfig
	if err := yaml.Unmarshal(cfgRaw, &cfg); err != nil {
		t.Fatalf("parse %s: %v", configFileName, err)
	}
	if cfg.APIKey != "test-key" || cfg.Bin != hash2 || cfg.URL != url1 {
		t.Errorf("%s =\n%s\nwant the new bin, the same url and the file's api_key kept", configFileName, cfgRaw)
	}
}

// TestUploadRunNeverStoresAnEnvOrFlagKey is the api_key persistence rule: an ordinary
// upload run writes url/bin/protected and leaves the file's api_key empty.
func TestUploadRunNeverStoresAnEnvOrFlagKey(t *testing.T) {
	f := newFake(t, "test-key")
	writeWorkDirFile(t, "index.html", "<h1>x</h1>")

	// The env key is spent on the request, never saved.
	if _, stderr, err := runClient(t, nil, "upload", "index.html"); err != nil {
		t.Fatalf("env-key run: %v; stderr %s", err, stderr)
	}
	var cfg clientConfig
	cfgRaw, _ := readConfigFile(t)
	if err := yaml.Unmarshal(cfgRaw, &cfg); err != nil {
		t.Fatalf("parse %s: %v", configFileName, err)
	}
	if cfg.APIKey != "" {
		t.Errorf("%s =\n%s\nwant no api_key written from the env", configFileName, cfgRaw)
	}

	// The same for a flag key, with the env empty and the file holding none.
	t.Setenv("SANDBIN_API_KEY", "")
	if _, stderr, err := runClient(t, nil, "upload", "--api-key", "test-key", "index.html"); err != nil {
		t.Fatalf("flag-key run: %v; stderr %s", err, stderr)
	}
	cfgRaw, _ = readConfigFile(t)
	if err := yaml.Unmarshal(cfgRaw, &cfg); err != nil {
		t.Fatalf("parse %s: %v", configFileName, err)
	}
	if cfg.APIKey != "" {
		t.Errorf("%s =\n%s\nwant the api_key still empty after a flag-key run", configFileName, cfgRaw)
	}
	if f.binCount() != 1 {
		t.Errorf("bins = %d, want the file's bin reused for the flag-key run", f.binCount())
	}
}

func TestBinAndUrlFlagsNeedNoConfigFile(t *testing.T) {
	f := newFake(t, "test-key")
	hash := f.addBin("")
	writeWorkDirFile(t, "index.html", "<h1>x</h1>")

	stdout, stderr, err := runClient(t, nil, "upload", "--bin", hash, "index.html")
	if err != nil {
		t.Fatalf("run with --bin: %v; stderr %s", err, stderr)
	}
	if !strings.Contains(stdout, "/"+hash+"/index.html") || !strings.HasSuffix(stdout, "/"+hash+"/\n") {
		t.Errorf("stdout =\n%s\nwant the named bin's URLs", stdout)
	}
	if f.binCount() != 1 {
		t.Errorf("bins = %d, want only the named bin", f.binCount())
	}
	if _, err := os.Stat(configFileName); !os.IsNotExist(err) {
		t.Errorf("%s exists after a --bin run, want no config file", configFileName)
	}

	// The "/abc1234/" shape a created bin was printed as is accepted too.
	stdout, _, err = runClient(t, nil, "upload", "--bin", "/"+hash+"/", "index.html")
	if err != nil {
		t.Fatalf("run with --bin /hash/: %v", err)
	}
	if !strings.Contains(stdout, "updated "+os.Getenv("SANDBIN_URL")+"/"+hash+"/index.html") {
		t.Errorf("stdout =\n%s\nwant an updated line in the same bin", stdout)
	}
	if f.binCount() != 1 {
		t.Errorf("bins = %d, want no extra bin", f.binCount())
	}
}

func TestConfigFileIsPrivateAndHoldsNoBinPassword(t *testing.T) {
	const apiKey = "sekret-api-key"
	const binPassword = "sekret-bin-password"
	newFake(t, apiKey)
	t.Setenv("SANDBIN_BIN_PASSWORD", binPassword)
	writeWorkDirFile(t, "index.html", "<h1>x</h1>")

	stdout, _, err := runClient(t, nil, "upload", "index.html")
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	hash := binHashOf(t, stdout)

	raw, info := readConfigFile(t)
	if perm := info.Mode().Perm(); perm != 0600 {
		t.Errorf("%s mode = %o, want 0600", configFileName, perm)
	}
	if text := string(raw); strings.Contains(text, binPassword) || strings.Contains(text, apiKey) {
		t.Errorf("%s = %q, want neither secret in it: an upload run never stores a key", configFileName, text)
	}

	var cfg clientConfig
	if err := yaml.Unmarshal(raw, &cfg); err != nil {
		t.Fatalf("parse %s: %v", configFileName, err)
	}
	if cfg.URL != os.Getenv("SANDBIN_URL") || cfg.Bin != hash || !cfg.Protected || cfg.APIKey != "" {
		t.Errorf("%s = %+v, want the url, the bin and protected true with no api_key", configFileName, cfg)
	}
}

func TestFailureAfterASuccessfulUploadPrintsNothingOnStdout(t *testing.T) {
	f := newFake(t, "test-key")
	f.setBodyLimit(8)
	writeWorkDirFile(t, "small.txt", "fits")
	writeWorkDirFile(t, "big.txt", strings.Repeat("x", 20))

	stdout, _, err := runClient(t, nil, "upload", "small.txt", "big.txt")
	if err == nil {
		t.Fatalf("run with a refused second file succeeded, want an error")
	}
	if stdout != "" {
		t.Errorf("stdout = %q, want nothing when the run failed", stdout)
	}
	if f.putsSeen() != 2 {
		t.Errorf("PUTs = %d, want the accepted PUT and the refused PUT", f.putsSeen())
	}
}

func TestRefusedServerGivesAReadableError(t *testing.T) {
	f := newFake(t, "test-key")
	writeWorkDirFile(t, "index.html", "<h1>x</h1>")

	// A url with nothing behind it: the client must answer, not hang.
	stdout, stderr, err := runClient(t, nil, "upload", "--url", "http://127.0.0.1:1", "index.html")
	if err == nil {
		t.Fatalf("run against a dead url succeeded, want an error")
	}
	if !strings.Contains(stderr, "http://127.0.0.1:1") {
		t.Errorf("stderr = %q, want it to name the url it tried", stderr)
	}
	if stdout != "" || f.requestsSeen() != 0 {
		t.Errorf("stdout = %q, requests = %d; want neither", stdout, f.requestsSeen())
	}
}

func TestRejectsAnInvalidBaseUrlBeforeAnyRequest(t *testing.T) {
	f := newFake(t, "test-key")
	writeWorkDirFile(t, "index.html", "<h1>x</h1>")

	for _, bad := range []string{"not-a-url", "ftp://localhost:8080", "http://localhost:8080/?next=1", "http://localhost:8080/#top"} {
		_, stderr, err := runClient(t, nil, "upload", "--url", bad, "index.html")
		if err == nil {
			t.Errorf("--url %q succeeded, want a startup error", bad)
			continue
		}
		if !strings.Contains(stderr, bad) {
			t.Errorf("stderr for --url %q = %q, want it to name the url", bad, stderr)
		}
	}
	if f.requestsSeen() != 0 {
		t.Errorf("requests = %d, want none", f.requestsSeen())
	}
}

func TestOddFileNamesReachTheServerAsAPath(t *testing.T) {
	f := newFake(t, "test-key")

	for _, name := range []string{"a b#c.js", "quote's.md", "percent%20.md", "ünïcödé.md", "sub dir/page 1.html", "./-dash.md"} {
		writeWorkDirFile(t, name, "body of "+name)
		stdout, stderr, err := runClient(t, nil, "upload", name)
		if err != nil {
			t.Errorf("run with %q: %v; stderr %s", name, err, stderr)
			continue
		}
		hash := binHashOf(t, stdout)
		stored := strings.TrimPrefix(name, "./")
		if got := f.stored(hash + "/" + stored); got != "body of "+name {
			t.Errorf("stored key for %q = %q, want the name as a path with no query or fragment", name, got)
		}
	}
}

func TestSubdirectoryNamesAreUploadedAsGiven(t *testing.T) {
	f := newFake(t, "test-key")
	if err := os.MkdirAll("prototype", 0755); err != nil {
		t.Fatalf("mkdir prototype: %v", err)
	}
	writeWorkDirFile(t, "prototype/app.js", "console.log(1)\n")

	stdout, stderr, err := runClient(t, nil, "upload", "prototype/app.js", "./prototype/app.js")
	if err != nil {
		t.Fatalf("run: %v; stderr %s", err, stderr)
	}
	hash := binHashOf(t, stdout)
	base := os.Getenv("SANDBIN_URL") + "/" + hash
	want := "created " + base + "/prototype/app.js\n" +
		"updated " + base + "/prototype/app.js\n" +
		base + "/\n"
	if stdout != want {
		t.Errorf("stdout =\n%s\nwant\n%s", stdout, want)
	}
	if got := f.stored(hash + "/prototype/app.js"); got != "console.log(1)\n" {
		t.Errorf("stored prototype/app.js = %q, want the file's bytes", got)
	}
}

func TestBinAndNewTogetherAreRefused(t *testing.T) {
	f := newFake(t, "test-key")
	writeWorkDirFile(t, "index.html", "<h1>x</h1>")

	_, stderr, err := runClient(t, nil, "upload", "--bin", "bin0001", "--new", "index.html")
	if err == nil {
		t.Fatalf("run with both --bin and --new succeeded, want an error")
	}
	if !strings.Contains(stderr, "--bin or --new") {
		t.Errorf("stderr = %q, want it to name the two flags it cannot combine", stderr)
	}
	if f.requestsSeen() != 0 {
		t.Errorf("requests = %d, want none", f.requestsSeen())
	}
}

func TestRejectsADotAsABinHash(t *testing.T) {
	f := newFake(t, "test-key")
	writeWorkDirFile(t, "index.html", "<h1>x</h1>")

	for _, bad := range []string{".", "..", "./.."} {
		stdout, _, err := runClient(t, nil, "upload", "--bin", bad, "index.html")
		if err == nil {
			t.Errorf("run with --bin %q succeeded, want a refusal", bad)
			continue
		}
		if stdout != "" {
			t.Errorf("stdout for --bin %q = %q, want nothing", bad, stdout)
		}
	}
	if f.requestsSeen() != 0 {
		t.Errorf("requests = %d, want none: a dot hash never reaches the server", f.requestsSeen())
	}
}

func TestConfigFileWhoseBinNoLongerExistsReports404(t *testing.T) {
	f := newFake(t, "test-key")
	writeWorkDirFile(t, "index.html", "<h1>x</h1>")
	writeWorkDirFile(t, configFileName, "sandbin_url: "+os.Getenv("SANDBIN_URL")+"\nbin: ffffffff\nprotected: false\n")

	stdout, stderr, err := runClient(t, nil, "upload", "index.html")
	if err == nil {
		t.Fatalf("run against a vanished bin succeeded, want a 404")
	}
	if !strings.Contains(stderr, "404") || !strings.Contains(stderr, "unknown bin") {
		t.Errorf("stderr = %q, want 404 and the server's message", stderr)
	}
	// The config file is honoured rather than quietly replaced by a new bin.
	if f.binCount() != 0 {
		t.Errorf("bins = %d, want no bin created behind the user's back", f.binCount())
	}
	if stdout != "" {
		t.Errorf("stdout = %q, want nothing", stdout)
	}
}

func TestRejectsACreateBinBodyThatIsNotABinPath(t *testing.T) {
	f := newFake(t, "test-key")
	f.setCreateBody("4f8a2b1c") // the slashes are missing, so this is not a bin path
	writeWorkDirFile(t, "index.html", "<h1>x</h1>")

	stdout, stderr, err := runClient(t, nil, "upload", "index.html")
	if err == nil {
		t.Fatalf("run accepted a create-bin body that is not a bin path, want an error")
	}
	if !strings.Contains(stderr, "4f8a2b1c") {
		t.Errorf("stderr = %q, want it to quote the body it refused", stderr)
	}
	if f.putsSeen() != 0 {
		t.Errorf("PUTs = %d, want none after refusing the body", f.putsSeen())
	}
	if _, err := os.Stat(configFileName); !os.IsNotExist(err) {
		t.Errorf("%s exists after the refusal, want no config file", configFileName)
	}
	if stdout != "" {
		t.Errorf("stdout = %q, want nothing", stdout)
	}
}

func TestUnreadableConfigFileIsAnErrorNamingIt(t *testing.T) {
	f := newFake(t, "test-key")
	writeWorkDirFile(t, "index.html", "<h1>x</h1>")
	// A present file the client cannot read at all.
	if err := os.Mkdir(configFileName, 0755); err != nil {
		t.Fatalf("mkdir %s: %v", configFileName, err)
	}

	stdout, stderr, err := runClient(t, nil, "upload", "index.html")
	if err == nil {
		t.Fatalf("run against an unreadable config file succeeded, want an error")
	}
	if !strings.Contains(stderr, configFileName) {
		t.Errorf("stderr = %q, want it to name %s", stderr, configFileName)
	}
	if stdout != "" || f.requestsSeen() != 0 {
		t.Errorf("stdout = %q, requests = %d; want neither", stdout, f.requestsSeen())
	}
}

func TestConfigWriteFailureNamesTheFile(t *testing.T) {
	// The run reports a config write failure instead of pretending the bin was
	// saved. A missing directory is the failure a root-run test can force.
	newFake(t, "test-key")
	dir := filepath.Join(t.TempDir(), "gone")
	err := writeConfig(dir, clientConfig{URL: "http://127.0.0.1:1", Bin: "abc1234"})
	if err == nil {
		t.Fatalf("writeConfig into %s succeeded, want an error", dir)
	}
	if !strings.Contains(err.Error(), configFileName) {
		t.Errorf("writeConfig error = %q, want it to name %s", err, configFileName)
	}
}

func TestConfigWriteFailureNamesTheCreatedBin(t *testing.T) {
	// The bin exists on the server the moment createBin succeeds, so losing the
	// config file must still tell the agent which bin was created.
	f := newFake(t, "test-key")
	c, err := newClient(os.Getenv("SANDBIN_URL"), "test-key", "")
	if err != nil {
		t.Fatalf("newClient: %v", err)
	}
	_, _, _, err = resolveBin(c, filepath.Join(t.TempDir(), "gone"), clientConfig{}, false, "", false, "", "")
	if err == nil {
		t.Fatalf("resolveBin into a missing directory succeeded, want an error")
	}
	if !strings.Contains(err.Error(), "bin bin0001") {
		t.Errorf("error = %q, want it to name the created bin", err)
	}
	if !strings.Contains(err.Error(), configFileName) {
		t.Errorf("error = %q, want it to name %s", err, configFileName)
	}
	if f.binCount() != 1 {
		t.Errorf("bins = %d, want the one bin resolveBin created", f.binCount())
	}
}

// TestMetadataOnlyRunUpdatesAnExistingBin is a run that uploads nothing and says what the
// bin holds: one PATCH, one line on stdout, and describe reads it back.
func TestMetadataOnlyRunUpdatesAnExistingBin(t *testing.T) {
	f := newFake(t, "test-key")
	hash := f.addBin("")

	stdout, stderr, err := runClient(t, nil, "upload", "--bin", hash, "--title", "Audit notes", "--description", "findings of the audit")
	if err != nil {
		t.Fatalf("metadata-only run: %v; stderr %s", err, stderr)
	}
	if stderr != "" {
		t.Errorf("stderr = %q, want nothing on a successful run", stderr)
	}
	base := os.Getenv("SANDBIN_URL")
	want := "updated /" + hash + "/\n" + base + "/" + hash + "/\n"
	if stdout != want {
		t.Errorf("stdout =\n%s\nwant\n%s", stdout, want)
	}
	if title, description := f.binMeta(hash); title != "Audit notes" || description != "findings of the audit" {
		t.Errorf("stored metadata = %q / %q, want the flags' values", title, description)
	}

	// The wire is the JSON PATCH: PATCH /api/bins/{hash} with a body carrying the
	// two fields, and none of the retired X-Bin-* headers.
	records := f.patchRecords()
	if len(records) != 1 {
		t.Fatalf("PATCH records = %d, want exactly one", len(records))
	}
	rec := records[0]
	if rec.method != http.MethodPatch || rec.path != "/api/bins/"+hash {
		t.Errorf("PATCH = %s %s, want PATCH /api/bins/%s", rec.method, rec.path, hash)
	}
	var fields map[string]string
	if err := json.Unmarshal([]byte(rec.body), &fields); err != nil {
		t.Fatalf("PATCH body %q is not JSON: %v", rec.body, err)
	}
	if wantFields := map[string]string{"title": "Audit notes", "description": "findings of the audit"}; !reflect.DeepEqual(fields, wantFields) {
		t.Errorf("PATCH body fields = %v, want exactly %v", fields, wantFields)
	}
	for _, retired := range []string{"X-Bin-Title", "X-Bin-Description"} {
		if rec.header.Get(retired) != "" {
			t.Errorf("%s = %q, want the retired header gone from the wire", retired, rec.header.Get(retired))
		}
	}

	if f.requestsSeen() != 1 || f.patchesSeen() != 1 {
		t.Errorf("requests = %d (PATCHes %d), want exactly one PATCH", f.requestsSeen(), f.patchesSeen())
	}
	if f.binCount() != 1 {
		t.Errorf("bins = %d, want only the named bin", f.binCount())
	}
	if _, err := os.Stat(configFileName); !os.IsNotExist(err) {
		t.Errorf("%s exists after a --bin run, want no config file", configFileName)
	}

	// The same run twice is the same PATCH: a metadata flag is not an upload.
	if _, _, err := runClient(t, nil, "upload", "--bin", hash, "--description", "findings of the audit, again"); err != nil {
		t.Fatalf("second metadata-only run: %v", err)
	}
	if title, description := f.binMeta(hash); title != "Audit notes" || description != "findings of the audit, again" {
		t.Errorf("stored metadata = %q / %q, want the title kept and the description replaced", title, description)
	}

	// Reading it back is describe's job, and describe prints the full inspection.
	stdout, stderr, err = runClient(t, nil, "describe", "--bin", hash)
	if err != nil {
		t.Fatalf("describe: %v; stderr %s", err, stderr)
	}
	want = "bin: " + hash + "\ntitle: Audit notes\ndescription: findings of the audit, again\npassword: no\ncreated: " + fakeCreatedAt(1) + "\nfiles: none\n"
	if stdout != want {
		t.Errorf("describe stdout =\n%s\nwant\n%s", stdout, want)
	}
	if stderr != "" {
		t.Errorf("describe stderr = %q, want nothing", stderr)
	}
	if f.requestsSeen() != 3 || f.patchesSeen() != 2 {
		t.Errorf("requests = %d (PATCHes %d), want two PATCHes and the one GET", f.requestsSeen(), f.patchesSeen())
	}
}

// TestClientCreateJSON is the creation call itself: POST /api/bins with a JSON body
// carrying only the fields worth sending, and none of the retired X-Bin-* headers.
func TestClientCreateJSON(t *testing.T) {
	f := newFake(t, "test-key")
	cl, err := newClient(os.Getenv("SANDBIN_URL"), "test-key", "sesame")
	if err != nil {
		t.Fatalf("newClient: %v", err)
	}
	hash, err := cl.createBin("Prototype", "the JS prototype")
	if err != nil {
		t.Fatalf("createBin: %v", err)
	}
	if hash != "bin0001" {
		t.Errorf("hash = %q, want the fake's bin0001", hash)
	}

	records := f.createRecords()
	if len(records) != 1 {
		t.Fatalf("create records = %d, want exactly one", len(records))
	}
	rec := records[0]
	if rec.method != http.MethodPost || rec.path != "/api/bins" {
		t.Errorf("create = %s %s, want POST /api/bins", rec.method, rec.path)
	}
	var fields map[string]string
	if err := json.Unmarshal([]byte(rec.body), &fields); err != nil {
		t.Fatalf("create body %q is not JSON: %v", rec.body, err)
	}
	wantFields := map[string]string{"title": "Prototype", "description": "the JS prototype", "password": "sesame"}
	if !reflect.DeepEqual(fields, wantFields) {
		t.Errorf("create body fields = %v, want exactly %v", fields, wantFields)
	}
	for _, retired := range []string{"X-Bin-Title", "X-Bin-Description", "X-Bin-Password"} {
		if rec.header.Get(retired) != "" {
			t.Errorf("%s = %q, want the retired header gone from the wire", retired, rec.header.Get(retired))
		}
	}
	if rec.header.Get(apiKeyHeader) != "test-key" {
		t.Errorf("%s = %q, want the client's key on the create", apiKeyHeader, rec.header.Get(apiKeyHeader))
	}

	// A client with nothing to say sends an empty object, not three empty fields.
	plain, err := newClient(os.Getenv("SANDBIN_URL"), "test-key", "")
	if err != nil {
		t.Fatalf("newClient: %v", err)
	}
	hash, err = plain.createBin("", "")
	if err != nil {
		t.Fatalf("createBin with nothing to say: %v", err)
	}
	if hash != "bin0002" {
		t.Errorf("hash = %q, want bin0002", hash)
	}
	rec = f.createRecords()[1]
	fields = map[string]string{}
	if err := json.Unmarshal([]byte(rec.body), &fields); err != nil {
		t.Fatalf("create body %q is not JSON: %v", rec.body, err)
	}
	if len(fields) != 0 {
		t.Errorf("create body fields = %v, want no field at all for a bin with nothing to say", fields)
	}
}

// TestClientDescribeFull pins the describe lines byte for byte against a titled,
// password-less bin holding two files.
func TestClientDescribeFull(t *testing.T) {
	f := newFake(t, "test-key")
	hash := f.addBinMeta("", "Release notes", "notes for the release")
	notesBody, todoBody := "# Notes\n", "body"
	f.seedFileAt(hash+"/notes.md", notesBody, "2026-01-02T09:00:00Z")
	f.seedFileAt(hash+"/sub/todo.md", todoBody, "2026-01-03T10:30:00Z")

	stdout, stderr, err := runClient(t, nil, "describe", "--bin", hash)
	if err != nil {
		t.Fatalf("describe: %v; stderr %s", err, stderr)
	}
	if stderr != "" {
		t.Errorf("stderr = %q, want nothing", stderr)
	}
	want := "bin: " + hash + "\n" +
		"title: Release notes\n" +
		"description: notes for the release\n" +
		"password: no\n" +
		"created: " + fakeCreatedAt(1) + "\n" +
		"files:\n" +
		"  notes.md  " + fmt.Sprint(len(notesBody)) + " bytes  2026-01-02T09:00:00Z\n" +
		"  sub/todo.md  " + fmt.Sprint(len(todoBody)) + " bytes  2026-01-03T10:30:00Z\n"
	if stdout != want {
		t.Errorf("describe stdout =\n%s\nwant\n%s", stdout, want)
	}
	if paths := f.inspectPathsSeen(); len(paths) != 1 || paths[0] != "/api/bins/"+hash {
		t.Errorf("inspect paths = %v, want the one GET /api/bins/%s", paths, hash)
	}
	if n := f.requestsSeen(); n != 1 {
		t.Errorf("requests = %d, want exactly one", n)
	}
}

// TestClientList is the list verb: an empty instance says no bins, three bins print
// newest-first, and the cursor walk is transparent across two pages.
func TestClientList(t *testing.T) {
	f := newFake(t, "test-key")

	stdout, stderr, err := runClient(t, nil, "list")
	if err != nil {
		t.Fatalf("list on an empty instance: %v; stderr %s", err, stderr)
	}
	if stdout != "no bins\n" {
		t.Errorf("list stdout = %q, want the one line no bins", stdout)
	}
	if stderr != "" {
		t.Errorf("stderr = %q, want nothing", stderr)
	}

	f.addBinMeta("", "alpha bin", "the oldest")
	f.addBinMeta("", "", "the middle one holds no title")
	f.addBinMeta("", "gamma bin", "the newest")
	f.setPageSize(2) // force a two-page walk

	stdout, stderr, err = runClient(t, nil, "list")
	if err != nil {
		t.Fatalf("list with three bins: %v; stderr %s", err, stderr)
	}
	want := "  bin0003  " + fakeCreatedAt(3) + "  gamma bin\n" +
		"  bin0002  " + fakeCreatedAt(2) + "\n" + // no title, no title column
		"  bin0001  " + fakeCreatedAt(1) + "  alpha bin\n"
	if stdout != want {
		t.Errorf("list stdout =\n%s\nwant\n%s", stdout, want)
	}
	if stderr != "" {
		t.Errorf("stderr = %q, want nothing", stderr)
	}
	// Two pages of two and one: exactly two GETs for this walk, on top of the
	// empty instance's one, and nothing else.
	if n := f.listRequests() - 1; n != 2 {
		t.Errorf("GET /api/bins for the three-bin walk = %d, want the walk of two pages", n)
	}
	if n := f.requestsSeen(); n != 3 {
		t.Errorf("requests = %d, want the empty list plus the two pages", n)
	}
}

// TestVerifyKeyAcceptsOKBody re-points the key check: POST /api/key answers a good key with
// 200 and {"status":"ok"}, and a wrong key is the same refusal it always was.
func TestVerifyKeyAcceptsOKBody(t *testing.T) {
	f := newFake(t, "test-key")
	cl, err := newClient(os.Getenv("SANDBIN_URL"), "test-key", "")
	if err != nil {
		t.Fatalf("newClient: %v", err)
	}
	if err := cl.verifyKey(); err != nil {
		t.Fatalf("verifyKey with the good key: %v", err)
	}
	if paths := f.keyRequestPaths(); len(paths) != 1 || paths[0] != "/api/key" {
		t.Errorf("key check paths = %v, want the one request at /api/key", paths)
	}
	if n := f.requestsSeen(); n != 1 {
		t.Errorf("requests = %d, want exactly one", n)
	}
	if n := f.binCount(); n != 0 {
		t.Errorf("bins = %d, want the key check to create nothing", n)
	}

	wrong, err := newClient(os.Getenv("SANDBIN_URL"), "wrong-key", "")
	if err != nil {
		t.Fatalf("newClient: %v", err)
	}
	if err := wrong.verifyKey(); err == nil || !strings.Contains(err.Error(), "server rejected this API key") {
		t.Errorf("verifyKey with the wrong key = %v, want the refusal the old route gave", err)
	}
}

// TestMetadataFlagClearsAField is the empty value: --description "" clears that field and
// says nothing about the other one.
func TestMetadataFlagClearsAField(t *testing.T) {
	f := newFake(t, "test-key")
	hash := f.addBin("")

	if _, _, err := runClient(t, nil, "upload", "--bin", hash, "--title", "kept title", "--description", "cleared description"); err != nil {
		t.Fatalf("run setting both fields: %v", err)
	}
	if _, stderr, err := runClient(t, nil, "upload", "--bin", hash, "--description", ""); err != nil {
		t.Fatalf("run clearing the description: %v; stderr %s", err, stderr)
	}
	if title, description := f.binMeta(hash); title != "kept title" || description != "" {
		t.Errorf("stored metadata = %q / %q, want the title kept and the description cleared", title, description)
	}
	if f.patchesSeen() != 2 {
		t.Errorf("PATCHes = %d, want one per metadata run", f.patchesSeen())
	}

	stdout, _, err := runClient(t, nil, "describe", "--bin", hash)
	if err != nil {
		t.Fatalf("describe after the clear: %v", err)
	}
	want := "bin: " + hash + "\ntitle: kept title\ndescription: \npassword: no\ncreated: " + fakeCreatedAt(1) + "\nfiles: none\n"
	if stdout != want {
		t.Errorf("describe stdout =\n%s\nwant the cleared field printed as empty\n%s", stdout, want)
	}
}

// TestCreatingABinCarriesMetadataInItsPOST is the no-second-request rule: a bin made here
// takes its metadata in the creation POST and never sees a PATCH.
func TestCreatingABinCarriesMetadataInItsPOST(t *testing.T) {
	f := newFake(t, "test-key")
	writeWorkDirFile(t, "index.html", "<h1>x</h1>")

	stdout, stderr, err := runClient(t, nil, "upload", "--title", "Prototype", "--description", "the JS prototype", "index.html")
	if err != nil {
		t.Fatalf("run: %v; stderr %s", err, stderr)
	}
	hash := binHashOf(t, stdout)
	if title, description := f.binMeta(hash); title != "Prototype" || description != "the JS prototype" {
		t.Errorf("stored metadata = %q / %q, want the creation headers", title, description)
	}
	if f.requestsSeen() != 2 || f.putsSeen() != 1 || f.patchesSeen() != 0 {
		t.Errorf("requests = %d (PUTs %d, PATCHes %d), want one POST and one PUT and no PATCH",
			f.requestsSeen(), f.putsSeen(), f.patchesSeen())
	}
	base := os.Getenv("SANDBIN_URL")
	want := "created " + base + "/" + hash + "/index.html\n" + base + "/" + hash + "/\n"
	if stdout != want {
		t.Errorf("stdout =\n%s\nwant\n%s", stdout, want)
	}
}

// TestMetadataOnlyRunOnAFreshDirectoryCreatesOneBin is the metadata-only run with no bin to
// reuse: the created bin already carries the metadata, so the run makes one request.
func TestMetadataOnlyRunOnAFreshDirectoryCreatesOneBin(t *testing.T) {
	f := newFake(t, "test-key")

	stdout, stderr, err := runClient(t, nil, "upload", "--title", "Notes only", "--description", "no files yet")
	if err != nil {
		t.Fatalf("metadata-only run: %v; stderr %s", err, stderr)
	}
	if f.requestsSeen() != 1 || f.patchesSeen() != 0 {
		t.Errorf("requests = %d (PATCHes %d), want the creation POST alone", f.requestsSeen(), f.patchesSeen())
	}
	if title, description := f.binMeta("bin0001"); title != "Notes only" || description != "no files yet" {
		t.Errorf("stored metadata = %q / %q, want the creation headers", title, description)
	}
	if strings.Contains(stdout, "updated /") {
		t.Errorf("stdout =\n%s\nwant no updated line for a bin this run made", stdout)
	}
	if !strings.HasSuffix(stdout, os.Getenv("SANDBIN_URL")+"/bin0001/\n") {
		t.Errorf("stdout =\n%s\nwant the bin URL last", stdout)
	}

	cfgRaw, _ := readConfigFile(t)
	if !strings.Contains(string(cfgRaw), "bin0001") {
		t.Errorf("config file =\n%s\nwant it to remember the new bin", cfgRaw)
	}
}

// TestMetadataPATCHComesBeforeTheUploads is the ordering the decisions settle on: a reused
// bin is described first, so the line order says so too.
func TestMetadataPATCHComesBeforeTheUploads(t *testing.T) {
	f := newFake(t, "test-key")
	writeWorkDirFile(t, "index.html", "<h1>one</h1>")

	first, _, err := runClient(t, nil, "upload", "index.html")
	if err != nil {
		t.Fatalf("first run: %v", err)
	}
	hash := binHashOf(t, first)

	log := &orderLog{}
	f.setLog(log)
	stdout, stderr, err := runClient(t, nil, "upload", "--title", "Audit notes", "index.html")
	if err != nil {
		t.Fatalf("run with metadata: %v; stderr %s", err, stderr)
	}
	base := os.Getenv("SANDBIN_URL")
	want := "updated /" + hash + "/\n" +
		"updated " + base + "/" + hash + "/index.html\n" +
		base + "/" + hash + "/\n"
	if stdout != want {
		t.Errorf("stdout =\n%s\nwant\n%s", stdout, want)
	}

	lines := log.snapshot()
	if len(lines) != 2 {
		t.Fatalf("server log = %q, want one PATCH and one PUT", lines)
	}
	if !strings.Contains(lines[0], "PATCH") || !strings.Contains(lines[1], "PUT") {
		t.Errorf("server log = %q, want the PATCH before the PUT", lines)
	}
	if f.patchesSeen() != 1 {
		t.Errorf("PATCHes = %d, want exactly one", f.patchesSeen())
	}
}

// TestFailedUploadStillLeavesTheBinDescribed is why the PATCH comes first: the run failed
// and printed nothing, but the bin says what it was meant to hold.
func TestFailedUploadStillLeavesTheBinDescribed(t *testing.T) {
	f := newFake(t, "test-key")
	writeWorkDirFile(t, "index.html", "<h1>one</h1>")

	first, _, err := runClient(t, nil, "upload", "index.html")
	if err != nil {
		t.Fatalf("first run: %v", err)
	}
	hash := binHashOf(t, first)

	f.setBodyLimit(8)
	writeWorkDirFile(t, "index.html", strings.Repeat("x", 20))
	stdout, _, err := runClient(t, nil, "upload", "--description", "what this bin was for", "index.html")
	if err == nil {
		t.Fatalf("run against an oversized body succeeded, want a 413")
	}
	if stdout != "" {
		t.Errorf("stdout = %q, want nothing when the run failed", stdout)
	}
	if _, description := f.binMeta(hash); description != "what this bin was for" {
		t.Errorf("stored description = %q, want the PATCH that ran before the failed upload", description)
	}
	if f.patchesSeen() != 1 {
		t.Errorf("PATCHes = %d, want exactly one", f.patchesSeen())
	}
}

// TestRefusesBadMetadataLocallyWithNoRequest mirrors the server's caps client-side, with the
// server's own wording, so a bad flag costs nothing.
func TestRefusesBadMetadataLocallyWithNoRequest(t *testing.T) {
	f := newFake(t, "test-key")
	hash := f.addBin("")
	writeWorkDirFile(t, "index.html", "<h1>x</h1>")

	for _, bad := range []struct {
		flag, value, want string
	}{
		{"--title", strings.Repeat("t", maxTitleBytes+1), "title over 200 bytes"},
		// 101 two-byte characters are 202 bytes: the cap counts bytes, not characters.
		{"--title", strings.Repeat("é", maxTitleBytes/2+1), "title over 200 bytes"},
		{"--description", strings.Repeat("d", maxDescriptionBytes+1), "description over 2000 bytes"},
		{"--title", "a\nb", "title may not contain control characters"},
		{"--title", "a\tb", "title may not contain control characters"},
		{"--description", "a\x7fb", "description may not contain control characters"},
	} {
		stdout, stderr, err := runClient(t, nil, "upload", bad.flag, bad.value, "--bin", hash, "index.html")
		if err == nil {
			t.Errorf("run with %s %q succeeded, want a local refusal", bad.flag, bad.value)
			continue
		}
		if !strings.Contains(stderr, bad.want) {
			t.Errorf("stderr for %s %q = %q, want %q", bad.flag, bad.value, stderr, bad.want)
		}
		if stdout != "" {
			t.Errorf("stdout for %s %q = %q, want nothing", bad.flag, bad.value, stdout)
		}
	}
	if f.requestsSeen() != 0 {
		t.Errorf("requests = %d, want none: a bad metadata flag is refused locally", f.requestsSeen())
	}

	// Exactly at the cap is accepted, by the same measure.
	if _, stderr, err := runClient(t, nil, "upload", "--bin", hash,
		"--title", strings.Repeat("t", maxTitleBytes), "--description", strings.Repeat("d", maxDescriptionBytes)); err != nil {
		t.Fatalf("run at the caps: %v; stderr %s", err, stderr)
	}
	if title, description := f.binMeta(hash); len(title) != maxTitleBytes || len(description) != maxDescriptionBytes {
		t.Errorf("stored metadata = %d / %d bytes, want both at the cap", len(title), len(description))
	}
}

// TestDescribeNeedsNoAPIKey is the read-only rule: a run that writes nothing needs no key,
// reads the bin this directory's config file names, and makes exactly one request.
func TestDescribeNeedsNoAPIKey(t *testing.T) {
	f := newFake(t, "test-key")
	writeWorkDirFile(t, "index.html", "<h1>x</h1>")

	stdout, _, err := runClient(t, nil, "upload", "--title", "Audit notes", "--description", "findings of the audit", "index.html")
	if err != nil {
		t.Fatalf("run with metadata: %v", err)
	}
	hash := binHashOf(t, stdout)
	requestsBefore := f.requestsSeen()

	t.Setenv("SANDBIN_API_KEY", "")
	stdout, stderr, err := runClient(t, nil, "describe")
	if err != nil {
		t.Fatalf("describe without an API key: %v; stderr %s", err, stderr)
	}
	// The full inspection: the bin's own lines plus the uploaded file.
	want := "bin: " + hash + "\ntitle: Audit notes\ndescription: findings of the audit\npassword: no\ncreated: " + fakeCreatedAt(1) +
		"\nfiles:\n  index.html  " + fmt.Sprint(len("<h1>x</h1>")) + " bytes  " + fakeFileUpdatedAt + "\n"
	if stdout != want {
		t.Errorf("stdout =\n%s\nwant\n%s", stdout, want)
	}
	if stderr != "" {
		t.Errorf("stderr = %q, want nothing", stderr)
	}
	if f.requestsSeen() != requestsBefore+1 {
		t.Errorf("requests = %d, want the one GET this run made", f.requestsSeen())
	}

	// --bin reaches the same bin with no key and no config file either.
	if _, err := os.Stat(configFileName); err != nil {
		t.Fatalf("stat %s: %v", configFileName, err)
	}
	stdout, _, err = runClient(t, nil, "describe", "--bin", "/"+hash+"/")
	if err != nil {
		t.Fatalf("describe --bin: %v", err)
	}
	if stdout != want {
		t.Errorf("describe --bin stdout =\n%s\nwant\n%s", stdout, want)
	}
}

// TestDescribeHasNoBinToRead is the config file that does not match the url in use: a
// read-only run makes no bin behind the user's back.
func TestDescribeHasNoBinToRead(t *testing.T) {
	f := newFake(t, "test-key")
	writeWorkDirFile(t, configFileName, "sandbin_url: http://other.invalid\nbin: ffffffff\nprotected: false\n")

	stdout, stderr, err := runClient(t, nil, "describe")
	if err == nil {
		t.Fatalf("describe against a non-matching config file succeeded, want an error")
	}
	if !strings.Contains(stderr, "describe has no bin for this directory") {
		t.Errorf("stderr = %q, want it to name describe and where a bin could come from", stderr)
	}
	if stdout != "" || f.requestsSeen() != 0 || f.binCount() != 0 {
		t.Errorf("stdout = %q, requests = %d, bins = %d; want none of them", stdout, f.requestsSeen(), f.binCount())
	}
}

// TestDescribeProtectedBinHonoursBinPassword keeps the bin password rule for the read-only
// run: without it the warning and the 401, with it the two lines.
func TestDescribeProtectedBinHonoursBinPassword(t *testing.T) {
	f := newFake(t, "test-key")
	hash := f.addBin("sesame")
	t.Setenv("SANDBIN_BIN_PASSWORD", "sesame")

	if _, stderr, err := runClient(t, nil, "upload", "--bin", hash, "--title", "Secret notes"); err != nil {
		t.Fatalf("run setting the title: %v; stderr %s", err, stderr)
	}

	t.Setenv("SANDBIN_BIN_PASSWORD", "")
	stdout, stderr, err := runClient(t, nil, "describe", "--bin", hash)
	if err == nil {
		t.Fatalf("describe on a protected bin without the password succeeded, want a 401")
	}
	if stdout != "" {
		t.Errorf("stdout = %q, want nothing", stdout)
	}
	if !strings.Contains(stderr, "401") || !strings.Contains(stderr, "bin password required") {
		t.Errorf("stderr = %q, want 401 and the server's message", stderr)
	}
	if !strings.Contains(stderr, "SANDBIN_BIN_PASSWORD") {
		t.Errorf("stderr = %q, want the hint naming SANDBIN_BIN_PASSWORD", stderr)
	}

	t.Setenv("SANDBIN_BIN_PASSWORD", "sesame")
	stdout, stderr, err = runClient(t, nil, "describe", "--bin", hash)
	if err != nil {
		t.Fatalf("describe with the bin password: %v; stderr %s", err, stderr)
	}
	want := "bin: " + hash + "\ntitle: Secret notes\ndescription: \npassword: yes\ncreated: " + fakeCreatedAt(1) + "\nfiles: none\n"
	if stdout != want {
		t.Errorf("describe stdout =\n%s\nwant the full inspection of the protected bin\n%s", stdout, want)
	}
}

// TestDescribeRefusedWithWriteFlags keeps describe to one job: it reads a bin, so the
// flags that make or write one have no place next to it. Those flags are not even
// defined on describe, so joining one is a usage refusal; a stray file argument is
// describe's own refusal.
func TestDescribeRefusedWithWriteFlags(t *testing.T) {
	f := newFake(t, "test-key")
	writeWorkDirFile(t, "index.html", "<h1>x</h1>")

	cases := []struct {
		what string
		args []string
		want string
	}{
		{"--new", []string{"describe", "--new"}, "flag provided but not defined: -new"},
		{"a file argument", []string{"describe", "index.html"}, "describe takes no arguments"},
		{"--name", []string{"describe", "--name", "x.txt"}, "flag provided but not defined: -name"},
		{"--title", []string{"describe", "--title", "t"}, "flag provided but not defined: -title"},
		{"--description", []string{"describe", "--description", "d"}, "flag provided but not defined: -description"},
		{"a file argument after --bin", []string{"describe", "--bin", "bin0001", "index.html"}, "describe takes no arguments"},
	}
	for _, tc := range cases {
		stdout, stderr, err := runClient(t, nil, tc.args...)
		if err == nil {
			t.Errorf("%s: run %v succeeded, want a refusal", tc.what, tc.args)
			continue
		}
		if !strings.Contains(stderr, tc.want) {
			t.Errorf("%s: stderr = %q, want it to carry %q", tc.what, stderr, tc.want)
		}
		if stdout != "" {
			t.Errorf("%s: stdout = %q, want nothing", tc.what, stdout)
		}
	}
	if f.requestsSeen() != 0 {
		t.Errorf("requests = %d, want none", f.requestsSeen())
	}
}

// TestRunWithNoTargetAndNoMetadataFlagIsStillRefused keeps the old refusal: metadata flags
// are what make a run with nothing to upload a run at all.
func TestRunWithNoTargetAndNoMetadataFlagIsStillRefused(t *testing.T) {
	f := newFake(t, "test-key")
	hash := f.addBin("")

	stdout, stderr, err := runClient(t, nil, "upload", "--bin", hash)
	if err == nil {
		t.Fatalf("run with no file, no stdin and no metadata flag succeeded, want an error")
	}
	if !strings.Contains(stderr, "--name") {
		t.Errorf("stderr = %q, want the message naming --name", stderr)
	}
	if stdout != "" || f.requestsSeen() != 0 {
		t.Errorf("stdout = %q, requests = %d; want neither", stdout, f.requestsSeen())
	}
}

// orderLog records every line written to it, by the client and by the fake server,
// so a test can say plainly whether a warning came before a request.
type orderLog struct {
	mu    sync.Mutex
	lines []string
}

func (l *orderLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lines = append(l.lines, string(p))
	return len(p), nil
}

func (l *orderLog) snapshot() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]string(nil), l.lines...)
}

// seedFile puts a file in the fake's store without an upload, for the tests that name a
// bin with --bin instead of creating one.
func (f *fakeServer) seedFile(key, body string) {
	f.seedFileAt(key, body, fakeFileUpdatedAt)
}

// seedFileAt seeds a file with its own updated_at, which is how the describe tests
// pin an inspect answer line by line.
func (f *fakeServer) seedFileAt(key, body, updatedAt string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.files[key] = fakeFile{body: body, updatedAt: updatedAt}
}

// TestDeleteFilePrintsDeletedLineAndKeepsTheBin is the single-file case: one DELETE, one
// line naming the file, the bin URL last, and the bin's other files untouched.
func TestDeleteFilePrintsDeletedLineAndKeepsTheBin(t *testing.T) {
	f := newFake(t, "test-key")
	writeWorkDirFile(t, "notes.md", "# Notes")
	writeWorkDirFile(t, "other.md", "# Other")

	stdout, stderr, err := runClient(t, nil, "upload", "notes.md", "other.md")
	if err != nil {
		t.Fatalf("upload run: %v; stderr %s", err, stderr)
	}
	hash := binHashOf(t, stdout)
	base := os.Getenv("SANDBIN_URL")

	stdout, stderr, err = runClient(t, nil, "delete", "notes.md")
	if err != nil {
		t.Fatalf("delete run: %v; stderr %s", err, stderr)
	}
	if stderr != "" {
		t.Errorf("stderr = %q, want nothing on a successful delete run", stderr)
	}
	want := "deleted " + base + "/" + hash + "/notes.md\n" + base + "/" + hash + "/\n"
	if stdout != want {
		t.Errorf("delete stdout =\n%s\nwant\n%s", stdout, want)
	}
	if got := f.stored(hash + "/notes.md"); got != "" {
		t.Errorf("the server still holds notes.md = %q, want it gone", got)
	}
	if got := f.stored(hash + "/other.md"); got != "# Other" {
		t.Errorf("other.md = %q, want it untouched", got)
	}
	if f.deletesSeen() != 1 {
		t.Errorf("DELETEs = %d, want exactly one", f.deletesSeen())
	}
	if order := f.deleteOrder(); len(order) != 1 || order[0] != "/"+hash+"/notes.md" {
		t.Errorf("DELETE paths = %v, want one /%s/notes.md", order, hash)
	}
	if f.binCount() != 1 {
		t.Errorf("bins = %d, want the delete to leave the one bin", f.binCount())
	}
	if raw, _ := readConfigFile(t); !bytes.Contains(raw, []byte(hash)) {
		t.Errorf("the config file no longer names bin %s:\n%s", hash, raw)
	}
}

// TestDeleteKeepsTheOrderGiven is why delete takes its paths as positional arguments:
// they keep the order the run was written in.
func TestDeleteKeepsTheOrderGiven(t *testing.T) {
	f := newFake(t, "test-key")
	for _, name := range []string{"a.md", "b.md", "c.md"} {
		writeWorkDirFile(t, name, "body of "+name)
	}
	stdout, stderr, err := runClient(t, nil, "upload", "a.md", "b.md", "c.md")
	if err != nil {
		t.Fatalf("upload run: %v; stderr %s", err, stderr)
	}
	hash := binHashOf(t, stdout)
	base := os.Getenv("SANDBIN_URL")

	stdout, stderr, err = runClient(t, nil, "delete", "c.md", "a.md")
	if err != nil {
		t.Fatalf("delete run: %v; stderr %s", err, stderr)
	}
	want := "deleted " + base + "/" + hash + "/c.md\n" +
		"deleted " + base + "/" + hash + "/a.md\n" +
		base + "/" + hash + "/\n"
	if stdout != want {
		t.Errorf("delete stdout =\n%s\nwant\n%s", stdout, want)
	}
	order := f.deleteOrder()
	if len(order) != 2 || order[0] != "/"+hash+"/c.md" || order[1] != "/"+hash+"/a.md" {
		t.Errorf("DELETE paths = %v, want c.md then a.md in the order the arguments were given", order)
	}
	if got := f.stored(hash + "/b.md"); got != "body of b.md" {
		t.Errorf("b.md = %q, want it untouched", got)
	}
}

// TestDeleteFlagsMayFollowTheFileArguments pins the spelling a user reaches for first:
// `delete <path> --folder <folder>`. urfave stops flag parsing at the first file argument,
// so the run reorders the flags ahead of them and the deletions come out exactly like the
// flags-first spelling: files first, then the folder, with --folder=value accepted too.
func TestDeleteFlagsMayFollowTheFileArguments(t *testing.T) {
	f := newFake(t, "test-key")
	seed := []string{"build.ansi", "a.md", "drafts/one.md", "drafts/two.md", "draftsX/keep.md"}
	for _, name := range seed {
		writeWorkDirFile(t, name, "body of "+name)
	}
	stdout, stderr, err := runClient(t, nil, append([]string{"upload"}, seed...)...)
	if err != nil {
		t.Fatalf("upload run: %v; stderr %s", err, stderr)
	}
	hash := binHashOf(t, stdout)
	base := os.Getenv("SANDBIN_URL")

	stdout, stderr, err = runClient(t, nil, "delete", "build.ansi", "--folder", "drafts")
	if err != nil {
		t.Fatalf("delete run: %v; stderr %s", err, stderr)
	}
	if stderr != "" {
		t.Errorf("stderr = %q, want nothing on a successful delete run", stderr)
	}
	want := "deleted " + base + "/" + hash + "/build.ansi\n" +
		"deleted " + base + "/" + hash + "/drafts/one.md\n" +
		"deleted " + base + "/" + hash + "/drafts/two.md\n" +
		base + "/" + hash + "/\n"
	if stdout != want {
		t.Errorf("delete stdout =\n%s\nwant\n%s", stdout, want)
	}
	order := f.deleteOrder()
	if len(order) != 2 || order[0] != "/"+hash+"/build.ansi" || order[1] != "/"+hash+"/drafts/" {
		t.Errorf("DELETE paths = %v, want build.ansi then the drafts/ folder", order)
	}

	// --folder=value behind a file argument is the same run in one token.
	stdout, stderr, err = runClient(t, nil, "delete", "a.md", "--folder=draftsX")
	if err != nil {
		t.Fatalf("--folder=value delete run: %v; stderr %s", err, stderr)
	}
	if got := f.stored(hash + "/a.md"); got != "" {
		t.Errorf("a.md = %q, want it gone", got)
	}
	if got := f.stored(hash + "/draftsX/keep.md"); got != "" {
		t.Errorf("draftsX/keep.md = %q, want it gone with the folder", got)
	}
}

// TestDeleteFlagAfterAPathThatIsNotAFlagIsUsageError keeps a misused verb a usage error:
// a --token after the file arguments that delete does not define is reported as one before
// any request, never handed to the server as a path to delete.
func TestDeleteFlagAfterAPathThatIsNotAFlagIsUsageError(t *testing.T) {
	f := newFake(t, "test-key")
	seed := []string{"drafts/one.md", "notes.md"}
	for _, name := range seed {
		writeWorkDirFile(t, name, "body of "+name)
	}
	stdout, stderr, err := runClient(t, nil, append([]string{"upload"}, seed...)...)
	if err != nil {
		t.Fatalf("upload run: %v; stderr %s", err, stderr)
	}

	before := f.requestsSeen()
	stdout, stderr, err = runClient(t, nil, "delete", "notes.md", "--bogus", "x")
	if err == nil {
		t.Fatalf("delete with an undefined flag after the path returned no error; stdout %s", stdout)
	}
	if !strings.Contains(stderr, "flag provided but not defined: -bogus") {
		t.Errorf("stderr = %q, want the usage refusal naming --bogus", stderr)
	}
	if stdout != "" {
		t.Errorf("stdout = %q, want nothing from a refused run", stdout)
	}
	if got := f.requestsSeen() - before; got != 0 {
		t.Errorf("requests = %d, want a usage refusal to make none", got)
	}
	if f.deletesSeen() != 0 {
		t.Errorf("DELETEs = %d, want the refused run to delete nothing", f.deletesSeen())
	}
}

// TestDeleteFolderSendsTheSlashAndPrintsEveryPath is the folder form: one request naming
// the folder, one line per removed file, and a sibling whose name only looks alike left
// alone.
func TestDeleteFolderSendsTheSlashAndPrintsEveryPath(t *testing.T) {
	f := newFake(t, "test-key")
	seed := []string{"drafts/one.md", "drafts/deep/two.md", "draftsX/keep.md"}
	for _, name := range seed {
		writeWorkDirFile(t, name, "body of "+name)
	}
	stdout, stderr, err := runClient(t, nil, append([]string{"upload"}, seed...)...)
	if err != nil {
		t.Fatalf("upload run: %v; stderr %s", err, stderr)
	}
	hash := binHashOf(t, stdout)
	base := os.Getenv("SANDBIN_URL")

	stdout, stderr, err = runClient(t, nil, "delete", "--folder", "drafts")
	if err != nil {
		t.Fatalf("delete run: %v; stderr %s", err, stderr)
	}
	// The server answers the removed paths sorted, and the client echoes that order.
	want := "deleted " + base + "/" + hash + "/drafts/deep/two.md\n" +
		"deleted " + base + "/" + hash + "/drafts/one.md\n" +
		base + "/" + hash + "/\n"
	if stdout != want {
		t.Errorf("delete stdout =\n%s\nwant\n%s", stdout, want)
	}
	order := f.deleteOrder()
	if len(order) != 1 || order[0] != "/"+hash+"/drafts/" {
		t.Errorf("DELETE paths = %v, want the one folder request /%s/drafts/", order, hash)
	}
	for _, key := range []string{"drafts/one.md", "drafts/deep/two.md"} {
		if got := f.stored(hash + "/" + key); got != "" {
			t.Errorf("%s = %q, want it gone with the folder", key, got)
		}
	}
	if got := f.stored(hash + "/draftsX/keep.md"); got != "body of draftsX/keep.md" {
		t.Errorf("draftsX/keep.md = %q, want it untouched by the folder delete", got)
	}
}

// TestDeleteUnknownPathNamesThePathAndMakesOneRequest is the no-retry rule on a delete: a
// path the bin does not hold is one request, an error naming that path, and nothing on
// stdout.
func TestDeleteUnknownPathNamesThePathAndMakesOneRequest(t *testing.T) {
	f := newFake(t, "test-key")
	writeWorkDirFile(t, "notes.md", "# Notes")
	stdout, stderr, err := runClient(t, nil, "upload", "notes.md")
	if err != nil {
		t.Fatalf("upload run: %v; stderr %s", err, stderr)
	}
	hash := binHashOf(t, stdout)

	stdout, stderr, err = runClient(t, nil, "delete", "missing.txt")
	if err == nil {
		t.Fatalf("delete of an unknown path returned no error; stdout %s", stdout)
	}
	if stdout != "" {
		t.Errorf("stdout = %q, want nothing from a failed delete run", stdout)
	}
	if !strings.Contains(stderr, "missing.txt") || !strings.Contains(stderr, "404 path not found") {
		t.Errorf("stderr = %q, want an error naming missing.txt and the server's 404 path not found", stderr)
	}
	if f.deletesSeen() != 1 {
		t.Errorf("DELETEs = %d, want exactly one: the client never retries", f.deletesSeen())
	}
	if got := f.stored(hash + "/notes.md"); got != "# Notes" {
		t.Errorf("notes.md = %q, want the failed run to leave the bin as it was", got)
	}
}

// TestDeleteRefusesEveryUploadShape is the standalone rule: a delete run uploads nothing,
// so the flags that upload are not even defined on delete and each misuse is a usage
// refusal naming the flag.
func TestDeleteRefusesEveryUploadShape(t *testing.T) {
	cases := []struct {
		what string
		args []string
		want string
	}{
		{"piped stdin through --name", []string{"delete", "--name", "piped.txt"}, "flag provided but not defined: -name"},
		{"a folder through --archive", []string{"delete", "--archive", "hello"}, "flag provided but not defined: -archive"},
		{"a fresh bin through --new", []string{"delete", "--new"}, "flag provided but not defined: -new"},
		{"the old read-only flag", []string{"delete", "--describe"}, "flag provided but not defined: -describe"},
		{"--name after the folder flag", []string{"delete", "--folder", "drafts", "--name", "piped.txt"}, "flag provided but not defined: -name"},
	}
	for _, tc := range cases {
		f := newFake(t, "test-key")
		writeWorkDirFile(t, "notes.md", "# Notes")

		stdout, stderr, err := runClient(t, nil, tc.args...)
		if err == nil {
			t.Errorf("%s: run %v returned no error; stdout %s", tc.what, tc.args, stdout)
			continue
		}
		if !strings.Contains(stderr, tc.want) {
			t.Errorf("%s: stderr = %q, want it to carry %q", tc.what, stderr, tc.want)
		}
		if stdout != "" {
			t.Errorf("%s: stdout = %q, want nothing from a refused run", tc.what, stdout)
		}
		if f.requestsSeen() != 0 {
			t.Errorf("%s: requests = %d, want a refusal to make none", tc.what, f.requestsSeen())
		}
	}
}

// TestDeleteNamesAreCheckedBeforeAnyRequest reuses the local upload-name rules and the
// pointer from a slash-terminated path to --folder.
func TestDeleteNamesAreCheckedBeforeAnyRequest(t *testing.T) {
	cases := []struct {
		what string
		args []string
		want string
	}{
		{"a slash-terminated path", []string{"delete", "hello/"}, `delete "hello/" names a folder: use --folder hello`},
		{"the folder flag with the slash it adds itself", []string{"delete", "--folder", "hello/"}, `--folder "hello/" needs no trailing slash`},
		{"an absolute path", []string{"delete", "/etc/passwd"}, `delete "/etc/passwd": path must be relative`},
		{"an escaping path", []string{"delete", "../secret"}, `delete "../secret": path must not escape the bin`},
		{"a control character", []string{"delete", "bad\tname"}, "delete \"bad\\tname\": path may not contain control characters"},
		{"an empty path", []string{"delete", ""}, `delete "": empty path`},
		{"an escaping folder", []string{"delete", "--folder", ".."}, `--folder "..": path must not escape the bin`},
		{"the current directory as a folder", []string{"delete", "--folder", "."}, `--folder "."`},
	}
	for _, tc := range cases {
		f := newFake(t, "test-key")
		_, stderr, err := runClient(t, nil, tc.args...)
		if err == nil {
			t.Errorf("%s: run %v returned no error", tc.what, tc.args)
			continue
		}
		if !strings.Contains(stderr, tc.want) {
			t.Errorf("%s: stderr = %q, want it to carry %q", tc.what, stderr, tc.want)
		}
		if f.requestsSeen() != 0 {
			t.Errorf("%s: requests = %d, want a local refusal to make none", tc.what, f.requestsSeen())
		}
	}
}

// TestDeleteNeedsABinAndSaysWhereToFindIt is the read-the-same-bin rule: a delete run takes
// the config file or --bin, never creates a bin of its own.
func TestDeleteNeedsABinAndSaysWhereToFindIt(t *testing.T) {
	f := newFake(t, "test-key")

	stdout, stderr, err := runClient(t, nil, "delete", "notes.md")
	if err == nil {
		t.Fatalf("a delete run with no bin returned no error; stdout %s", stdout)
	}
	if !strings.Contains(stderr, "delete has no bin for this directory: pass --bin or upload something first") {
		t.Errorf("stderr = %q, want it to name --bin and an upload as the two ways to find a bin", stderr)
	}
	if f.requestsSeen() != 0 {
		t.Errorf("requests = %d, want a run with no bin to make none", f.requestsSeen())
	}

	// --bin names one, and the run does not write a config file or create a bin.
	hash := f.addBin("")
	f.seedFile(hash+"/notes.md", "# Notes")
	stdout, stderr, err = runClient(t, nil, "delete", "--bin", hash, "notes.md")
	if err != nil {
		t.Fatalf("--bin delete run: %v; stderr %s", err, stderr)
	}
	want := "deleted " + os.Getenv("SANDBIN_URL") + "/" + hash + "/notes.md\n" + os.Getenv("SANDBIN_URL") + "/" + hash + "/\n"
	if stdout != want {
		t.Errorf("stdout =\n%s\nwant\n%s", stdout, want)
	}
	if f.binCount() != 1 {
		t.Errorf("bins = %d, want the named bin only", f.binCount())
	}
	if _, err := os.Stat(configFileName); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the run wrote %s (%v), want a --bin run to leave no config file", configFileName, err)
	}
}

// TestDeleteNeedsTheAPIKeyLikeEveryWrite keeps the key guard in front of a delete run too.
func TestDeleteNeedsTheAPIKeyLikeEveryWrite(t *testing.T) {
	f := newFake(t, "test-key")
	hash := f.addBin("")
	f.seedFile(hash+"/notes.md", "# Notes")
	t.Setenv("SANDBIN_API_KEY", "")

	stdout, stderr, err := runClient(t, nil, "delete", "--bin", hash, "notes.md")
	if err == nil {
		t.Fatalf("a delete run without a key returned no error; stdout %s", stdout)
	}
	if !strings.Contains(stderr, "no API key: pass --api-key, set SANDBIN_API_KEY or run sandbin-client init") {
		t.Errorf("stderr = %q, want the key refusal every write run gives", stderr)
	}
	if f.requestsSeen() != 0 {
		t.Errorf("requests = %d, want the missing key to make none", f.requestsSeen())
	}
}

// TestDeleteCarriesTheBinPasswordAsBasicAuth is the protected-bin rule on the client side,
// and the 401 that says the password is missing.
func TestDeleteCarriesTheBinPasswordAsBasicAuth(t *testing.T) {
	f := newFake(t, "test-key")
	t.Setenv("SANDBIN_BIN_PASSWORD", "sesame")
	writeWorkDirFile(t, "secret.txt", "protected body")

	stdout, stderr, err := runClient(t, nil, "upload", "secret.txt")
	if err != nil {
		t.Fatalf("upload run: %v; stderr %s", err, stderr)
	}
	hash := binHashOf(t, stdout)

	stdout, stderr, err = runClient(t, nil, "delete", "secret.txt")
	if err != nil {
		t.Fatalf("delete run: %v; stderr %s", err, stderr)
	}
	if !strings.Contains(stdout, "/"+hash+"/secret.txt") {
		t.Errorf("stdout = %q, want the deleted file's URL", stdout)
	}
	if auths := f.deleteAuthNames(); len(auths) != 1 || auths[0] != hash {
		t.Errorf("DELETE Basic Auth user names = %v, want the bin hash %s", auths, hash)
	}
	if got := f.stored(hash + "/secret.txt"); got != "" {
		t.Errorf("secret.txt = %q, want it gone", got)
	}

	// Without the password the delete is the 401 that names the environment variable.
	t.Setenv("SANDBIN_BIN_PASSWORD", "")
	stdout, stderr, err = runClient(t, nil, "delete", "secret.txt")
	if err == nil {
		t.Fatalf("a delete run without the bin password returned no error; stdout %s", stdout)
	}
	if !strings.Contains(stderr, "bin password required") {
		t.Errorf("stderr = %q, want the server's 401 message", stderr)
	}
	if !strings.Contains(stderr, "set SANDBIN_BIN_PASSWORD to this bin's password") {
		t.Errorf("stderr = %q, want the hint naming SANDBIN_BIN_PASSWORD", stderr)
	}
	if got := f.stored(hash + "/secret.txt"); got != "" {
		t.Errorf("secret.txt = %q, want it gone from the earlier delete", got)
	}
}

// TestDeleteWithMetadataPatchesFirst is the combine rule: metadata flags ride along with
// delete, the metadata answer comes first, then the deleted lines, and the server saw the
// PATCH before the DELETE.
func TestDeleteWithMetadataPatchesFirst(t *testing.T) {
	f := newFake(t, "test-key")
	writeWorkDirFile(t, "notes.md", "# Notes")
	stdout, stderr, err := runClient(t, nil, "upload", "notes.md")
	if err != nil {
		t.Fatalf("upload run: %v; stderr %s", err, stderr)
	}
	hash := binHashOf(t, stdout)
	base := os.Getenv("SANDBIN_URL")

	var logged bytes.Buffer
	f.setLog(&logged)
	stdout, stderr, err = runClient(t, nil, "delete", "--title", "New title", "notes.md")
	if err != nil {
		t.Fatalf("delete run: %v; stderr %s", err, stderr)
	}
	want := "updated /" + hash + "/\n" +
		"deleted " + base + "/" + hash + "/notes.md\n" +
		base + "/" + hash + "/\n"
	if stdout != want {
		t.Errorf("stdout =\n%s\nwant\n%s", stdout, want)
	}
	if got := logged.String(); got != "request PATCH\nrequest DELETE\n" {
		t.Errorf("the server saw %q, want the PATCH before the DELETE", got)
	}
	if title, _ := f.binMeta(hash); title != "New title" {
		t.Errorf("stored title = %q, want New title", title)
	}
}

// TestDeleteEmptiedBinStaysThisDirectoriesBin is the reuse rule after the bin is emptied:
// the config file still names it and describe still reads it.
func TestDeleteEmptiedBinStaysThisDirectoriesBin(t *testing.T) {
	f := newFake(t, "test-key")
	writeWorkDirFile(t, "notes.md", "# Notes")
	stdout, stderr, err := runClient(t, nil, "upload", "--title", "Kept", "notes.md")
	if err != nil {
		t.Fatalf("upload run: %v; stderr %s", err, stderr)
	}
	hash := binHashOf(t, stdout)
	if raw, _ := readConfigFile(t); !bytes.Contains(raw, []byte(hash)) {
		t.Fatalf("the config file does not name bin %s:\n%s", hash, raw)
	}

	stdout, stderr, err = runClient(t, nil, "delete", "notes.md")
	if err != nil {
		t.Fatalf("delete run: %v; stderr %s", err, stderr)
	}
	if f.binCount() != 1 {
		t.Fatalf("bins = %d, want the emptied bin to be the one bin", f.binCount())
	}

	stdout, stderr, err = runClient(t, nil, "describe")
	if err != nil {
		t.Fatalf("describe after the delete: %v; stderr %s", err, stderr)
	}
	if !strings.Contains(stdout, "title: Kept") {
		t.Errorf("describe stdout = %q, want it to read the emptied bin", stdout)
	}
	if f.binCount() != 1 {
		t.Errorf("bins = %d, want no new bin after the delete", f.binCount())
	}
}

// TestDeleteFlagsAreInHelp keeps the usage text honest about the verbs and delete's
// folder flag: --help is a help request, so its answer lands on stdout and costs nothing.
func TestDeleteFlagsAreInHelp(t *testing.T) {
	f := newFake(t, "test-key")

	stdout, stderr, err := runClient(t, nil, "--help")
	if err != nil {
		t.Fatalf("--help: %v; stderr %s", err, stderr)
	}
	if stderr != "" {
		t.Errorf("stderr = %q, want the usage on stdout only", stderr)
	}
	for _, want := range []string{"upload", "init", "delete", "describe"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("the usage does not name the verb %s:\n%s", want, stdout)
		}
	}

	// delete's own help names its folder flag.
	stdout, stderr, err = runClient(t, nil, "delete", "--help")
	if err != nil {
		t.Fatalf("delete --help: %v; stderr %s", err, stderr)
	}
	if stderr != "" {
		t.Errorf("stderr = %q, want the usage on stdout only", stderr)
	}
	if !strings.Contains(stdout, "--folder") {
		t.Errorf("the delete usage does not name --folder:\n%s", stdout)
	}
	if f.requestsSeen() != 0 {
		t.Errorf("requests = %d, want none", f.requestsSeen())
	}
}

// TestBareRunPrintsVerbHelp: with no verb at all the client prints its usage on stdout,
// asks nothing of the server and exits like a success — the way a bare sandbin-client run
// has always answered.
func TestBareRunPrintsVerbHelp(t *testing.T) {
	f := newFake(t, "test-key")
	stdout, stderr, err := runClient(t, nil)
	if err != nil {
		t.Fatalf("bare run: %v; stderr %s", err, stderr)
	}
	if stderr != "" {
		t.Errorf("stderr = %q, want the usage on stdout only", stderr)
	}
	for _, want := range []string{"upload", "init", "delete", "describe"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("the usage does not name the verb %s:\n%s", want, stdout)
		}
	}
	if f.requestsSeen() != 0 {
		t.Errorf("requests = %d, want none", f.requestsSeen())
	}
}

// TestFileArgumentIsNotAVerb is the renamed command line speaking: a bare file name is no
// longer an upload, it is a request for a verb, and the refusal says so with zero requests.
func TestFileArgumentIsNotAVerb(t *testing.T) {
	f := newFake(t, "test-key")
	writeWorkDirFile(t, "notes.md", "# Notes")
	stdout, stderr, err := runClient(t, nil, "notes.md")
	if err == nil {
		t.Fatalf("run with a bare file name succeeded, want the verb refusal")
	}
	if !strings.Contains(stderr, "No help topic for 'notes.md'") {
		t.Errorf("stderr = %q, want the no-help-topic refusal naming notes.md", stderr)
	}
	if stdout != "" {
		t.Errorf("stdout = %q, want nothing", stdout)
	}
	if f.requestsSeen() != 0 {
		t.Errorf("requests = %d, want none", f.requestsSeen())
	}
}

// TestUploadMisuseIsAUsageError: a bad flag on a verb is rendered on stderr — never on
// stdout, which is for help requests — with the verb's own usage after it, and it makes
// no request.
func TestUploadMisuseIsAUsageError(t *testing.T) {
	f := newFake(t, "test-key")
	stdout, stderr, err := runClient(t, nil, "upload", "--bogus")
	if err == nil {
		t.Fatalf("upload --bogus succeeded, want the usage refusal")
	}
	if !strings.Contains(stderr, "Incorrect Usage: flag provided but not defined: -bogus") {
		t.Errorf("stderr = %q, want the Incorrect Usage line", stderr)
	}
	if !strings.Contains(stderr, "sandbin-client upload") {
		t.Errorf("stderr = %q, want the upload usage after it", stderr)
	}
	if stdout != "" {
		t.Errorf("stdout = %q, want a misuse answered on stderr only", stdout)
	}
	if f.requestsSeen() != 0 {
		t.Errorf("requests = %d, want none", f.requestsSeen())
	}
}

// TestUploadHelpIsNotAFailure: --help on a verb prints that verb's usage on stdout and
// exits like a success.
func TestUploadHelpIsNotAFailure(t *testing.T) {
	f := newFake(t, "test-key")
	stdout, stderr, err := runClient(t, nil, "upload", "--help")
	if err != nil {
		t.Fatalf("upload --help: %v; stderr %s", err, stderr)
	}
	if stderr != "" {
		t.Errorf("stderr = %q, want the usage on stdout only", stderr)
	}
	for _, want := range []string{"--name", "--archive", "--no-extract"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("the upload usage does not name %s:\n%s", want, stdout)
		}
	}
	if f.requestsSeen() != 0 {
		t.Errorf("requests = %d, want none", f.requestsSeen())
	}
}

// TestDeleteWithoutNamesRefuses keeps delete to paths: with nothing to take out the run
// says what it needs before it ever looks for a bin.
func TestDeleteWithoutNamesRefuses(t *testing.T) {
	f := newFake(t, "test-key")
	stdout, stderr, err := runClient(t, nil, "delete")
	if err == nil {
		t.Fatalf("bare delete succeeded, want the refusal")
	}
	if !strings.Contains(stderr, "delete names the paths to take out: pass file arguments or --folder NAME") {
		t.Errorf("stderr = %q, want the refusal naming file arguments and --folder", stderr)
	}
	if stdout != "" {
		t.Errorf("stdout = %q, want nothing", stdout)
	}
	if f.requestsSeen() != 0 {
		t.Errorf("requests = %d, want none", f.requestsSeen())
	}
}

// TestVersionFlagPrintsTheResolvedVersion pins the client's --version line to the resolver's
// own answer for this build: one line, nothing on stderr, and a successful exit.
func TestVersionFlagPrintsTheResolvedVersion(t *testing.T) {
	stdout, stderr, err := runClient(t, nil, "--version")
	if err != nil {
		t.Fatalf("sandbin-client --version returned %v, want no error; stderr %s", err, stderr)
	}
	want := "sandbin-client version " + version.String()
	if got := strings.TrimSpace(stdout); got != want {
		t.Errorf("sandbin-client --version stdout = %q, want %q", got, want)
	}
	if strings.Count(stdout, "\n") != 1 || !strings.HasSuffix(stdout, "\n") {
		t.Errorf("sandbin-client --version stdout = %q, want exactly one line", stdout)
	}
	if stderr != "" {
		t.Errorf("sandbin-client --version stderr = %q, want nothing", stderr)
	}
}

// The --json tests read the report the way a caller would: one JSON object, its keys, its
// actions with their fixed sentences and each result the raw body the server answered with.

type jsonActionProbe struct {
	Description string          `json:"description"`
	Result      json.RawMessage `json:"result"`
}

type jsonReportProbe struct {
	Status  string            `json:"status"`
	Bin     string            `json:"bin"`
	URL     string            `json:"url"`
	Actions []jsonActionProbe `json:"actions"`
	Message string            `json:"message"`
}

// decodeJSONReport fails the test unless stdout is exactly one JSON object, and hands back its
// fields plus its key set, so a test can also say which keys a report left out.
func decodeJSONReport(t *testing.T, stdout string) (jsonReportProbe, map[string]json.RawMessage) {
	t.Helper()
	var rep jsonReportProbe
	if err := json.Unmarshal([]byte(stdout), &rep); err != nil {
		t.Fatalf("--json stdout is not one JSON object: %v\n%s", err, stdout)
	}
	var keys map[string]json.RawMessage
	if err := json.Unmarshal([]byte(stdout), &keys); err != nil {
		t.Fatalf("--json stdout is not one JSON object: %v\n%s", err, stdout)
	}
	return rep, keys
}

func assertActionDescriptions(t *testing.T, rep jsonReportProbe, want []string) {
	t.Helper()
	got := make([]string, 0, len(rep.Actions))
	for _, action := range rep.Actions {
		got = append(got, action.Description)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("action descriptions = %v, want %v", got, want)
	}
}

func decodeActionResult(t *testing.T, raw json.RawMessage) any {
	t.Helper()
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatalf("action result %q is not JSON: %v", raw, err)
	}
	return v
}

// TestUploadJSONActions is the upload report: a run that creates its bin stores its files, and
// every action names its step with the fixed sentence and carries the server's own raw answer.
// The same directory then gets a title through the metadata PATCH, which is what the fixed
// patch sentence belongs to.
func TestUploadJSONActions(t *testing.T) {
	f := newFake(t, "test-key")
	writeWorkDirFile(t, "a.txt", "aaa")
	writeWorkDirFile(t, "b.md", "bbb")
	base := os.Getenv("SANDBIN_URL")

	stdout, stderr, err := runClient(t, nil, "upload", "--json", "a.txt", "b.md")
	if err != nil {
		t.Fatalf("upload --json: %v; stderr %s", err, stderr)
	}
	if stderr != "" {
		t.Errorf("stderr = %q, want nothing on a successful run", stderr)
	}
	rep, _ := decodeJSONReport(t, stdout)
	if rep.Status != "ok" {
		t.Errorf("status = %q, want ok", rep.Status)
	}
	if rep.Bin != "bin0001" || rep.URL != base+"/bin0001/" {
		t.Errorf("bin = %q, url = %q, want the created bin and its address at top level", rep.Bin, rep.URL)
	}
	assertActionDescriptions(t, rep, []string{"create the bin", "store a.txt", "store b.md"})
	if got := decodeActionResult(t, rep.Actions[0].Result); !reflect.DeepEqual(got, map[string]any{
		"bin": "bin0001", "url": "/bin0001/", "title": "", "description": "",
		"has_password": false, "created_at": fakeCreatedAt(1),
	}) {
		t.Errorf("create result = %v, want the bin object the POST answered", got)
	}
	if got := decodeActionResult(t, rep.Actions[1].Result); !reflect.DeepEqual(got, map[string]any{
		"path": "a.txt", "size": float64(len("aaa")), "updated_at": fakeFileUpdatedAt,
	}) {
		t.Errorf("store a.txt result = %v, want the stored row the PUT answered", got)
	}
	if got := decodeActionResult(t, rep.Actions[2].Result); !reflect.DeepEqual(got, map[string]any{
		"path": "b.md", "size": float64(len("bbb")), "updated_at": fakeFileUpdatedAt,
	}) {
		t.Errorf("store b.md result = %v, want the stored row the PUT answered", got)
	}

	// A metadata flag on the bin this run stored is the PATCH action, before the store.
	stdout, stderr, err = runClient(t, nil, "upload", "--json", "--title", "Audit notes", "a.txt")
	if err != nil {
		t.Fatalf("metadata upload --json: %v; stderr %s", err, stderr)
	}
	rep, _ = decodeJSONReport(t, stdout)
	if rep.Status != "ok" {
		t.Errorf("status = %q, want ok", rep.Status)
	}
	assertActionDescriptions(t, rep, []string{"set the bin title and description", "store a.txt"})
	if got := decodeActionResult(t, rep.Actions[0].Result); !reflect.DeepEqual(got, map[string]any{
		"bin": "bin0001", "url": "/bin0001/", "title": "Audit notes", "description": "",
		"has_password": false, "created_at": fakeCreatedAt(1),
	}) {
		t.Errorf("patch result = %v, want the bin row the PATCH answered", got)
	}
	// The wire behind the report: the create POST and two PUTs, then one PATCH and one PUT.
	if f.requestsSeen() != 5 || f.putsSeen() != 3 || f.patchesSeen() != 1 {
		t.Errorf("requests = %d (PUTs %d, PATCHes %d), want 1 POST, 3 PUTs and 1 PATCH",
			f.requestsSeen(), f.putsSeen(), f.patchesSeen())
	}
}

// TestUploadJSONReusesBinWithoutCreate is the reuse rule on the report: a stored bin is not
// a step, so no create the bin action appears — while bin and url still name it.
func TestUploadJSONReusesBinWithoutCreate(t *testing.T) {
	f := newFake(t, "test-key")
	writeWorkDirFile(t, "a.txt", "aaa")
	first, _, err := runClient(t, nil, "upload", "a.txt")
	if err != nil {
		t.Fatalf("first run: %v", err)
	}
	hash := binHashOf(t, first)
	base := os.Getenv("SANDBIN_URL")

	writeWorkDirFile(t, "b.md", "bbb")
	stdout, stderr, err := runClient(t, nil, "upload", "--json", "b.md")
	if err != nil {
		t.Fatalf("upload --json: %v; stderr %s", err, stderr)
	}
	rep, _ := decodeJSONReport(t, stdout)
	if rep.Status != "ok" {
		t.Errorf("status = %q, want ok", rep.Status)
	}
	if rep.Bin != hash || rep.URL != base+"/"+hash+"/" {
		t.Errorf("bin = %q, url = %q, want the reused bin named at top level", rep.Bin, rep.URL)
	}
	assertActionDescriptions(t, rep, []string{"store b.md"})
	if f.binCount() != 1 {
		t.Errorf("bins = %d, want the stored bin only", f.binCount())
	}
}

// TestUploadJSONStopsAtFailedStep is Review Focus 5: a refusal on the third file still leaves
// one complete JSON object on stdout — three actions, the failed step's result the refusal
// envelope — exits non-zero, and prints no sandbin-client: error line, only the protected-bin
// warning on stderr.
func TestUploadJSONStopsAtFailedStep(t *testing.T) {
	f := newFake(t, "test-key")
	hash := f.addBin("")
	base := os.Getenv("SANDBIN_URL")
	writeWorkDirFile(t, configFileName, "sandbin_url: "+base+"\nbin: "+hash+"\nprotected: true\n")
	for _, name := range []string{"a.txt", "b.txt", "c.txt"} {
		writeWorkDirFile(t, name, "body of "+name)
	}
	f.setPutFail(http.StatusUnauthorized)
	f.setPutFailBody(`{"status":"error","code":401,"message":"bin password required"}` + "\n")
	f.setPutFailAfter(2)

	stdout, stderr, err := runClient(t, nil, "upload", "--json", "a.txt", "b.txt", "c.txt")
	if err == nil {
		t.Fatalf("upload against a refused third file succeeded, want a non-zero exit")
	}
	if want := "sandbin-client: warning: bin " + hash + " has a password and SANDBIN_BIN_PASSWORD is not set\n"; stderr != want {
		t.Errorf("stderr = %q, want only the protected-bin warning", stderr)
	}
	rep, _ := decodeJSONReport(t, stdout)
	if rep.Status != "error" {
		t.Errorf("status = %q, want error", rep.Status)
	}
	if rep.Message != "bin password required" {
		t.Errorf("message = %q, want the refused envelope's message", rep.Message)
	}
	if rep.Bin != hash || rep.URL != base+"/"+hash+"/" {
		t.Errorf("bin = %q, url = %q, want the bin named at top level", rep.Bin, rep.URL)
	}
	assertActionDescriptions(t, rep, []string{"store a.txt", "store b.txt", "store c.txt"})
	for i, name := range []string{"a.txt", "b.txt"} {
		if got := decodeActionResult(t, rep.Actions[i].Result); !reflect.DeepEqual(got, map[string]any{
			"path": name, "size": float64(len("body of " + name)), "updated_at": fakeFileUpdatedAt,
		}) {
			t.Errorf("store %s result = %v, want the stored row the PUT answered", name, got)
		}
	}
	if got := decodeActionResult(t, rep.Actions[2].Result); !reflect.DeepEqual(got, map[string]any{
		"status": "error", "code": float64(http.StatusUnauthorized), "message": "bin password required",
	}) {
		t.Errorf("failed step result = %v, want the refusal envelope", got)
	}
	// Three requests is the proof the array stopped at the failed step and nothing retried.
	if f.requestsSeen() != 3 || f.putsSeen() != 3 {
		t.Errorf("requests = %d (PUTs %d), want the three the report lists", f.requestsSeen(), f.putsSeen())
	}
}

// TestJSONActionRecordsNonJSONBodyAsPlainString pins note()'s non-JSON branch: a server that
// answers a refusal with a plain-text body (here the harness's injected failure) still leaves one
// parseable report whose failed action carries that body as a JSON string, not an object — and
// stdout is never silently empty.
func TestJSONActionRecordsNonJSONBodyAsPlainString(t *testing.T) {
	f := newFake(t, "test-key")
	f.setPutFail(http.StatusForbidden) // no putFailBody: the refusal body is the harness's plain text
	writeWorkDirFile(t, "a.md", "aaa")

	stdout, stderr, err := runClient(t, nil, "upload", "--json", "a.md")
	if err == nil {
		t.Fatalf("upload --json against a refused PUT succeeded, want a non-zero exit")
	}
	if stderr != "" {
		t.Errorf("stderr = %q, want nothing on a jsonMode run", stderr)
	}
	if stdout == "" {
		t.Fatalf("stdout is empty: the report failed to marshal a non-JSON body")
	}
	rep, _ := decodeJSONReport(t, stdout)
	if rep.Status != "error" {
		t.Errorf("status = %q, want error", rep.Status)
	}
	if rep.Message != "injected failure" {
		t.Errorf("message = %q, want the plain body as the relayed message", rep.Message)
	}
	assertActionDescriptions(t, rep, []string{"create the bin", "store a.md"})
	if got := decodeActionResult(t, rep.Actions[1].Result); !reflect.DeepEqual(got, "injected failure") {
		t.Errorf("store a.md result = %#v, want the plain body recorded as the JSON string %q", got, "injected failure")
	}
}

// TestListJSONActions is the list report: the one GET /api/bins as the list bins action, its
// raw page body as the result, and no bin or url — a listing worked on no bin.
func TestListJSONActions(t *testing.T) {
	f := newFake(t, "test-key")
	f.addBinMeta("", "alpha bin", "the oldest")
	f.addBinMeta("", "gamma bin", "the newest")

	stdout, stderr, err := runClient(t, nil, "list", "--json")
	if err != nil {
		t.Fatalf("list --json: %v; stderr %s", err, stderr)
	}
	if stderr != "" {
		t.Errorf("stderr = %q, want nothing on a successful run", stderr)
	}
	rep, keys := decodeJSONReport(t, stdout)
	if rep.Status != "ok" {
		t.Errorf("status = %q, want ok", rep.Status)
	}
	if _, ok := keys["bin"]; ok {
		t.Errorf("the list report carries a bin key, want it left out")
	}
	if _, ok := keys["url"]; ok {
		t.Errorf("the list report carries a url key, want it left out")
	}
	assertActionDescriptions(t, rep, []string{"list bins"})
	want := map[string]any{"bins": []any{
		map[string]any{"bin": "bin0002", "url": "/bin0002/", "title": "gamma bin",
			"description": "the newest", "has_password": false, "created_at": fakeCreatedAt(2)},
		map[string]any{"bin": "bin0001", "url": "/bin0001/", "title": "alpha bin",
			"description": "the oldest", "has_password": false, "created_at": fakeCreatedAt(1)},
	}}
	if got := decodeActionResult(t, rep.Actions[0].Result); !reflect.DeepEqual(got, want) {
		t.Errorf("list result = %v, want the page body the GET answered", got)
	}
	if f.listRequests() != 1 {
		t.Errorf("GET /api/bins = %d, want the one request the report lists", f.listRequests())
	}
}

// TestDescribeJSONObject is the describe report, pinned byte for byte: the run's status, the
// bin and its address at top level, and the one describe the bin action carrying the whole
// inspect answer.
func TestDescribeJSONObject(t *testing.T) {
	f := newFake(t, "test-key")
	hash := f.addBinMeta("", "Release notes", "notes for the release")
	base := os.Getenv("SANDBIN_URL")

	stdout, stderr, err := runClient(t, nil, "describe", "--json", "--bin", hash)
	if err != nil {
		t.Fatalf("describe --json: %v; stderr %s", err, stderr)
	}
	if stderr != "" {
		t.Errorf("stderr = %q, want nothing on a successful run", stderr)
	}
	want := `{"status":"ok","bin":"bin0001","url":"` + base + `/bin0001/","actions":[{"description":"describe the bin",` +
		`"result":{"bin":"bin0001","url":"/bin0001/","title":"Release notes","description":"notes for the release",` +
		`"has_password":false,"created_at":"` + fakeCreatedAt(1) + `","files":[]}}]}` + "\n"
	if stdout != want {
		t.Errorf("stdout =\n%s\nwant exactly\n%s", stdout, want)
	}
	rep, keys := decodeJSONReport(t, stdout)
	if rep.Status != "ok" || rep.Bin != hash || rep.URL != base+"/"+hash+"/" {
		t.Errorf("status = %q, bin = %q, url = %q, want ok and the inspected bin named", rep.Status, rep.Bin, rep.URL)
	}
	if _, ok := keys["message"]; ok {
		t.Errorf("the ok report carries a message key, want it left out")
	}
}

// TestDeleteJSONActions is the delete report: one delete <path> action per DELETE, in the
// order the run named them, each carrying the server's deleted-paths answer. The flag-after-
// path spelling reorders --json the same way it reorders every delete flag.
func TestDeleteJSONActions(t *testing.T) {
	f := newFake(t, "test-key")
	for _, name := range []string{"notes.md", "other.md", "third.md"} {
		writeWorkDirFile(t, name, "body of "+name)
	}
	first, _, err := runClient(t, nil, "upload", "notes.md", "other.md", "third.md")
	if err != nil {
		t.Fatalf("upload run: %v", err)
	}
	hash := binHashOf(t, first)
	base := os.Getenv("SANDBIN_URL")

	stdout, stderr, err := runClient(t, nil, "delete", "--json", "notes.md", "other.md")
	if err != nil {
		t.Fatalf("delete --json: %v; stderr %s", err, stderr)
	}
	if stderr != "" {
		t.Errorf("stderr = %q, want nothing on a successful run", stderr)
	}
	rep, _ := decodeJSONReport(t, stdout)
	if rep.Status != "ok" {
		t.Errorf("status = %q, want ok", rep.Status)
	}
	if rep.Bin != hash || rep.URL != base+"/"+hash+"/" {
		t.Errorf("bin = %q, url = %q, want the deleted-from bin named at top level", rep.Bin, rep.URL)
	}
	assertActionDescriptions(t, rep, []string{"delete notes.md", "delete other.md"})
	if got := decodeActionResult(t, rep.Actions[0].Result); !reflect.DeepEqual(got, map[string]any{"deleted": []any{"notes.md"}}) {
		t.Errorf("delete notes.md result = %v, want the DELETE answer", got)
	}
	if got := decodeActionResult(t, rep.Actions[1].Result); !reflect.DeepEqual(got, map[string]any{"deleted": []any{"other.md"}}) {
		t.Errorf("delete other.md result = %v, want the DELETE answer", got)
	}

	stdout, stderr, err = runClient(t, nil, "delete", "third.md", "--json")
	if err != nil {
		t.Fatalf("delete third.md --json: %v; stderr %s", err, stderr)
	}
	rep, _ = decodeJSONReport(t, stdout)
	if rep.Status != "ok" {
		t.Errorf("status = %q, want ok", rep.Status)
	}
	assertActionDescriptions(t, rep, []string{"delete third.md"})
	if f.deletesSeen() != 3 {
		t.Errorf("DELETEs = %d, want the three the two reports list", f.deletesSeen())
	}
}

// TestJSONRefusalWithoutServerIsClientSentence is the no-request refusal: a run that never got
// to ask a server answers status error with the client's own sentence, an empty actions array,
// and nothing else — pinned byte for byte.
func TestJSONRefusalWithoutServerIsClientSentence(t *testing.T) {
	f := newFake(t, "test-key")
	t.Setenv("SANDBIN_URL", "")
	writeWorkDirFile(t, "a.txt", "aaa")

	stdout, stderr, err := runClient(t, nil, "upload", "--json", "a.txt")
	if err == nil {
		t.Fatalf("upload --json without a server URL succeeded, want a non-zero exit")
	}
	want := `{"status":"error","actions":[],"message":"no server URL: pass --url, set SANDBIN_URL or run sandbin-client init"}` + "\n"
	if stdout != want {
		t.Errorf("stdout =\n%s\nwant exactly\n%s", stdout, want)
	}
	if stderr != "" {
		t.Errorf("stderr = %q, want the sandbin-client: line silenced under --json", stderr)
	}
	rep, keys := decodeJSONReport(t, stdout)
	if rep.Status != "error" || rep.Message != "no server URL: pass --url, set SANDBIN_URL or run sandbin-client init" {
		t.Errorf("status = %q, message = %q, want the error status and the client's own sentence", rep.Status, rep.Message)
	}
	if len(rep.Actions) != 0 {
		t.Errorf("actions = %v, want the empty array", rep.Actions)
	}
	if _, ok := keys["bin"]; ok {
		t.Errorf("the report carries a bin key, want it left out")
	}
	if f.requestsSeen() != 0 {
		t.Errorf("requests = %d, want none", f.requestsSeen())
	}
}

// TestDescribeLargeBinOver4KiB proves GET /api/bins/{hash} answers larger than 4 KiB
// are read in full and formatted normally under both plain text (with --bin=<hash>)
// and --json modes, instead of being truncated mid-JSON.
func TestDescribeLargeBinOver4KiB(t *testing.T) {
	f := newFake(t, "test-key")
	hash := f.addBinMeta("", "Large bin", "a bin with eighty files")
	const fileCount = 80
	var wantFiles strings.Builder
	for i := range fileCount {
		name := fmt.Sprintf("dir/file-%03d.txt", i)
		f.seedFileAt(hash+"/"+name, "body", fakeFileUpdatedAt)
		fmt.Fprintf(&wantFiles, "  %s  4 bytes  %s\n", name, fakeFileUpdatedAt)
	}
	base := os.Getenv("SANDBIN_URL")

	stdout, stderr, err := runClient(t, nil, "describe", "--bin="+hash)
	if err != nil {
		t.Fatalf("describe --bin=%s: %v; stderr %s", hash, err, stderr)
	}
	if stderr != "" {
		t.Errorf("stderr = %q, want nothing", stderr)
	}
	want := "bin: " + hash + "\n" +
		"title: Large bin\n" +
		"description: a bin with eighty files\n" +
		"password: no\n" +
		"created: " + fakeCreatedAt(1) + "\n" +
		"files:\n" +
		wantFiles.String()
	if stdout != want {
		t.Errorf("describe stdout mismatch:\ngot:\n%s\nwant:\n%s", stdout, want)
	}

	stdout, stderr, err = runClient(t, nil, "describe", "--json", "--bin="+hash)
	if err != nil {
		t.Fatalf("describe --json --bin=%s: %v; stderr %s", hash, err, stderr)
	}
	if stderr != "" {
		t.Errorf("stderr = %q, want nothing", stderr)
	}
	rep, _ := decodeJSONReport(t, stdout)
	if rep.Status != "ok" || rep.Bin != hash || rep.URL != base+"/"+hash+"/" {
		t.Errorf("status = %q, bin = %q, url = %q, want ok and %s", rep.Status, rep.Bin, rep.URL, hash)
	}
	assertActionDescriptions(t, rep, []string{"describe the bin"})
	if len(rep.Actions[0].Result) <= 4<<10 {
		t.Fatalf("inspect JSON length = %d, want > 4096 bytes to exercise >4 KiB response handling", len(rep.Actions[0].Result))
	}
	var got binJSON
	if err := json.Unmarshal(rep.Actions[0].Result, &got); err != nil {
		t.Fatalf("unmarshal describe action result: %v", err)
	}
	if got.Bin != hash || len(got.Files) != fileCount {
		t.Fatalf("got bin %q with %d files, want %q with %d files", got.Bin, len(got.Files), hash, fileCount)
	}
	if got.Files[0].Path != "dir/file-000.txt" || got.Files[fileCount-1].Path != "dir/file-079.txt" {
		t.Errorf("files endpoints = (%q, %q), want (dir/file-000.txt, dir/file-079.txt)", got.Files[0].Path, got.Files[fileCount-1].Path)
	}
}

// TestListLargePageOver4KiB proves a single GET /api/bins page exceeding 4 KiB is read
// in full and printed without mid-JSON truncation.
func TestListLargePageOver4KiB(t *testing.T) {
	f := newFake(t, "test-key")
	const binCount = 30
	for i := 1; i <= binCount; i++ {
		f.addBinMeta(
			"",
			fmt.Sprintf("Bin title number %02d", i),
			fmt.Sprintf("Detailed description for bin %02d so that one page exceeds four kilobytes of JSON", i),
		)
	}

	stdout, stderr, err := runClient(t, nil, "list")
	if err != nil {
		t.Fatalf("list: %v; stderr %s", err, stderr)
	}
	if stderr != "" {
		t.Errorf("stderr = %q, want nothing", stderr)
	}
	var want strings.Builder
	for i := binCount; i >= 1; i-- {
		fmt.Fprintf(&want, "  bin%04d  %s  Bin title number %02d\n", i, fakeCreatedAt(i), i)
	}
	if stdout != want.String() {
		t.Errorf("list stdout mismatch:\ngot:\n%s\nwant:\n%s", stdout, want.String())
	}
	if got := f.listRequests(); got != 1 {
		t.Errorf("GET /api/bins requests = %d, want 1 single page", got)
	}

	stdout, stderr, err = runClient(t, nil, "list", "--json")
	if err != nil {
		t.Fatalf("list --json: %v; stderr %s", err, stderr)
	}
	if stderr != "" {
		t.Errorf("stderr = %q, want nothing", stderr)
	}
	rep, _ := decodeJSONReport(t, stdout)
	if rep.Status != "ok" {
		t.Errorf("status = %q, want ok", rep.Status)
	}
	assertActionDescriptions(t, rep, []string{"list bins"})
	if len(rep.Actions[0].Result) <= 4<<10 {
		t.Fatalf("list page JSON length = %d, want > 4096 bytes to exercise >4 KiB response handling", len(rep.Actions[0].Result))
	}
}

// TestDeleteFolderLargeResponseOver4KiB proves DELETE /{bin}/{folder}/ with a >4 KiB
// deleted-paths JSON answer succeeds and prints every deleted file plus the bin URL.
func TestDeleteFolderLargeResponseOver4KiB(t *testing.T) {
	f := newFake(t, "test-key")
	hash := f.addBin("")
	base := os.Getenv("SANDBIN_URL")
	writeWorkDirFile(t, configFileName, "sandbin_url: "+base+"\nbin: "+hash+"\n")

	const fileCount = 200
	var want strings.Builder
	deleted := make([]string, 0, fileCount)
	for i := range fileCount {
		name := fmt.Sprintf("bulk/nested/item-%03d.txt", i)
		f.seedFileAt(hash+"/"+name, "x", fakeFileUpdatedAt)
		deleted = append(deleted, name)
		fmt.Fprintf(&want, "deleted %s/%s/%s\n", base, hash, name)
	}
	fmt.Fprintf(&want, "%s/%s/\n", base, hash)

	rawAnswer, err := json.Marshal(struct {
		Deleted []string `json:"deleted"`
	}{deleted})
	if err != nil {
		t.Fatalf("marshal expected delete payload: %v", err)
	}
	if len(rawAnswer) <= 4<<10 {
		t.Fatalf("expected delete JSON length = %d, want > 4096 bytes", len(rawAnswer))
	}

	stdout, stderr, err := runClient(t, nil, "delete", "--folder", "bulk")
	if err != nil {
		t.Fatalf("delete --folder bulk: %v; stderr %s", err, stderr)
	}
	if stderr != "" {
		t.Errorf("stderr = %q, want nothing", stderr)
	}
	if stdout != want.String() {
		t.Errorf("delete stdout mismatch:\ngot:\n%s\nwant:\n%s", stdout, want.String())
	}
	if got := f.deletesSeen(); got != 1 {
		t.Errorf("DELETE requests = %d, want 1", got)
	}
}

// TestClientDoRefusesOversizedSuccessBody proves a 2xx response exceeding maxRespBytes
// fails cleanly with an explicit size error (never dumping truncated JSON via "server
// answered") and leaves cl.actions empty, while a body at the exact cap still succeeds.
func TestClientDoRefusesOversizedSuccessBody(t *testing.T) {
	payload := `{"bin":"bin0001","url":"/bin0001/","title":"Boundary","description":"` +
		strings.Repeat("a", 200) + `","has_password":false,"created_at":"2026-01-01T00:00:00Z","files":[]}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		io.WriteString(w, payload)
	}))
	t.Cleanup(srv.Close)

	cl, err := newClient(srv.URL, "test-key", "")
	if err != nil {
		t.Fatalf("newClient: %v", err)
	}

	// Exact limit succeeds and records the action.
	cl.maxRespBytes = int64(len(payload))
	info, err := cl.inspectBin("bin0001")
	if err != nil {
		t.Fatalf("inspectBin at exact cap (%d bytes): %v", cl.maxRespBytes, err)
	}
	if info.Hash != "bin0001" || info.Title != "Boundary" {
		t.Errorf("got info = %+v, want bin0001 / Boundary", info)
	}
	if len(cl.actions) != 1 {
		t.Errorf("len(cl.actions) = %d, want 1 at exact cap", len(cl.actions))
	}

	// One byte over the cap is refused explicitly without recording a truncated action.
	cl.actions = nil
	cl.maxRespBytes = int64(len(payload)) - 1
	_, err = cl.inspectBin("bin0001")
	if err == nil {
		t.Fatalf("inspectBin over cap (%d > %d) succeeded, want error", len(payload), cl.maxRespBytes)
	}
	if !strings.Contains(err.Error(), fmt.Sprintf("response body too large (over %d bytes)", cl.maxRespBytes)) {
		t.Errorf("error = %q, want response body too large (over %d bytes)", err.Error(), cl.maxRespBytes)
	}
	if strings.Contains(err.Error(), "server answered") {
		t.Errorf("error = %q, must not fall through to truncated 'server answered' dump", err.Error())
	}
	if len(cl.actions) != 0 {
		t.Errorf("len(cl.actions) = %d, want 0 so no truncated payload is recorded", len(cl.actions))
	}
}
