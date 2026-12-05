package main

import (
	"bytes"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"log"
	"mime"
	"net"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"text/template"
	"time"

	"github.com/yookoala/sandbin"
	"github.com/yookoala/sandbin/internal/errpage"
	"github.com/yookoala/sandbin/internal/frontpage"
	"github.com/yookoala/sandbin/internal/robots"
	"github.com/yookoala/sandbin/internal/version"
	"golang.org/x/crypto/bcrypt"
)

const (
	apiKeyHeader        = "X-API-Key"
	maxPathLen          = 256
	maxPathSegs         = 16
	maxTitleBytes       = 200
	maxDescriptionBytes = 2000
)

// maxBodyBytes caps every PUT body and every extracted archive entry. Kept as a
// var so boundary and bomb tests can scale it down without allocating 100 MiB.
var maxBodyBytes int64 = 100 << 20 // 100 MiB per PUT

type server struct {
	store  *Store
	apiKey []byte

	// trustedProxies adds configured proxy addresses to the loopback, private and
	// link-local sockets whose X-Forwarded-For clientIP already believes.
	trustedProxies proxyList

	// apiMux is the /api dispatch's mux and apiMethods its authoritative route table
	// (path → allowed methods). Every server in this repo is a composite literal that
	// cannot run an initializer, so both build once inside apiOnce on the first /api
	// request; see newAPIRoutes.
	apiOnce    sync.Once
	apiMux     *http.ServeMux
	apiMethods map[string][]string
}

// ServeHTTP sends "/" to the front page (GET) and everything else to the bin subrouter. Path
// validation happens here, before anything touches SQL.
func (s *server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !strings.HasPrefix(r.URL.Path, "/") {
		http.Error(w, "unknown bin", http.StatusNotFound)
		return
	}

	if r.URL.Path == "/" {
		// POST / used to make a bin; creation lives at POST /api/bins now, so the root
		// answers a write with the plain 405 every other known path gives a method it does not
		// take.
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		s.renderFrontPage(w, r)
		return
	}

	// "api" is no eight-hex hash and "openapi.json" holds dots, so neither can ever name or
	// shadow a bin, same reasoning as the static routes below it. The whole /api surface and
	// the OpenAPI document dispatch in api.go on an http.ServeMux, every request classified
	// against its authoritative route table before the mux answers it: GET|HEAD /api/health
	// is the unauthenticated probe the container HEALTHCHECK asks for, POST /api/key is the
	// pure key check — good key 200 with {"status":"ok"}, wrong key charged — POST /api/bins
	// makes a bin from a JSON body, GET /api/bins is the key-gated paged listing, GET, PATCH
	// and DELETE /api/bins/{hash} inspect, update and delete one, and GET /openapi.json serves
	// the machine-readable contract — key-free, never charged, answered even while the address
	// is blocked.
	if r.URL.Path == "/openapi.json" || r.URL.Path == "/api" || strings.HasPrefix(r.URL.Path, "/api/") {
		s.apiRoutes(w, r)
		return
	}

	// "robots.txt" holds dots, so it can never name a hex bin hash, same reasoning as the /api branch.
	// It asks crawlers to index nothing on this instance; it needs no key and charges nothing.
	if r.URL.Path == "/robots.txt" {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		io.WriteString(w, robots.Text)
		return
	}

	// "favicon.svg" holds a dot, so it can never name an eight-hex bin hash, same reasoning as
	// /robots.txt above. It serves Sandbin's square SVG mark for browser tabs; it needs no key
	// and charges nothing.
	if r.URL.Path == "/favicon.svg" {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Content-Type", "image/svg+xml")
		io.WriteString(w, sandbin.FaviconSVG)
		return
	}

	// "skills" is not a hex hash, so this exact path can never name a bin, same reasoning as
	// the two above. Only GET answers; a GET never charges and a 405 answers before any key.
	if r.URL.Path == "/skills/sandbin-preview/SKILL.md" || r.URL.Path == "/skills/sandbin-preview/install.sh" {
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		// Both files are text/templates whose {{.Base}} is filled with the address this
		// request arrived at, so a downloaded skill or installer names exactly the
		// server the visitor reached, behind proxies included.
		tmpl, contentType := skillTemplate, "text/markdown; charset=utf-8"
		if r.URL.Path == "/skills/sandbin-preview/install.sh" {
			tmpl, contentType = installTemplate, "text/plain; charset=utf-8"
		}
		var buf bytes.Buffer
		if err := tmpl.Execute(&buf, skillData{Base: s.frontBase(r), ClientVersion: installPin()}); err != nil {
			log.Printf("render %s: %v", r.URL.Path, err)
			http.Error(w, "render failed", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", contentType)
		w.Write(buf.Bytes())
		return
	}

	// "docs" is no eight-hex hash, so this branch can never name a bin, same reasoning as the
	// three above. Only GET and HEAD answer, and a page is chosen by looking its whole name up
	// in the map built at startup: nothing under /docs is ever joined onto a path.
	if r.URL.Path == "/docs" || r.URL.Path == "/docs/" || strings.HasPrefix(r.URL.Path, "/docs/") {
		s.serveDocs(w, r)
		return
	}

	hash, sub, ok := splitBinPath(r.URL.Path)
	if !ok {
		// "/{hash}" without its trailing slash redirects to "/{hash}/" (301) when that
		// bin exists, so relative links inside the bin resolve. GitHub does the same for
		// its pages. Unknown hashes keep their 404 — GET answers the pretty 404 page,
		// PUT and DELETE answer the envelope's bin not found, and every other method
		// keeps its plain unknown bin — and no method outside GET redirects: a redirect
		// would silently change what a PUT or DELETE meant.
		if r.Method == http.MethodGet {
			if seg, single := singleSegment(r.URL.Path); single {
				if _, exists, err := s.store.GetBin(seg); err != nil {
					log.Printf("get bin %q: %v", seg, err)
				} else if exists {
					target := r.URL.Path + "/"
					if r.URL.RawQuery != "" {
						target += "?" + r.URL.RawQuery
					}
					http.Redirect(w, r, target, http.StatusMovedPermanently)
					return
				}
			}
		}
		// The PUT/DELETE pair answers the unknown hash with the resource it tried to select;
		// the GET that found nothing answers the pretty 404 page; every other method keeps
		// today's plain unknown bin.
		if r.Method == http.MethodPut || r.Method == http.MethodDelete {
			s.writeAPIError(w, http.StatusNotFound, "bin not found")
		} else if r.Method == http.MethodGet {
			s.writeNotFoundForSegment(w, r, strings.TrimPrefix(r.URL.Path, "/"))
		} else {
			http.Error(w, "unknown bin", http.StatusNotFound)
		}
		return
	}
	if hash == "." || hash == ".." {
		if r.Method == http.MethodPut || r.Method == http.MethodDelete {
			s.writeAPIError(w, http.StatusBadRequest, "path must not contain . or ..")
		} else {
			http.Error(w, "path must not contain . or ..", http.StatusBadRequest)
		}
		return
	}
	s.binRoutes(w, r, hash, sub)
}

// splitBinPath cuts "/{hash}/{sub}" into its bin hash and the raw sub path
// below it. ok is false when there is no bin segment to look for.
func splitBinPath(urlPath string) (hash, sub string, ok bool) {
	first, rest, found := strings.Cut(strings.TrimPrefix(urlPath, "/"), "/")
	if !found || first == "" {
		return "", "", false
	}
	return first, rest, true
}

// singleSegment reports the lone segment when urlPath is exactly "/seg" with a
// non-empty segment — the shape "/{hash}" missing its trailing slash.
func singleSegment(urlPath string) (string, bool) {
	seg := strings.TrimPrefix(urlPath, "/")
	if seg == "" || strings.Contains(seg, "/") {
		return "", false
	}
	return seg, true
}

// binHashRE is the only spelling a bin hash can take: the store writes four random bytes as
// hex.EncodeToString, so exactly eight lowercase hex characters. A path whose first segment
// matches it could name a bin; anything else cannot.
var binHashRE = regexp.MustCompile(`^[0-9a-f]{8}$`)

// writeErrPage renders one of internal/errpage's 404 templates with the shared BrandCSS and
// ThemeJS and answers 404 HTML.
func (s *server) writeErrPage(w http.ResponseWriter, r *http.Request, render func(io.Writer, errpage.Data) error, binHash string) {
	var buf bytes.Buffer
	if err := render(&buf, errpage.Data{
		BrandCSS: brandCSS,
		ThemeJS:  themeScript,
		BinHash:  binHash,
	}); err != nil {
		log.Printf("render 404 %s: %v", r.URL.Path, err)
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusNotFound)
	w.Write(buf.Bytes())
}

// writeBinNotFound answers a GET for a missing eight-hex bin with the bin-not-found 404 page.
func (s *server) writeBinNotFound(w http.ResponseWriter, r *http.Request) {
	s.writeErrPage(w, r, errpage.RenderBinNotFound, "")
}

// writeBinContentNotFound answers a GET for a missing path inside an existing bin with the
// bin-content-not-found 404 page, linking back to /<hash>/.
func (s *server) writeBinContentNotFound(w http.ResponseWriter, r *http.Request, hash string) {
	s.writeErrPage(w, r, errpage.RenderBinContentNotFound, hash)
}

// writePageNotFound answers a GET for an unrecognized non-bin path with the page-not-found
// 404 page.
func (s *server) writePageNotFound(w http.ResponseWriter, r *http.Request) {
	s.writeErrPage(w, r, errpage.RenderPageNotFound, "")
}

// writeNotFoundForSegment picks the pretty 404 page a GET answers with, by what the segment
// could have been: an eight-hex segment names no bin, so bin not found; every other segment
// cannot even name a bin, so page not found.
func (s *server) writeNotFoundForSegment(w http.ResponseWriter, r *http.Request, seg string) {
	if binHashRE.MatchString(seg) {
		s.writeBinNotFound(w, r)
		return
	}
	s.writePageNotFound(w, r)
}

// binRoutes serves GET, HEAD, PUT and DELETE under one bin hash. PATCH retired here when the bin
// metadata endpoint moved to PATCH /api/bins/{hash}: a PATCH on a bin path is now the plain
// 405 every other unnamed method gets.
func (s *server) binRoutes(w http.ResponseWriter, r *http.Request, hash, sub string) {
	switch r.Method {
	case http.MethodGet, http.MethodHead:
		s.getFile(w, r, hash, sub)
	case http.MethodPut:
		s.putFile(w, r, hash, sub)
	case http.MethodDelete:
		s.deletePath(w, r, hash, sub)
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

// requireKey is the guard every key-checked request runs first: a blocked address is refused
// with 429 and a Retry-After — an attempt while blocked is itself a failure, so hammering
// walks the penalty up — and a wrong or missing key charges the lockout and answers 403. ok
// reports whether the request may proceed; when it is false the refusal is already written.
// Every route it guards answers JSON on success, so its refusals carry the JSON error envelope.
func (s *server) requireKey(w http.ResponseWriter, r *http.Request) bool {
	ip := clientIP(r, s.trustedProxies)
	if until, blocked := s.store.IsBlocked(ip, time.Now()); blocked {
		w.Header().Set("Retry-After", strconv.Itoa(int(time.Until(until).Seconds())))
		// An attempt while blocked is itself a failure, so hammering walks the penalty up.
		if _, err := s.store.RecordFailure(ip, time.Now()); err != nil {
			log.Printf("record auth failure for %s: %v", ip, err) // never fail the request over this
		}
		s.writeAPIError(w, http.StatusTooManyRequests, "too many bad API keys")
		return false
	}

	if subtle.ConstantTimeCompare([]byte(r.Header.Get(apiKeyHeader)), s.apiKey) != 1 {
		if _, err := s.store.RecordFailure(ip, time.Now()); err != nil {
			log.Printf("record auth failure for %s: %v", ip, err) // never fail the request over this
		}
		s.writeAPIError(w, http.StatusForbidden, "invalid API key")
		return false
	}
	return true
}

// getFile answers GET on a bin path: the bin base serves its stored index.html raw or the
// file listing; a trailing-slash path serves that subfolder's stored index.html raw (or falls
// through to 404 if none exists); a stored path under the bin serves its bytes, except a .md
// or .ansi file, which answers the branded preview shell (or its stored bytes on ?raw=1 or
// ?raw=true); an unslashed path that misses an exact file but matches a stored
// {dir}/index.html redirects 301 to the slashed canonical URL (after bin authorization); any
// other miss under a bin holding a root 404.html serves that page at 404, and anything else
// is the pretty bin-content-not-found page. Both GET and HEAD reach it: HEAD sets the same
// headers (including Content-Type and Content-Length) without writing the response body.
func (s *server) getFile(w http.ResponseWriter, r *http.Request, hash, sub string) {
	isHead := r.Method == http.MethodHead
	trailingSlash := false
	if sub != "" {
		candidate := sub
		if strings.HasSuffix(sub, "/") {
			if trimmed := strings.TrimSuffix(sub, "/"); trimmed != "" && trimmed != "." {
				candidate = trimmed
				trailingSlash = true
			}
		}
		var err error
		if sub, err = cleanPath(candidate); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
	}

	bin, ok, err := s.store.GetBin(hash)
	if err != nil {
		log.Printf("get bin %q: %v", hash, err)
		s.writeNotFoundForSegment(w, r, hash)
		return
	}
	if !ok {
		s.writeNotFoundForSegment(w, r, hash)
		return
	}
	if !s.binAuthorized(w, r, bin, false) {
		return
	}

	if sub == "" {
		// The bin's own words reach a reader through the listing body and the JSON inspect
		// answer; the old X-Bin-Title/X-Bin-Description response headers retired with the
		// header PATCH. A stored index.html is the page its author owns, served untouched.
		content, ok, err := s.store.GetFile(hash, "index.html")
		if err != nil {
			log.Printf("get index of bin %q: %v", hash, err)
			http.Error(w, "could not read bin", http.StatusInternalServerError)
			return
		}
		if ok {
			// shortcut: a stored index.html is served raw, so its author owns that page.
			writeHeadOrBody(w, isHead, "text/html; charset=utf-8", content)
			return
		}
		files, err := s.store.ListFiles(hash)
		if err != nil {
			log.Printf("list bin %q: %v", hash, err)
			http.Error(w, "could not list bin", http.StatusInternalServerError)
			return
		}
		renderListing(w, isHead, bin, files)
		return
	}

	if trailingSlash {
		indexPath := sub + "/index.html"
		content, ok, err := s.store.GetFile(hash, indexPath)
		if err != nil {
			log.Printf("get %q in bin %q: %v", indexPath, hash, err)
			http.Error(w, "could not read file", http.StatusInternalServerError)
			return
		}
		if !ok {
			s.serveBinNotFound(w, r, hash)
			return
		}
		writeHeadOrBody(w, isHead, "text/html; charset=utf-8", content)
		return
	}

	content, ok, err := s.store.GetFile(hash, sub)
	if err != nil {
		log.Printf("get %q in bin %q: %v", sub, hash, err)
		http.Error(w, "could not read file", http.StatusInternalServerError)
		return
	}
	if !ok {
		indexPath := sub + "/index.html"
		if _, hasIndex, err := s.store.GetFile(hash, indexPath); err != nil {
			log.Printf("get %q in bin %q: %v", indexPath, hash, err)
			http.Error(w, "could not read file", http.StatusInternalServerError)
			return
		} else if hasIndex {
			target := r.URL.EscapedPath() + "/"
			if r.URL.RawQuery != "" {
				target += "?" + r.URL.RawQuery
			}
			http.Redirect(w, r, target, http.StatusMovedPermanently)
			return
		}
		s.serveBinNotFound(w, r, hash)
		return
	}
	// A .md or .ansi file is a preview: rendered into the branded shell (no breadcrumb — a
	// bin page is not under the Documentation), with a Download link to the raw bytes and,
	// for markdown, a View Raw toggle that swaps the rendered view for the escaped source.
	// ?raw=1 or ?raw=true answers the stored bytes untouched instead — that link's target.
	// ?theme=false (case-insensitive) or ?theme=0 strips all Sandbin theme elements, styles,
	// scripts, wrappers, and buttons, returning only bare rendered HTML for direct iframe
	// embedding.
	// The GET-side check deliberately does not copy the PUT-side archive flag, which treats
	// a raw parameter present at all as its opt-out: ?raw, ?raw=0 and ?raw=false stay the
	// preview. shortcut: only these two extensions preview; a log-shaped .txt with escape
	// codes stays plain.
	if ext := strings.ToLower(path.Ext(sub)); ext == ".md" || ext == ".ansi" {
		name := path.Base(sub)
		if raw := r.URL.Query().Get("raw"); raw == "1" || strings.EqualFold(raw, "true") {
			// The stored bytes with an attachment disposition: a NUL-byte .ansi takes
			// contentType's octet-stream branch like every other NUL-carrying file does,
			// which is the special-casing kept.
			w.Header().Set("Content-Disposition", "attachment; filename*=UTF-8''"+url.PathEscape(name))
			writeHeadOrBody(w, isHead, contentType(sub, content), content)
			return
		}
		var innerHTML string
		if ext == ".md" {
			innerHTML = renderMarkdownPreview(content)
		} else {
			// The ansiToHTML pass already escapes the file's own HTML; only the shell is
			// new around it.
			innerHTML = ansiToHTML(string(content))
		}
		var rendered string
		if theme := r.URL.Query().Get("theme"); theme == "0" || strings.EqualFold(theme, "false") {
			style := ""
			if ext == ".ansi" {
				style = bareANSICSS
			}
			rendered = bareHTML(name, innerHTML, style)
		} else {
			var bodyHTML string
			if ext == ".md" {
				bodyHTML = "<div class=\"preview-bar\"><button type=\"button\" class=\"copy preview-toggle\" onclick=\"sandbinTogglePreview()\">View Raw</button><a class=\"copy\" href=\"?raw=1\" download>Download</a></div>\n" +
					"<div class=\"preview-rendered\">\n" + innerHTML + "</div>\n" +
					"<pre class=\"preview-raw\" hidden>" + html.EscapeString(string(content)) + "</pre>\n" +
					"<script>function sandbinTogglePreview(){var r=document.querySelector(\".preview-rendered\"),w=document.querySelector(\".preview-raw\"),b=document.querySelector(\".preview-toggle\");r.hidden=!r.hidden;w.hidden=!w.hidden;b.textContent=r.hidden?\"View Rendered\":\"View Raw\"}</script>\n"
			} else {
				bodyHTML = "<div class=\"preview-bar\"><a class=\"copy\" href=\"?raw=1\" download>Download</a></div>\n" +
					"<div class=\"preview-rendered\">\n" + innerHTML + "</div>\n"
			}
			rendered = docShell(name, bodyHTML, "")
		}
		writeHeadOrBody(w, isHead, "text/html; charset=utf-8", []byte(rendered))
		return
	}
	writeHeadOrBody(w, isHead, contentType(sub, content), content)
}

func writeHeadOrBody(w http.ResponseWriter, isHead bool, ct string, body []byte) {
	w.Header().Set("Content-Type", ct)
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	if isHead {
		return
	}
	w.Write(body)
}

// serveBinNotFound answers an unmatched GET under an existing bin: a bin whose files include a
// root 404.html answers with that page and keeps the status 404, which is how a single-page app
// serves its own routes out of a bin. Only the root file counts, mirroring the index.html check
// above, and otherwise the pretty bin-content-not-found page is served.
func (s *server) serveBinNotFound(w http.ResponseWriter, r *http.Request, hash string) {
	fallback, have, err := s.store.GetFile(hash, "404.html")
	if err != nil {
		log.Printf("get the fallback of bin %q: %v", hash, err)
		http.Error(w, "could not read file", http.StatusInternalServerError)
		return
	}
	if have {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Content-Length", strconv.Itoa(len(fallback)))
		w.WriteHeader(http.StatusNotFound)
		if r.Method != http.MethodHead {
			w.Write(fallback)
		}
		return
	}
	s.writeBinContentNotFound(w, r, hash)
}

func (s *server) putFile(w http.ResponseWriter, r *http.Request, hash, sub string) {
	if !s.requireKey(w, r) {
		return
	}

	if sub == "" {
		s.writeAPIError(w, http.StatusBadRequest, "empty path")
		return
	}
	sub, err := cleanPath(sub)
	if err != nil {
		s.writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}

	bin, ok, err := s.store.GetBin(hash)
	if err != nil {
		log.Printf("get bin %q: %v", hash, err)
		s.writeAPIError(w, http.StatusNotFound, "bin not found")
		return
	} else if !ok {
		s.writeAPIError(w, http.StatusNotFound, "bin not found")
		return
	}
	if !s.binAuthorized(w, r, bin, true) {
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)
	content, err := io.ReadAll(r.Body)
	if err != nil {
		var over *http.MaxBytesError
		if errors.As(err, &over) {
			s.writeAPIError(w, http.StatusRequestEntityTooLarge, "body over 100 MiB")
			return
		}
		s.writeAPIError(w, http.StatusBadRequest, "could not read body")
		return
	}

	// A raw query parameter present at all — bare, empty value, any value — is the
	// opt-out: store and serve the body raw, no inspection. Otherwise an archive
	// name plus archive magic is extracted.
	if _, keep := r.URL.Query()["raw"]; !keep {
		kind, err := detectArchive(sub, content)
		if err != nil {
			s.writeAPIError(w, http.StatusBadRequest, err.Error())
			return
		}
		if kind != archiveNone {
			s.putArchive(w, hash, sub, kind, content)
			return
		}
	}

	replaced, err := s.store.PutFile(hash, sub, content)
	if err != nil {
		log.Printf("put %q in bin %q: %v", sub, hash, err)
		s.writeAPIError(w, http.StatusInternalServerError, "could not store file")
		return
	}

	// The answer is the stored row, not a restatement of the request: GetFileMeta
	// reads back the path, size and updated_at the store wrote for the file.
	entry, ok, err := s.store.GetFileMeta(hash, sub)
	if err != nil || !ok {
		log.Printf("read back %q in bin %q: ok %v, err %v", sub, hash, ok, err)
		s.writeAPIError(w, http.StatusInternalServerError, "could not read file")
		return
	}

	// A new file answers 201 with Location naming its path; a replaced one is the plain 200.
	status := http.StatusOK
	if !replaced {
		w.Header().Set("Location", "/"+hash+"/"+sub)
		status = http.StatusCreated
	}
	if err := writeJSON(w, status, fileJSON{Status: "ok", Path: entry.Path, Size: entry.Size, UpdatedAt: entry.UpdatedAt}); err != nil {
		log.Printf("encode the entry %q in bin %q: %v", sub, hash, err)
		s.writeAPIError(w, http.StatusInternalServerError, "could not answer the upload")
	}
}

// archiveAnswer is the JSON a successful archive upload answers: its own status first, then
// the store's created and replaced counts for the extracted entries.
type archiveAnswer struct {
	Status   string `json:"status"`
	Created  int    `json:"created"`
	Replaced int    `json:"replaced"`
}

// putArchive answers an extraction upload: the entries land under the upload name's
// parent directory in one transaction, the archive name itself is not stored, and the
// answer is the store's counts — {"created":N,"replaced":M}, 201 when anything was
// created and 200 when everything was a replacement. X-Extracted-Count retires with
// the plain-text line answer: the count is the body now.
func (s *server) putArchive(w http.ResponseWriter, hash, sub string, kind archiveKind, body []byte) {
	files, err := extractArchive(kind, sub, body)
	if err != nil {
		if status := archiveErrStatus(err); status != http.StatusInternalServerError {
			s.writeAPIError(w, status, err.Error())
			return
		}
		log.Printf("extract %q in bin %q: %v", sub, hash, err)
		s.writeAPIError(w, http.StatusInternalServerError, "could not extract archive")
		return
	}

	created, replaced, err := s.store.PutFiles(hash, files)
	if err != nil {
		log.Printf("put %d extracted files in bin %q: %v", len(files), hash, err)
		s.writeAPIError(w, http.StatusInternalServerError, "could not store file")
		return
	}

	status := http.StatusOK
	if created >= 1 {
		status = http.StatusCreated
	}
	if err := writeJSON(w, status, archiveAnswer{Status: "ok", Created: created, Replaced: replaced}); err != nil {
		log.Printf("encode the counts of %q in bin %q: %v", sub, hash, err)
		s.writeAPIError(w, http.StatusInternalServerError, "could not answer the upload")
	}
}

// deleteBody is the DELETE answer: its own status first, then the bin-relative paths that
// were removed, a folder listing every file it took.
type deleteBody struct {
	Status  string   `json:"status"`
	Deleted []string `json:"deleted"`
}

// deletePath removes one file, or a whole folder when the path ends in a slash. Its guards
// are putFile's in the same order: the block check that charges, the key check that charges,
// the path shape, the bin lookup and its password, and only then the body a DELETE must not
// carry. The bin base names no path, so a DELETE there is method not allowed: a bin itself is
// never deleted.
func (s *server) deletePath(w http.ResponseWriter, r *http.Request, hash, sub string) {
	if !s.requireKey(w, r) {
		return
	}

	// The trailing slash is the folder marker, so it is trimmed here rather than left for
	// cleanPath, which keeps refusing it for every other method.
	folder := strings.HasSuffix(sub, "/")
	sub = strings.TrimSuffix(sub, "/")
	if sub == "" {
		s.writeAPIError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	sub, err := cleanPath(sub)
	if err != nil {
		s.writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}

	bin, ok, err := s.store.GetBin(hash)
	if err != nil {
		log.Printf("get bin %q: %v", hash, err)
		s.writeAPIError(w, http.StatusNotFound, "bin not found")
		return
	} else if !ok {
		s.writeAPIError(w, http.StatusNotFound, "bin not found")
		return
	}
	if !s.binAuthorized(w, r, bin, true) {
		return
	}

	// A DELETE carries nothing. The cap is here so a body sent along with one is refused
	// before it is read.
	r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)
	body, err := io.ReadAll(r.Body)
	if err != nil || len(body) > 0 {
		s.writeAPIError(w, http.StatusBadRequest, "delete takes no body")
		return
	}

	var deleted []string
	if folder {
		deleted, err = s.store.DeleteFolder(hash, sub)
	} else {
		var gone bool
		gone, err = s.store.DeleteFile(hash, sub)
		if gone {
			deleted = []string{sub}
		}
	}
	if err != nil {
		log.Printf("delete %q from bin %q: %v", sub, hash, err)
		s.writeAPIError(w, http.StatusInternalServerError, "could not delete file")
		return
	}
	if len(deleted) == 0 {
		// An unknown file and a folder nothing lives under are the same refusal.
		s.writeAPIError(w, http.StatusNotFound, "path not found")
		return
	}

	out, err := json.Marshal(deleteBody{Status: "ok", Deleted: deleted})
	if err != nil {
		log.Printf("encode the deleted paths of bin %q: %v", hash, err)
		s.writeAPIError(w, http.StatusInternalServerError, "could not answer the delete")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	w.Write(append(out, '\n'))
}

// checkBinText weighs a title or description against its byte cap and refuses the control
// characters a single line of metadata cannot hold, with the wording POST and PATCH answer
// a refusal in.
func checkBinText(name, raw string, maxBytes int) error {
	if len(raw) > maxBytes {
		return fmt.Errorf("%s over %d bytes", name, maxBytes)
	}
	for _, r := range raw {
		if r < 0x20 || r == 0x7f {
			return fmt.Errorf("%s may not contain control characters", name)
		}
	}
	return nil
}

// binAuthorized answers 401 itself when the bin has a password the request does
// not carry. bcrypt.CompareHashAndPassword is constant time on its own. envelope
// says which half of the surface this call belongs to: true answers the refusal in
// the JSON error envelope, false keeps the plain-text http.Error answer.
func (s *server) binAuthorized(w http.ResponseWriter, r *http.Request, bin Bin, envelope bool) bool {
	if bin.PasswordHash == "" {
		return true
	}
	// The user name is conventionally the bin hash, but any name works.
	_, password, ok := r.BasicAuth()
	// bcrypt silently compares only the first 72 bytes, so a longer candidate
	// could match a shorter stored password: it is refused without comparing.
	if ok && len(password) <= 72 &&
		bcrypt.CompareHashAndPassword([]byte(bin.PasswordHash), []byte(password)) == nil {
		return true
	}
	// The challenge header is set the same way whichever half answers.
	w.Header().Set("WWW-Authenticate", `Basic realm="sandbin"`)
	if envelope {
		s.writeAPIError(w, http.StatusUnauthorized, "bin password required")
	} else {
		http.Error(w, "bin password required", http.StatusUnauthorized)
	}
	return false
}

// The embedded skill and installer are text/templates; parsing them once at startup
// means a broken template stops the whole server instead of one request.
var (
	skillTemplate   = template.Must(template.New("skill").Parse(sandbin.PreviewSkillMD))
	installTemplate = template.Must(template.New("install").Parse(sandbin.InstallScript))
)

// skillData is what both templates receive: the one address the request arrived at,
// and the client version the installer pins. SKILL.md references no ClientVersion
// token, so its rendered bytes are exactly what they were before the field existed.
type skillData struct {
	Base          string
	ClientVersion string
}

// installPin is the client version the served installer names: the tag this binary was
// released from when it is a plain semantic version — the shape scripts/release.sh writes
// and the only shape a public go install @tag can fetch — and the literal latest
// otherwise. It reads only the embedded tag: an injected Value or a dev (hash) build
// stamp is a build state, not a publishable tag, so it must never end up in an install
// command. Deterministic per binary, like every other startup constant.
func installPin() string {
	if tag := version.SemverTag(version.EmbeddedTag()); tag != "" {
		return tag
	}
	return "latest"
}

// frontHostRE bounds any host the page may echo: a plain hostname, a bracketed IPv6 or
// either with a port — nothing that could turn a snippet into other shell text.
var frontHostRE = regexp.MustCompile(`^([A-Za-z0-9][A-Za-z0-9.\-]*|\[[0-9A-Fa-f:.]+\])(:[0-9]+)?$`)

// renderFrontPage writes the branded page the root answers with on GET: the wordmark inline,
// the icon nav, the copy set, the harness combobox fed by a JSON data island, and the command
// widget with its inner copy icon and Copied flash. It says nothing about any bin, address or
// key; only the base URL those commands name is dynamic — see frontBase. The page itself is the
// embedded template of internal/frontpage: this handler only supplies its values, the version
// line included, and its Execute failure path is the one the skill routes already use.
func (s *server) renderFrontPage(w http.ResponseWriter, r *http.Request) {
	var buf bytes.Buffer
	if err := frontpage.Render(&buf, frontpage.Data{
		Base:      s.frontBase(r),
		Logo:      sandbin.LogoSVG,
		BrandCSS:  brandCSS,
		ThemeJS:   themeScript,
		Version:   version.String(),
		Harnesses: frontpage.DefaultHarnesses(),
	}); err != nil {
		log.Printf("render %s: %v", r.URL.Path, err)
		http.Error(w, "render failed", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Write(buf.Bytes())
}

// frontBase is the example prefix implied by the visitor's own request: the Host they
// reached — or the X-Forwarded-Host of a proxy the server already trusts, same socket
// rule as X-Forwarded-For — and https only for a TLS socket or a trusted proxy saying
// X-Forwarded-Proto: https, since a proxy hop to this server is plain HTTP. A Host
// header is attacker-supplied text landing in a snippet meant to be pasted into a
// shell, so it must pass frontHostRE whole; anything odd falls back to the placeholder.
func (s *server) frontBase(r *http.Request) string {
	socket, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		socket = r.RemoteAddr
	}
	trusted := isLocalAddr(socket) || s.trustedProxies.containsHost(socket)

	host := r.Host
	if trusted {
		if xfh := r.Header.Get("X-Forwarded-Host"); xfh != "" {
			entries := strings.Split(xfh, ",")
			// The rightmost entry is the nearest proxy's, as in clientIP.
			host = strings.TrimSpace(entries[len(entries)-1])
		}
	}
	if !frontHostRE.MatchString(host) {
		return "https://this.host"
	}
	if r.TLS != nil || (trusted && r.Header.Get("X-Forwarded-Proto") == "https") {
		return "https://" + host
	}
	return "http://" + host
}

// renderListing writes the directory listing the bin base answers with when the bin holds no
// index.html. Its shape is the old one: doctype, charset, the bin path as title and heading,
// then the files. A bin that says what it holds gains one styled paragraph above the list,
// and a bin with nothing to say is written byte for byte as it always was.
func renderListing(w http.ResponseWriter, isHead bool, bin Bin, files []FileEntry) {
	b := new(strings.Builder)
	b.WriteString("<!doctype html>\n<meta charset=\"utf-8\">\n")
	b.WriteString("<title>/" + bin.Hash + "/</title>\n")
	b.WriteString("<h1>/" + bin.Hash + "/</h1>\n")
	if meta := listingMetaLine(bin); meta != "" {
		b.WriteString("<style>.bin-meta{color:#555;margin:0 0 1em}</style>\n")
		b.WriteString("<p class=\"bin-meta\">" + meta + "</p>\n")
	}
	if len(files) == 0 {
		b.WriteString("<p>empty bin</p>\n")
	} else {
		b.WriteString("<ul>\n")
		for _, f := range files {
			b.WriteString(fmt.Sprintf("<li><a href=\"./%s\">%s</a> (%d bytes, updated %s)</li>\n",
				html.EscapeString(f.Path), html.EscapeString(f.Path), f.Size, html.EscapeString(f.UpdatedAt)))
		}
		b.WriteString("</ul>\n")
	}

	writeHeadOrBody(w, isHead, "text/html; charset=utf-8", []byte(b.String()))
}

// listingMetaLine renders the title and description as the one line of already-escaped HTML a
// directory listing carries them in, or the empty string when the bin has neither.
func listingMetaLine(bin Bin) string {
	title := html.EscapeString(bin.Title)
	desc := html.EscapeString(bin.Description)
	switch {
	case title != "" && desc != "":
		return "<strong>" + title + "</strong><br>" + desc
	case title != "":
		return "<strong>" + title + "</strong>"
	default:
		return desc
	}
}

// cleanPath validates a client-supplied sub path before any SQL runs and returns
// its canonical form.
func cleanPath(raw string) (string, error) {
	if len(raw) > maxPathLen {
		return "", errors.New("path too long")
	}
	if strings.ContainsRune(raw, '\\') {
		return "", errors.New("path may not contain backslashes")
	}
	for _, r := range raw {
		if r < 0x20 || r == 0x7f {
			return "", errors.New("path may not contain control characters")
		}
	}
	if strings.HasPrefix(raw, "/") {
		return "", errors.New("path must be relative")
	}
	cleaned := path.Clean(raw)
	if cleaned != raw {
		return "", errors.New("path must not contain ., .., // or a trailing slash")
	}
	segs := strings.Split(cleaned, "/")
	if len(segs) > maxPathSegs {
		return "", errors.New("path has too many segments")
	}
	// path.Clean leaves a leading ".." alone, so it needs its own check.
	for _, seg := range segs {
		if seg == ".." {
			return "", errors.New("path must not escape the bin")
		}
	}
	return cleaned, nil
}

func contentType(subPath string, content []byte) string {
	ext := strings.ToLower(path.Ext(subPath))
	switch ext {
	case ".md":
		// Keep raw markdown (?raw=1) as plain text regardless of OS MIME tables
		// that map .md to text/markdown.
		return "text/plain; charset=utf-8"
	case ".ansi":
		// Raw ANSI (?raw=1) skips MIME lookup and uses the NUL-byte fallback below.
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
