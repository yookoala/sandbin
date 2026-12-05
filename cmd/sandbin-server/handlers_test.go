package main

import (
	"bytes"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"text/template"
	"time"

	"github.com/yookoala/sandbin"
	"github.com/yookoala/sandbin/internal/errpage"
	"github.com/yookoala/sandbin/internal/version"
)

func newTestServer(t *testing.T, apiKey string) *server {
	t.Helper()
	store, err := openStore(filepath.Join(t.TempDir(), "sandbin.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { store.Close() })
	return &server{store: store, apiKey: []byte(apiKey)}
}

// createTestBin POSTs a new bin to /api/bins and returns its "/abc1234/" path.
func createTestBin(t *testing.T, h http.Handler, apiKey string) string {
	t.Helper()
	return createdBinPath(t, postAPIBins(t, h, "", apiKey, ""))
}

// createTestBinWithPassword POSTs a password protected bin and returns its path.
func createTestBinWithPassword(t *testing.T, h http.Handler, password string) string {
	t.Helper()
	body := createBodyJSON(t, "", "", password)
	return createdBinPath(t, postAPIBins(t, h, "", "test-key", body))
}

// createTestBinWithMetadata POSTs a bin carrying the two metadata fields and returns its
// "/abc1234/" path. An empty argument sends no field at all, which is a bin without metadata.
func createTestBinWithMetadata(t *testing.T, h http.Handler, apiKey, title, description string) string {
	t.Helper()
	body := createBodyJSON(t, title, description, "")
	return createdBinPath(t, postAPIBins(t, h, "", apiKey, body))
}

// createdBinPath reads a POST /api/bins answer and returns the bin path its url names.
func createdBinPath(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST /api/bins = %d, want %d; body %q", rec.Code, http.StatusCreated, rec.Body.String())
	}
	url := createdBin(t, rec).URL
	if !regexp.MustCompile(`^/[0-9a-f]{8}/$`).MatchString(url) {
		t.Fatalf("POST /api/bins body %q names no bin path", rec.Body.String())
	}
	return url
}

// createBodyJSON is the body a create carries: only the fields the caller named are in it, so
// an empty argument stays an absent field, and every value travels JSON-escaped.
func createBodyJSON(t *testing.T, title, description, password string) string {
	t.Helper()
	raw, err := json.Marshal(struct {
		Title       string `json:"title,omitempty"`
		Description string `json:"description,omitempty"`
		Password    string `json:"password,omitempty"`
	}{title, description, password})
	if err != nil {
		t.Fatalf("marshal the create body: %v", err)
	}
	return string(raw)
}

// put writes a file with the API key and returns the recorder.
func put(t *testing.T, h http.Handler, path, apiKey, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPut, path, strings.NewReader(body))
	req.Header.Set("X-API-Key", apiKey)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

// putEntry reads the JSON entry a successful single-file PUT answers: the pinned
// {"status","path","size","updated_at"} spelling of the top-level answer — status:ok first,
// then the row the store read back for the file just written — under the application/json
// Content-Type every JSON success carries.
func putEntry(t *testing.T, rec *httptest.ResponseRecorder) fileJSON {
	t.Helper()
	if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
		t.Errorf("PUT Content-Type = %q, want application/json", ct)
	}
	var keys map[string]json.RawMessage
	if err := json.Unmarshal(rec.Body.Bytes(), &keys); err != nil {
		t.Fatalf("PUT body %q is not a JSON object: %v", rec.Body.String(), err)
	}
	if len(keys) != 4 || keys["status"] == nil || keys["path"] == nil || keys["size"] == nil || keys["updated_at"] == nil {
		t.Fatalf("PUT body %q is not the pinned {status,path,size,updated_at} entry", rec.Body.String())
	}
	if string(keys["status"]) != `"ok"` {
		t.Fatalf("PUT status = %s, want \"ok\"", keys["status"])
	}
	var entry fileJSON
	if err := json.Unmarshal(rec.Body.Bytes(), &entry); err != nil {
		t.Fatalf("PUT body %q is not the JSON entry: %v", rec.Body.String(), err)
	}
	return entry
}

func get(t *testing.T, h http.Handler, path string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

// TestAPIHealthRouteRoundTrip is the container probe's route re-pointed from /healthz: it
// answers without any key, on GET and HEAD, answers 405 to every other method, and the
// /api branch must not shadow a real bin: a full round trip still works.
func TestAPIHealthRouteRoundTrip(t *testing.T) {
	h := newTestServer(t, "test-key")

	// No API key is sent: /api/health must answer anyway.
	rec := get(t, h, "/api/health")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/health = %d, want %d; body %q", rec.Code, http.StatusOK, rec.Body.String())
	}
	if got := rec.Body.String(); got != "{\"status\":\"ok\"}\n" {
		t.Errorf("GET /api/health body = %q, want %q", got, "{\"status\":\"ok\"}\n")
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
		t.Errorf("Content-Type = %q, want application/json", ct)
	}

	req := httptest.NewRequest(http.MethodHead, "/api/health", nil)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Errorf("HEAD /api/health = %d, want %d", rec.Code, http.StatusOK)
	}

	req = httptest.NewRequest(http.MethodPost, "/api/health", nil)
	req.Header.Set("X-API-Key", "test-key")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST /api/health = %d, want %d", rec.Code, http.StatusMethodNotAllowed)
	}

	// The branch must not shadow a real bin: a full round trip still works.
	base := createTestBin(t, h, "test-key")
	if rec := put(t, h, base+"page.html", "test-key", "<h1>Hello</h1>"); rec.Code != http.StatusCreated {
		t.Fatalf("PUT after the /api branch = %d, want %d; body %q", rec.Code, http.StatusCreated, rec.Body.String())
	}
	if rec := get(t, h, base+"page.html"); rec.Code != http.StatusOK || rec.Body.String() != "<h1>Hello</h1>" {
		t.Errorf("GET after the /api branch = %d, body %q", rec.Code, rec.Body.String())
	}
}

func TestRobotsTxt(t *testing.T) {
	h := newTestServer(t, "test-key")

	// No API key is sent: /robots.txt must answer anyway, since a crawler has none.
	rec := get(t, h, "/robots.txt")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /robots.txt = %d, want %d; body %q", rec.Code, http.StatusOK, rec.Body.String())
	}
	const wantBody = "User-agent: *\nDisallow: /\n"
	if got := rec.Body.String(); got != wantBody {
		t.Errorf("GET /robots.txt body = %q, want %q", got, wantBody)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "text/plain; charset=utf-8" {
		t.Errorf("Content-Type = %q, want text/plain; charset=utf-8", ct)
	}

	req := httptest.NewRequest(http.MethodHead, "/robots.txt", nil)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Errorf("HEAD /robots.txt = %d, want %d", rec.Code, http.StatusOK)
	}

	req = httptest.NewRequest(http.MethodPost, "/robots.txt", nil)
	req.Header.Set("X-API-Key", "test-key")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST /robots.txt = %d, want %d", rec.Code, http.StatusMethodNotAllowed)
	}
	if body := rec.Body.String(); body != "method not allowed\n" {
		t.Errorf("POST /robots.txt body = %q, want the wording every method refusal uses", body)
	}

	// The branch is an exact path: near misses keep the plain 404 bin fallback.
	for _, near := range []string{"/robotx.txt", "/robots.txtx", "/robots.txt/"} {
		if rec := get(t, h, near); rec.Code != http.StatusNotFound {
			t.Errorf("GET %s = %d, want %d; body %q", near, rec.Code, http.StatusNotFound, rec.Body.String())
		}
	}

	// A crawler with a wrong key charges nothing: no ip_blocks row appears.
	for range 3 {
		if rec := getFrom(t, h, "198.51.100.7:1234", "/robots.txt", "wrong"); rec.Code != http.StatusOK {
			t.Errorf("GET /robots.txt with a wrong key = %d, want %d", rec.Code, http.StatusOK)
		}
	}
	var rows int
	if err := h.store.db.QueryRow(`SELECT COUNT(*) FROM ip_blocks`).Scan(&rows); err != nil {
		t.Fatalf("count ip_blocks rows: %v", err)
	}
	if rows != 0 {
		t.Errorf("ip_blocks rows after wrong-key robots GETs = %d, want 0", rows)
	}

	// The branch must not shadow a real bin: a full round trip still works,
	// and a bin may hold a file of the very same name, which serves its own bytes.
	base := createTestBin(t, h, "test-key")
	if rec := put(t, h, base+"page.html", "test-key", "<h1>Hello</h1>"); rec.Code != http.StatusCreated {
		t.Fatalf("PUT after the robots.txt branch = %d, want %d; body %q", rec.Code, http.StatusCreated, rec.Body.String())
	}
	if rec := get(t, h, base+"page.html"); rec.Code != http.StatusOK || rec.Body.String() != "<h1>Hello</h1>" {
		t.Errorf("GET after the robots.txt branch = %d, body %q", rec.Code, rec.Body.String())
	}
	if rec := put(t, h, base+"robots.txt", "test-key", "my own robots"); rec.Code != http.StatusCreated {
		t.Fatalf("PUT robots.txt under a bin = %d, want %d; body %q", rec.Code, http.StatusCreated, rec.Body.String())
	}
	if rec := get(t, h, base+"robots.txt"); rec.Code != http.StatusOK || rec.Body.String() != "my own robots" {
		t.Errorf("GET bin robots.txt = %d, body %q, want the uploaded bytes", rec.Code, rec.Body.String())
	}
	if rec := get(t, h, "/robots.txt"); rec.Code != http.StatusOK || rec.Body.String() != wantBody {
		t.Errorf("GET /robots.txt after the bin round trip = %d, body %q, want the embedded file", rec.Code, rec.Body.String())
	}
}

func TestFaviconRoute(t *testing.T) {
	h := newTestServer(t, "test-key")

	raw, err := os.ReadFile(filepath.Join("..", "..", "docs", "assets", "sandbin-favicon.svg"))
	if err != nil {
		t.Fatalf("read repo favicon: %v", err)
	}
	if sandbin.FaviconSVG != string(raw) {
		t.Error("sandbin.FaviconSVG is not byte-equal to docs/assets/sandbin-favicon.svg")
	}

	rec := get(t, h, "/favicon.svg")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /favicon.svg = %d, want %d; body %q", rec.Code, http.StatusOK, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); ct != "image/svg+xml" {
		t.Errorf("Content-Type = %q, want image/svg+xml", ct)
	}
	body := rec.Body.String()
	if body != string(raw) {
		t.Errorf("GET /favicon.svg is not byte-equal to docs/assets/sandbin-favicon.svg")
	}
	for _, want := range []string{
		`viewBox="216 220 558 558"`,
		".brand-purple { fill: var(--sandbin-purple, #4E1680); }",
		".brand-amber { fill: var(--sandbin-amber, #EA9B25); }",
		"@media (prefers-color-scheme: dark)",
		"#E2C2FF",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("favicon SVG missing %q", want)
		}
	}
	if strings.Contains(body, "brand-wordmark") {
		t.Error("favicon SVG should not include #brand-wordmark text paths")
	}

	req := httptest.NewRequest(http.MethodHead, "/favicon.svg", nil)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Errorf("HEAD /favicon.svg = %d, want %d", rec.Code, http.StatusOK)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "image/svg+xml" {
		t.Errorf("HEAD /favicon.svg Content-Type = %q, want image/svg+xml", ct)
	}

	for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodDelete, http.MethodPatch, http.MethodOptions} {
		req := httptest.NewRequest(method, "/favicon.svg", nil)
		req.Header.Set("X-API-Key", "test-key")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusMethodNotAllowed {
			t.Errorf("%s /favicon.svg = %d, want %d", method, rec.Code, http.StatusMethodNotAllowed)
		}
	}

	// Wrong-key requests to /favicon.svg never charge the lockout table.
	for range 3 {
		if rec := getFrom(t, h, "198.51.100.8:1234", "/favicon.svg", "wrong"); rec.Code != http.StatusOK {
			t.Errorf("GET /favicon.svg with wrong key = %d, want %d", rec.Code, http.StatusOK)
		}
	}
	var rows int
	if err := h.store.db.QueryRow(`SELECT COUNT(*) FROM ip_blocks`).Scan(&rows); err != nil {
		t.Fatalf("count ip_blocks rows: %v", err)
	}
	if rows != 0 {
		t.Errorf("ip_blocks rows after wrong-key favicon GETs = %d, want 0", rows)
	}

	// A bin may still store and serve its own favicon.svg untouched.
	base := createTestBin(t, h, "test-key")
	const binFavicon = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 8 8"><circle cx="4" cy="4" r="3"/></svg>`
	if rec := put(t, h, base+"favicon.svg", "test-key", binFavicon); rec.Code != http.StatusCreated {
		t.Fatalf("PUT bin favicon.svg = %d; body %q", rec.Code, rec.Body.String())
	}
	if rec := get(t, h, base+"favicon.svg"); rec.Code != http.StatusOK || rec.Body.String() != binFavicon {
		t.Errorf("GET bin favicon.svg = %d %q, want %q", rec.Code, rec.Body.String(), binFavicon)
	}
}

func TestFrontPageAtRoot(t *testing.T) {
	h := newTestServer(t, "test-key")

	// GET / answers the branded page without any key or charging.
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET / = %d, want %d", rec.Code, http.StatusOK)
	}
	if got := rec.Header().Get("Content-Type"); got != "text/html; charset=utf-8" {
		t.Errorf("GET / Content-Type = %q, want %q", got, "text/html; charset=utf-8")
	}
	body := rec.Body.String()
	// The request is a plain loopback GET with Host example.com, so its own address is
	// what the examples echo.
	for _, want := range []string{
		"<title>This is a Sandbin instance</title>",
		`<link rel="icon" type="image/svg+xml" href="/favicon.svg">`,
		"<h1 id=\"this-is-a-sandbin-instance\">This is a Sandbin instance</h1>",
		"A small preview service for AI agents to show you HTML+JS+CSS interactive",
		"preview / presentation or ANSI design mock up.</p>",
		"Learn more about Sandbin on <a href=\"https://github.com/yookoala/sandbin\">GitHub</a>",
		"<svg xmlns=\"http://www.w3.org/2000/svg\"",
		sandbin.LogoSVG,
		"var(--sandbin-purple, #4E1680)",
		"<h2 id=\"tell-your-agent-to-use-this\">Tell Your Agent to use This</h2>",
		"<p>Tell me what harness you are using:</p>",
		"<p>Run this command in your terminal:</p>",
		// The harness table rides the JSON data island the picker script parses: the eight
		// labels, each naming that harness's own skills folder as a quoted $HOME path.
		"<script id=\"harness-data\" type=\"application/json\">",
		"\"label\":\"a generic harness\"",
		"\"label\":\"OpenCode\"",
		"\"label\":\"Claude Code\"",
		"\"label\":\"Codex\"",
		"\"label\":\"Cursor\"",
		"\"label\":\"Copilot\"",
		"\"label\":\"Gemini CLI\"",
		"\"label\":\"Windsurf\"",
		"curl -fsSL http://example.com/skills/sandbin-preview/install.sh | bash",
		"curl -fsSL http://example.com/skills/sandbin-preview/install.sh | bash -s -- --dest \\\"$HOME/.claude/skills\\\"",
		"curl -fsSL http://example.com/skills/sandbin-preview/install.sh | bash -s -- --dest \\\"$HOME/.codeium/windsurf/skills\\\"",
		// The command widget the page opens on: the generic row's command as the readonly
		// input's value, the inner copy icon button, the Copied flash, and the install-path
		// box naming the generic row's folder.
		"value=\"curl -fsSL http://example.com/skills/sandbin-preview/install.sh | bash\"",
		"class=\"cmd-input\"",
		"class=\"cmd-copy\"",
		"class=\"cmd-flash\"",
		">Copied</span>",
		"<p>Skill will be installed to:</p>",
		"<input class=\"cmd-input path-input\" id=\"cmd-path\" type=\"text\" readonly spellcheck=\"false\" autocomplete=\"off\" aria-label=\"Skill install path\" value=\"$HOME/.agents/skills/sandbin-preview\">",
		"<p>Then tell your agent to use the skill <code>sandbin-preview</code> to show you HTML / ANSI preview here.</p>",
		// The combobox markup and its picker.
		"<nav class=\"icon-nav\">",
		"<a class=\"icon-link\" href=\"/docs\"",
		"aria-label=\"Documentation\"",
		"aria-label=\"Source on GitHub\"",
		// The dark theme: the toggle button in the footer and the head script that defines its
		// function; the single inline SVG logo adapts through CSS variables.
		"class=\"icon-link theme-toggle\"",
		"function sandbinToggleTheme() {",
		"role=\"combobox\"",
		"role=\"listbox\"",
		"JSON.parse(document.getElementById(\"harness-data\").textContent)",
		"function sandbinHarnessOrder(q) {",
		"navigator.clipboard",
		"document.execCommand(\"copy\")",
		"href=\"https://github.com/yookoala/sandbin\"",
		// The page fills the viewport and ends with the powered-by footer; only the prefix
		// is pinned — the version value belongs to the build.
		"<main>",
		"Powered by Sandbin | version:",
		// The nav GitHub door: the repo root opened in a new tab. The tagline link above
		// stays same-tab.
		"<a class=\"icon-link\" href=\"https://github.com/yookoala/sandbin\" target=\"_blank\" rel=\"noopener\"",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("front page missing %q in:\n%s", want, body)
		}
	}
	// What the page no longer carries: the retitled tagline sentence and the old "Skill
	// Install Path:" line joined the bin semantics and the privacy paragraph — those are the
	// hosted API docs' business; the tab row, its script and their prose are replaced by the
	// combobox and the data island; the hosted-docs links and the usage-docs tree link left
	// with the tab-era layout; the logo stays inlined markup rather than an <img> reference.
	for _, gone := range []string{
		"A PUT/GET preview server for CLI agents",
		"<p>Skill Install Path:</p>",
		"A bin is a collection of files under a random eight-hex path",
		"curl -X POST -H \"X-API-Key: your-key\" http://example.com/",
		"open http://example.com/abc1234/",
		"Bins are private in the ordinary way",
		"initializes the current directory by asking a single question, the API key",
		"hand the installer a destination",
		"<img",
		"<script src=",
		"class=\"tab\"",
		"aria-pressed",
		"cmd-body",
		">Agents</button>",
		"sandbinSelectTab",
		"The first tab is the shared folder",
		"the usage docs on GitHub",
		"<h2 id=\"the-hosted-docs\">The hosted docs",
		"href=\"/docs/sandbin.html\"",
		"href=\"/docs/sandbin-client.html\"",
		"logo-dark",
		sandbin.LogoDarkSVG,
	} {
		if strings.Contains(body, gone) {
			t.Errorf("front page still carries %q in:\n%s", gone, body)
		}
	}

	// The front page branch must not shadow the create route or the old refusals.
	if base := createTestBin(t, h, "test-key"); base == "" {
		t.Fatal("POST /api/bins stopped creating a bin")
	}
	for _, method := range []string{http.MethodPut, http.MethodDelete, http.MethodPatch, http.MethodHead, http.MethodOptions} {
		req := httptest.NewRequest(method, "/", nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusMethodNotAllowed {
			t.Errorf("%s / = %d, want %d", method, rec.Code, http.StatusMethodNotAllowed)
		}
	}
}

func TestFrontPageEchoesTheVisitorsAddress(t *testing.T) {
	h := newTestServer(t, "test-key")
	cases := []struct {
		name       string
		host       string
		forwarded  string // X-Forwarded-Host
		proto      string // X-Forwarded-Proto
		remoteAddr string
		tls        bool
		want       string
	}{
		{"plain loopback", "example.com", "", "", "127.0.0.1:1234", false, "http://example.com"},
		{"tls socket", "bin.example.org", "", "", "127.0.0.1:1234", true, "https://bin.example.org"},
		{"loopback proxy https", "localhost:8080", "behind.example.org", "https", "127.0.0.1:1234", false, "https://behind.example.org"},
		{"proxy proto only", "bin.example.org", "", "https", "127.0.0.1:1234", false, "https://bin.example.org"},
		{"port survives", "bin.example.org:8443", "", "", "127.0.0.1:1234", false, "http://bin.example.org:8443"},
		{"ipv6 socket", "[::1]:8080", "", "", "[::1]:5", false, "http://[::1]:8080"},
		// Headers from a socket no proxy is trusted to be cannot dress up the page.
		{"untrusted socket ignores headers", "direct.example.org", "evil.example.org", "https", "203.0.113.7:9", false, "http://direct.example.org"},
		{"hostile host falls back", "bad host<!<script>", "", "", "127.0.0.1:1234", false, "https://this.host"},
		{"host with a path falls back", "evil.example.org/x", "", "", "127.0.0.1:1234", false, "https://this.host"},
		{"empty host falls back", "", "", "", "127.0.0.1:1234", false, "https://this.host"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/", nil)
			req.Host = c.host
			req.RemoteAddr = c.remoteAddr
			if c.tls {
				req.TLS = &tls.ConnectionState{}
			}
			if c.forwarded != "" {
				req.Header.Set("X-Forwarded-Host", c.forwarded)
			}
			if c.proto != "" {
				req.Header.Set("X-Forwarded-Proto", c.proto)
			}
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("GET / = %d, want %d", rec.Code, http.StatusOK)
			}
			body := rec.Body.String()
			// The visitor's address now reaches the page through the JSON data island: pin it
			// inside the island itself, not just somewhere on the page.
			const islandOpen = "<script id=\"harness-data\" type=\"application/json\">"
			if strings.Count(body, islandOpen) != 1 {
				t.Fatalf("front page carries %d harness data islands, want 1 in:\n%s", strings.Count(body, islandOpen), body)
			}
			islandStart := strings.Index(body, islandOpen) + len(islandOpen)
			islandEnd := strings.Index(body[islandStart:], "</script>")
			if islandEnd < 0 {
				t.Fatal("the harness data island is never closed")
			}
			island := body[islandStart : islandStart+islandEnd]
			for _, want := range []string{c.want + "/skills/sandbin-preview/install.sh"} {
				if !strings.Contains(island, want) {
					t.Errorf("the data island misses %q in:\n%s", want, island)
				}
			}
			// The install line is the page's only templated command: a Host the page may echo
			// leaves no placeholder behind, and an odd one falls back to it whole.
			if c.want == "https://this.host" {
				if !strings.Contains(body, "curl -fsSL https://this.host/skills/sandbin-preview/install.sh | bash") {
					t.Errorf("front page does not fall back to the placeholder in:\n%s", body)
				}
				// A Host that is not a plain address never reaches the page as its own text,
				// and its markup can never appear raw anywhere on it.
				if c.host != "" && strings.Contains(body, c.host) {
					t.Errorf("front page echoes the rejected host %q in:\n%s", c.host, body)
				}
			} else if strings.Contains(body, "this.host") {
				t.Errorf("front page still carries the placeholder for host %q in:\n%s", c.host, body)
			}
		})
	}
}

// TestInstallPinIsTheEmbeddedTagDecision pins installPin() to the one decision in
// internal/version: SemverTag(EmbeddedTag()) when it is non-empty, the literal latest
// otherwise. The pin is built only from the embedded tag, so an injected Value or a
// dev-format stamp can never reach a served install command.
func TestInstallPinIsTheEmbeddedTagDecision(t *testing.T) {
	want := version.SemverTag(version.EmbeddedTag())
	if want == "" {
		want = "latest"
	}
	if got := installPin(); got != want {
		t.Errorf("installPin() = %q, want %q", got, want)
	}
	if tag := version.EmbeddedTag(); version.SemverTag(tag) != "" && installPin() != tag {
		t.Errorf("installPin() = %q, want the plain semver embedded tag %q verbatim", installPin(), tag)
	}
}

func TestInstallScriptRoute(t *testing.T) {
	h := newTestServer(t, "test-key")

	// GET serves the script with the visitor's own base embedded; no template token
	// may survive into the response.
	req := httptest.NewRequest(http.MethodGet, "/skills/sandbin-preview/install.sh", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET install.sh = %d, want %d", rec.Code, http.StatusOK)
	}
	if got := rec.Header().Get("Content-Type"); got != "text/plain; charset=utf-8" {
		t.Errorf("install.sh Content-Type = %q, want %q", got, "text/plain; charset=utf-8")
	}
	body := rec.Body.String()
	if strings.Contains(body, "{{") || strings.Contains(body, "__SANDBIN_BASE__") {
		t.Errorf("install.sh still carries a template token:\n%s", body)
	}
	if !strings.Contains(body, `BASE="http://example.com"`) {
		t.Errorf("install.sh missing the visitor's base in:\n%s", body)
	}
	if !strings.Contains(body, `init --url "$BASE" </dev/tty`) {
		t.Errorf("install.sh missing the init step in:\n%s", body)
	}
	for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodDelete, http.MethodHead, http.MethodOptions} {
		req := httptest.NewRequest(method, "/skills/sandbin-preview/install.sh", nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusMethodNotAllowed {
			t.Errorf("%s install.sh = %d, want %d", method, rec.Code, http.StatusMethodNotAllowed)
		}
	}
}

func TestInstallScriptBaseFollowsTheVisitor(t *testing.T) {
	h := newTestServer(t, "test-key")
	cases := []struct {
		name       string
		host       string
		forwarded  string
		proto      string
		remoteAddr string
		tls        bool
		want       string
	}{
		{"tls socket", "bin.example.org", "", "", "127.0.0.1:1234", true, "https://bin.example.org"},
		{"loopback proxy", "localhost:8080", "behind.example.org", "https", "127.0.0.1:1234", false, "https://behind.example.org"},
		{"hostile forwarded host falls back", "direct.example.org", "evil.example.org/x", "https", "127.0.0.1:1234", false, "https://this.host"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/skills/sandbin-preview/install.sh", nil)
			req.Host = c.host
			req.RemoteAddr = c.remoteAddr
			if c.tls {
				req.TLS = &tls.ConnectionState{}
			}
			if c.forwarded != "" {
				req.Header.Set("X-Forwarded-Host", c.forwarded)
			}
			if c.proto != "" {
				req.Header.Set("X-Forwarded-Proto", c.proto)
			}
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("GET install.sh = %d, want %d", rec.Code, http.StatusOK)
			}
			if want := `BASE="` + c.want + `"`; !strings.Contains(rec.Body.String(), want) {
				t.Errorf("install.sh missing %q in:\n%s", want, rec.Body.String())
			}
		})
	}
}

// TestInstallScriptCarriesTheServerPin is the point of plan 0019: the go install
// command line in the served install.sh carries exactly "@" plus the server's own
// pin — the embedded release tag when it is a plain semantic version, latest
// otherwise — computed from the same embedded source the server reads.
func TestInstallScriptCarriesTheServerPin(t *testing.T) {
	h := newTestServer(t, "test-key")
	req := httptest.NewRequest(http.MethodGet, "/skills/sandbin-preview/install.sh", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET install.sh = %d, want %d", rec.Code, http.StatusOK)
	}
	wantLine := fmt.Sprintf(`if GOBIN="$DEST/sandbin-preview" go install github.com/yookoala/sandbin/cmd/sandbin@%s; then`, installPin())
	hits := 0
	for _, line := range strings.Split(rec.Body.String(), "\n") {
		if strings.Contains(line, "cmd/sandbin@") {
			hits++
			if got := strings.TrimSpace(line); got != wantLine {
				t.Errorf("install.sh go install line = %q, want exactly %q", got, wantLine)
			}
		}
	}
	if hits != 1 {
		t.Errorf("install.sh carries %d cmd/sandbin@ lines, want exactly 1:\n%s", hits, rec.Body.String())
	}
}

// TestInstallScriptEndToEnd pipes the served script through bash exactly the way the
// documented one-liner does, against a real listening server. It stands down when the
// sandbox has no bash or curl to pipe with.
func TestInstallScriptEndToEnd(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("no bash to pipe the installer into")
	}
	if _, err := exec.LookPath("curl"); err != nil {
		t.Skip("no curl to serve as the one-liner does")
	}
	h := newTestServer(t, "test-key")
	ts := httptest.NewServer(h)
	defer ts.Close()

	script, err := http.Get(ts.URL + "/skills/sandbin-preview/install.sh")
	if err != nil {
		t.Fatalf("fetch installer: %v", err)
	}
	defer script.Body.Close()
	raw, err := io.ReadAll(script.Body)
	if err != nil {
		t.Fatalf("read installer: %v", err)
	}

	// The script runs against a controlled PATH so the go step is judged without
	// spending a toolchain or a download: a bin dir holding only curl and mkdir
	// stands for a machine without go, a stub go stands for one with it.
	toolDir := t.TempDir()
	for _, tool := range []string{"curl", "mkdir"} {
		toolPath, err := exec.LookPath(tool)
		if err != nil {
			t.Fatalf("look up %s: %v", tool, err)
		}
		if err := os.Symlink(toolPath, filepath.Join(toolDir, tool)); err != nil {
			t.Fatalf("stub %s: %v", tool, err)
		}
	}

	// pipeWithPATH runs the fetched script exactly as curl | bash -s -- does, under
	// a PATH of the caller's choosing.
	pipeWithPATH := func(home, path string, args ...string) (string, error) {
		cmd := exec.Command(bash, append([]string{"-s", "--"}, args...)...)
		cmd.Env = []string{"HOME=" + home, "PATH=" + path}
		cmd.Stdin = bytes.NewReader(raw)
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	pipeInstaller := func(home string, args ...string) (string, error) {
		return pipeWithPATH(home, toolDir, args...)
	}

	home := t.TempDir()
	out, err := pipeInstaller(home)
	if err != nil {
		t.Fatalf("piped installer failed: %v\n%s", err, out)
	}
	if !strings.Contains(out, "no go on PATH") {
		t.Errorf("install without go did not say so (output:\n%s)", out)
	}
	wantFile := filepath.Join(home, ".agents", "skills", "sandbin-preview", "SKILL.md")
	got, err := os.ReadFile(wantFile)
	if err != nil {
		t.Fatalf("default install missing %s: %v (output:\n%s)", wantFile, err, out)
	}
	// The installed skill must match what this very server serves — rendered with
	// this server's address, token-free.
	served, err := http.Get(ts.URL + "/skills/sandbin-preview/SKILL.md")
	if err != nil {
		t.Fatalf("fetch served skill: %v", err)
	}
	defer served.Body.Close()
	rawSkill, err := io.ReadAll(served.Body)
	if err != nil {
		t.Fatalf("read served skill: %v", err)
	}
	if string(got) != string(rawSkill) {
		t.Errorf("installed SKILL.md differs from the served one")
	}
	if strings.Contains(string(got), "{{") {
		t.Errorf("installed SKILL.md still carries a template token")
	}

	home = t.TempDir()
	out, err = pipeInstaller(home, "--dest", filepath.Join(home, "agent-skills"))
	if err != nil {
		t.Fatalf("--dest install failed: %v\n%s", err, out)
	}
	if _, err := os.Stat(filepath.Join(home, "agent-skills", "sandbin-preview", "SKILL.md")); err != nil {
		t.Errorf("--dest install missing: %v (output:\n%s)", err, out)
	}

	// With go on PATH the installer must run the same contract the skill documents:
	// GOBIN set to the skill folder and the module installed at the server's own pin —
	// the embedded release tag when it is a plain semantic version, latest otherwise.
	// A succeeding and a failing stub prove both outcomes, and neither may sink the
	// install.
	goDir := t.TempDir()
	goLog := filepath.Join(t.TempDir(), "go.calls")
	goStub := []byte("#!/bin/sh\necho \"GOBIN=$GOBIN $*\" >>\"" + goLog + "\"\nexit 0\n")
	if err := os.WriteFile(filepath.Join(goDir, "go"), goStub, 0o755); err != nil {
		t.Fatalf("write go stub: %v", err)
	}
	goFailDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(goFailDir, "go"), []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatalf("write failing go stub: %v", err)
	}

	home = t.TempDir()
	out, err = pipeWithPATH(home, goDir+string(os.PathListSeparator)+toolDir, "--dest", filepath.Join(home, "agent-skills"))
	if err != nil {
		t.Fatalf("install with a working go failed: %v\n%s", err, out)
	}
	calls, err := os.ReadFile(goLog)
	if err != nil {
		t.Fatalf("installer never called go (output:\n%s)", out)
	}
	wantCall := "GOBIN=" + filepath.Join(home, "agent-skills", "sandbin-preview") +
		" install github.com/yookoala/sandbin/cmd/sandbin@" + installPin()
	if !strings.Contains(string(calls), wantCall) {
		t.Errorf("go call = %q, want it to contain %q", calls, wantCall)
	}
	if !strings.Contains(out, "sandbin (go install)") {
		t.Errorf("working go install not reported (output:\n%s)", out)
	}

	home = t.TempDir()
	out, err = pipeWithPATH(home, goFailDir+string(os.PathListSeparator)+toolDir)
	if err != nil {
		t.Errorf("failing go install sank the installer: %v\n%s", err, out)
	}
	if !strings.Contains(out, "go install failed") {
		t.Errorf("failing go install not reported (output:\n%s)", out)
	}
	if _, err := os.Stat(filepath.Join(home, ".agents", "skills", "sandbin-preview", "SKILL.md")); err != nil {
		t.Errorf("go failure lost the skill install: %v", err)
	}

	home = t.TempDir()
	out, err = pipeInstaller(home, "--help")
	if err != nil {
		t.Fatalf("--help failed: %v\n%s", err, out)
	}
	if !strings.Contains(out, "usage:") {
		t.Errorf("--help output missing usage: %s", out)
	}
	if _, err := os.Stat(filepath.Join(home, ".agents")); !os.IsNotExist(err) {
		t.Errorf("--help installed something anyway")
	}

	home = t.TempDir()
	out, err = pipeInstaller(home, "--nonsense")
	if err == nil {
		t.Errorf("unknown argument accepted (output:\n%s)", out)
	}
	if !strings.Contains(out, "unknown argument") {
		t.Errorf("unknown argument refusal missing: %s", out)
	}
	if _, err := os.Stat(filepath.Join(home, ".agents")); !os.IsNotExist(err) {
		t.Errorf("unknown-argument run installed something anyway")
	}
}

func TestPostPutGetRoundTrip(t *testing.T) {
	h := newTestServer(t, "test-key")
	base := createTestBin(t, h, "test-key")

	rec := put(t, h, base+"page.html", "test-key", "<h1>Hello</h1>")
	if rec.Code != http.StatusCreated {
		t.Fatalf("PUT new file = %d, want %d; body %q", rec.Code, http.StatusCreated, rec.Body.String())
	}
	// The plain-text line answer retires: a new file answers 201 with Location
	// naming its path, and the stored row as the JSON entry.
	if got := rec.Header().Get("Location"); got != base+"page.html" {
		t.Errorf("201 Location = %q, want %q", got, base+"page.html")
	}
	entry := putEntry(t, rec)
	if entry.Path != "page.html" || entry.Size != int64(len("<h1>Hello</h1>")) {
		t.Errorf("PUT entry = %+v, want the page.html row at %d bytes", entry, len("<h1>Hello</h1>"))
	}
	if _, err := time.Parse(time.RFC3339, entry.UpdatedAt); err != nil {
		t.Errorf("entry updated_at %q is not RFC 3339: %v", entry.UpdatedAt, err)
	}

	rec = get(t, h, base+"page.html")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET = %d, want %d; body %q", rec.Code, http.StatusOK, rec.Body.String())
	}
	if got := rec.Body.String(); got != "<h1>Hello</h1>" {
		t.Errorf("GET body = %q, want %q", got, "<h1>Hello</h1>")
	}
	if ct := rec.Header().Get("Content-Type"); ct != "text/html; charset=utf-8" {
		t.Errorf("Content-Type = %q, want text/html; charset=utf-8", ct)
	}

	rec = put(t, h, base+"page.html", "test-key", "<h1>Replaced</h1>")
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT replacing a file = %d, want %d; body %q", rec.Code, http.StatusOK, rec.Body.String())
	}
	// A replaced file keeps the same JSON answer without the Location a new one gets.
	if got := rec.Header().Get("Location"); got != "" {
		t.Errorf("the 200 answer carries Location %q, want none", got)
	}
	entry = putEntry(t, rec)
	if entry.Path != "page.html" || entry.Size != int64(len("<h1>Replaced</h1>")) {
		t.Errorf("replaced PUT entry = %+v, want the page.html row at %d bytes", entry, len("<h1>Replaced</h1>"))
	}

	rec = put(t, h, base+"notes.md", "test-key", "# Notes\n")
	if rec.Code != http.StatusCreated {
		t.Fatalf("PUT notes.md = %d, want %d", rec.Code, http.StatusCreated)
	}
	// A .md file answers the branded preview shell, not its bytes: the stored bytes come
	// back through the shell's own raw opt-out, ?raw=1.
	rec = get(t, h, base+"notes.md")
	if ct := rec.Header().Get("Content-Type"); ct != "text/html; charset=utf-8" {
		t.Errorf("markdown Content-Type = %q, want the preview shell's text/html; charset=utf-8", ct)
	}
	rec = get(t, h, base+"notes.md?raw=1")
	if ct := rec.Header().Get("Content-Type"); ct != "text/plain; charset=utf-8" {
		t.Errorf("markdown ?raw=1 Content-Type = %q, want text/plain; charset=utf-8", ct)
	}
	if got := rec.Body.String(); got != "# Notes\n" {
		t.Errorf("markdown ?raw=1 body = %q, want the stored bytes back", got)
	}

	rec = put(t, h, base+"blob.dat", "test-key", "binary\x00data")
	if rec.Code != http.StatusCreated {
		t.Fatalf("PUT blob.dat = %d, want %d", rec.Code, http.StatusCreated)
	}
	rec = get(t, h, base+"blob.dat")
	if ct := rec.Header().Get("Content-Type"); ct != "application/octet-stream" {
		t.Errorf("NUL-byte Content-Type = %q, want application/octet-stream", ct)
	}
	if got := rec.Body.String(); got != "binary\x00data" {
		t.Errorf("blob body = %q, want the stored bytes back", got)
	}

	rec = get(t, h, base+"sub/deep/file.txt")
	if rec.Code != http.StatusNotFound {
		t.Errorf("GET unknown path = %d, want %d", rec.Code, http.StatusNotFound)
	}
}

// TestPutRawQueryShapes is the ?raw=1 no-op rule: a raw query on an ordinary file
// changes nothing about its answer, and a raw query on an archive name stores the
// archive itself under that name instead of extracting it.
func TestPutRawQueryShapes(t *testing.T) {
	h := newTestServer(t, "test-key")
	base := createTestBin(t, h, "test-key")
	hash := strings.Trim(base, "/")

	// ?raw=1 on a plain file is a no-op: the ordinary JSON answer and stored file.
	rec := put(t, h, base+"plain.txt?raw=1", "test-key", "ordinary body")
	if rec.Code != http.StatusCreated {
		t.Fatalf("PUT plain.txt?raw=1 = %d, want %d; body %q", rec.Code, http.StatusCreated, rec.Body.String())
	}
	if got := rec.Header().Get("Location"); got != base+"plain.txt" {
		t.Errorf("Location = %q, want %q: the Location never carries the query", got, base+"plain.txt")
	}
	entry := putEntry(t, rec)
	if entry.Path != "plain.txt" || entry.Size != int64(len("ordinary body")) {
		t.Errorf("PUT entry = %+v, want the plain.txt row", entry)
	}
	if rec := get(t, h, base+"plain.txt"); rec.Code != http.StatusOK || rec.Body.String() != "ordinary body" {
		t.Errorf("GET plain.txt = %d, body %q; want 200 and the stored bytes", rec.Code, rec.Body.String())
	}

	// ?raw=1 on an archive stores it raw under its own name: no entries, no count header.
	body := makeZip(t, zipEntry{name: "inner.txt", body: "inner"})
	rec = put(t, h, base+"site/keep.zip?raw=1", "test-key", string(body))
	if rec.Code != http.StatusCreated {
		t.Fatalf("PUT site/keep.zip?raw=1 = %d, want %d; body %q", rec.Code, http.StatusCreated, rec.Body.String())
	}
	if got := rec.Header().Get("Location"); got != base+"site/keep.zip" {
		t.Errorf("Location = %q, want %q", got, base+"site/keep.zip")
	}
	if got := rec.Header().Get("X-Extracted-Count"); got != "" {
		t.Errorf("X-Extracted-Count = %q, want none", got)
	}
	entry = putEntry(t, rec)
	if entry.Path != "site/keep.zip" || entry.Size != int64(len(body)) {
		t.Errorf("PUT entry = %+v, want the site/keep.zip row at %d bytes", entry, len(body))
	}
	if got := listingPaths(t, h, hash); strings.Join(got, ",") != "plain.txt,site/keep.zip" {
		t.Errorf("listing = %v, want the raw archive under its own name and no extracted entries", got)
	}
	if rec := get(t, h, base+"site/keep.zip"); !bytes.Equal(rec.Body.Bytes(), body) {
		t.Errorf("GET site/keep.zip did not return the archive bytes unchanged")
	}
	if rec := get(t, h, base+"site/inner.txt"); rec.Code != http.StatusNotFound {
		t.Errorf("GET site/inner.txt = %d, want 404: nothing was extracted", rec.Code)
	}
}

func TestPutUnknownBin(t *testing.T) {
	h := newTestServer(t, "test-key")

	rec := put(t, h, "/deadbeef/page.html", "test-key", "x")
	if rec.Code != http.StatusNotFound || rec.Body.String() != apiEnvelope(404, "bin not found") {
		t.Fatalf("PUT unknown bin = %d; body %q, want the bin not found envelope", rec.Code, rec.Body.String())
	}
}

func TestGetUnknownBin(t *testing.T) {
	h := newTestServer(t, "test-key")

	rec := get(t, h, "/deadbeef/")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("GET unknown bin = %d, want %d; body %q", rec.Code, http.StatusNotFound, rec.Body.String())
	}
	checkPrettyNotFoundPage(t, rec.Body.String(), "bin not found")
}

// checkPrettyNotFoundPage pins the simplified, headerless/footerless 404 page rendered by
// internal/errpage: doctype, title, SVG favicon link, BrandCSS variables, ThemeJS boot
// script, inline SVG illustration, 404 heading, and exact cause tagline — with no header,
// footer, docs breadcrumb, or retired logo-dark twin.
func checkPrettyNotFoundPage(t *testing.T, body, message string) {
	t.Helper()
	for _, want := range []string{
		"<!doctype html>",
		"<title>404 Not Found</title>",
		`<link rel="icon" type="image/svg+xml" href="/favicon.svg">`,
		"--sandbin-purple:#4E1680",
		`:root[data-theme="dark"]`,
		"sandbinToggleTheme",
		"<svg ",
		"<h1>404 Not Found</h1>",
		"<p class=\"tagline\">" + message + "</p>",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("404 page missing %q in:\n%s", want, body)
		}
	}
	for _, gone := range []string{
		"<header",
		"<footer",
		`<nav class="breadcrumb"`,
		"logo-dark",
		"Powered by Sandbin | version:",
		"fonts.googleapis.com",
	} {
		if strings.Contains(body, gone) {
			t.Errorf("404 page unexpectedly carries %q in:\n%s", gone, body)
		}
	}
}

// TestPrettyNotFoundPages is the 404 matrix: a GET that finds nothing answers a branded
// 404 Not Found page named by cause — bin not found for an eight-hex segment that names no
// bin, bin content not found for a path inside an existing bin the bin does not hold, and
// page not found for a path that cannot name a bin. Each cause carries its distinct inline
// SVG illustration, bin content not found links back to the bin home, and a bin's own
// 404.html still wins.
func TestPrettyNotFoundPages(t *testing.T) {
	h := newTestServer(t, "test-key")

	// An eight-hex segment that names no bin answers "bin not found", at the base and for a
	// sub path, paired with the dug-hole icon.
	for _, p := range []string{"/deadbeef", "/deadbeef/notes.md"} {
		rec := get(t, h, p)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("GET %s = %d, want %d; body %q", p, rec.Code, http.StatusNotFound, rec.Body.String())
		}
		body := rec.Body.String()
		checkPrettyNotFoundPage(t, body, "bin not found")
		if !strings.Contains(body, errpage.IconDugHoleSVG) {
			t.Errorf("GET %s missing dug-hole SVG icon", p)
		}
	}

	// Near-miss hashes — seven, nine, upper-case, and a non-hex letter — cannot name a bin,
	// so they answer "page not found", paired with the tipped-bucket icon.
	for _, p := range []string{"/deadbee", "/deadbeef1", "/DEADBEEF", "/deadbeeg"} {
		rec := get(t, h, p)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("GET %s = %d, want %d; body %q", p, rec.Code, http.StatusNotFound, rec.Body.String())
		}
		body := rec.Body.String()
		checkPrettyNotFoundPage(t, body, "page not found")
		if !strings.Contains(body, errpage.IconTippedBucketSVG) {
			t.Errorf("GET %s missing tipped-bucket SVG icon", p)
		}
	}

	// A path inside an existing bin the bin does not hold answers "bin content not found",
	// paired with the empty-bucket icon and an Open bin home link to the bin's base path.
	base := createTestBin(t, h, "test-key")
	if rec := get(t, h, base+"missing.md"); rec.Code != http.StatusNotFound {
		t.Fatalf("GET %smissing.md = %d, want %d; body %q", base, rec.Code, http.StatusNotFound, rec.Body.String())
	} else {
		body := rec.Body.String()
		checkPrettyNotFoundPage(t, body, "bin content not found")
		if !strings.Contains(body, errpage.IconEmptyBucketSVG) {
			t.Errorf("GET %smissing.md missing empty-bucket SVG icon", base)
		}
		wantBinHome := `href="` + base + `">Open bin home</a>`
		if !strings.Contains(body, wantBinHome) {
			t.Errorf("GET %smissing.md missing %q in:\n%s", base, wantBinHome, body)
		}
	}

	// A bin holding a 404.html answers its own file for an unmatched path: the fallback
	// still beats the pretty page.
	fb := createTestBin(t, h, "test-key")
	const fallbackBody = "<html><body>the bin's own 404</body></html>"
	if rec := put(t, h, fb+"404.html", "test-key", fallbackBody); rec.Code != http.StatusCreated {
		t.Fatalf("PUT 404.html = %d; body %q", rec.Code, rec.Body.String())
	}
	if rec := get(t, h, fb+"nope.md"); rec.Code != http.StatusNotFound || rec.Body.String() != fallbackBody {
		t.Errorf("GET %snope.md = %d %q, want 404 and the bin's own 404.html", fb, rec.Code, rec.Body.String())
	}
}

func TestWrongAPIKey(t *testing.T) {
	h := newTestServer(t, "test-key")
	base := createTestBin(t, h, "test-key")

	// Each attempt arrives from a fresh address, because only a first failure
	// from an address answers 403; escalation has its own tests below.
	rec := postFrom(t, h, "198.51.100.1:1234", "wrong")
	if rec.Code != http.StatusForbidden {
		t.Errorf("POST with wrong key = %d, want %d; body %q", rec.Code, http.StatusForbidden, rec.Body.String())
	}

	rec = putFrom(t, h, "198.51.100.2:1234", base+"page.html", "wrong", "x")
	if rec.Code != http.StatusForbidden {
		t.Errorf("PUT with wrong key = %d, want %d", rec.Code, http.StatusForbidden)
	}

	rec = putFrom(t, h, "198.51.100.3:1234", base+"page.html", "", "x")
	if rec.Code != http.StatusForbidden {
		t.Errorf("PUT with no key = %d, want %d", rec.Code, http.StatusForbidden)
	}
}

func TestMethodNotAllowed(t *testing.T) {
	h := newTestServer(t, "test-key")
	base := createTestBin(t, h, "test-key")

	// DELETE and HEAD are bin verbs now, so the refusals here belong to the methods that never were.
	for _, method := range []string{http.MethodPost, http.MethodOptions} {
		req := httptest.NewRequest(method, base+"page.html", nil)
		req.Header.Set("X-API-Key", "test-key")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusMethodNotAllowed {
			t.Errorf("%s under a bin = %d, want %d", method, rec.Code, http.StatusMethodNotAllowed)
		}
	}

	// Under a bin a DELETE is answered by the path it names, not by the method: nothing is
	// stored here, so it is the ordinary 404, in the envelope the JSON pair answers with.
	if rec := del(t, h, base+"page.html", "test-key"); rec.Code != http.StatusNotFound || rec.Body.String() != apiEnvelope(404, "path not found") {
		t.Errorf("DELETE under a bin = %d, body %q; want 404 path not found envelope", rec.Code, rec.Body.String())
	}
}

// TestRootPostIsGone is the retired spelling of create: POST / makes no bin any more, it answers
// the plain 405 a known path gives a method it does not take, and it makes and charges nothing.
func TestRootPostIsGone(t *testing.T) {
	s := newTestServer(t, "test-key")
	const addr = "198.51.100.24:1234"
	before := storedBinCount(t, s)

	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"title":"no bin here"}`))
	req.RemoteAddr = addr
	req.Header.Set("X-API-Key", "test-key")
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, req)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST / = %d, want %d; body %q", rec.Code, http.StatusMethodNotAllowed, rec.Body.String())
	}
	if got := rec.Body.String(); got != "method not allowed\n" {
		t.Errorf("POST / body = %q, want the method not allowed message", got)
	}
	if failures, haveRow := ipBlockRow(t, s.store, "198.51.100.24"); haveRow || failures != 0 {
		t.Errorf("POST / charged 198.51.100.24 with %d failures, want a 405 that never reaches the key", failures)
	}
	if after := storedBinCount(t, s); after != before {
		t.Errorf("bins after POST / = %d, want the same %d as before", after, before)
	}
}

func TestDefaultUploadLimitsAllowOverOneMiB(t *testing.T) {
	if maxBodyBytes != 100<<20 {
		t.Errorf("maxBodyBytes = %d, want %d (100 MiB)", maxBodyBytes, 100<<20)
	}
	if maxExtractTotal != 512<<20 {
		t.Errorf("maxExtractTotal = %d, want %d (512 MiB)", maxExtractTotal, 512<<20)
	}

	h := newTestServer(t, "test-key")
	base := createTestBin(t, h, "test-key")

	payload := strings.Repeat("a", 2<<20)
	rec := put(t, h, base+"two-mib.bin", "test-key", payload)
	if rec.Code != http.StatusCreated {
		t.Fatalf("PUT 2 MiB file = %d, want %d; body %q", rec.Code, http.StatusCreated, rec.Body.String())
	}

	rec = get(t, h, base+"two-mib.bin")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET 2 MiB file = %d, want %d", rec.Code, http.StatusOK)
	}
	body, err := io.ReadAll(rec.Body)
	if err != nil {
		t.Fatalf("read 2 MiB body: %v", err)
	}
	if len(body) != len(payload) {
		t.Errorf("stored file is %d bytes, want %d", len(body), len(payload))
	}
}

// withBodyLimits temporarily scales the package body and archive-extraction byte caps
// for the duration of a test so boundary and bomb tests stay fast and memory-safe under -race.
func withBodyLimits(t *testing.T, body, extract int64) {
	t.Helper()
	oldBody, oldExtract := maxBodyBytes, maxExtractTotal
	maxBodyBytes, maxExtractTotal = body, extract
	t.Cleanup(func() {
		maxBodyBytes, maxExtractTotal = oldBody, oldExtract
	})
}

func TestOversizeBody(t *testing.T) {
	withBodyLimits(t, 1<<20, 4<<20)
	h := newTestServer(t, "test-key")
	base := createTestBin(t, h, "test-key")

	oversize := strings.Repeat("x", int(maxBodyBytes)+1)
	rec := put(t, h, base+"big.txt", "test-key", oversize)
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("PUT oversized body = %d, want %d; body %q", rec.Code, http.StatusRequestEntityTooLarge, rec.Body.String())
	}
	if got := rec.Body.String(); got != apiEnvelope(http.StatusRequestEntityTooLarge, "body over 100 MiB") {
		t.Errorf("body = %q, want the body over 100 MiB envelope", got)
	}

	rec = put(t, h, base+"big.txt", "test-key", strings.Repeat("x", int(maxBodyBytes)))
	if rec.Code != http.StatusCreated {
		t.Errorf("PUT at the body limit = %d, want %d", rec.Code, http.StatusCreated)
	}

	rec = get(t, h, base+"big.txt")
	body, _ := io.ReadAll(rec.Body)
	if int64(len(body)) != maxBodyBytes {
		t.Errorf("stored file is %d bytes, want %d", len(body), maxBodyBytes)
	}
}

func TestDirectoryListing(t *testing.T) {
	h := newTestServer(t, "test-key")
	base := createTestBin(t, h, "test-key")

	rec := get(t, h, base)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET empty bin = %d, want %d; body %q", rec.Code, http.StatusOK, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); ct != "text/html; charset=utf-8" {
		t.Errorf("listing Content-Type = %q, want text/html; charset=utf-8", ct)
	}
	if !strings.Contains(rec.Body.String(), "empty bin") {
		t.Errorf("empty bin listing = %q, want it to say the bin is empty", rec.Body.String())
	}

	for _, path := range []string{"b.txt", "sub/a.md", "x<y.txt"} {
		if rec := put(t, h, base+path, "test-key", "body of "+path); rec.Code != http.StatusCreated {
			t.Fatalf("PUT %q = %d, want %d", path, rec.Code, http.StatusCreated)
		}
	}

	rec = get(t, h, base)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET bin base = %d, want %d", rec.Code, http.StatusOK)
	}
	body := rec.Body.String()
	for _, want := range []string{
		`<ul>`,
		`<li><a href="./b.txt">b.txt</a> (13 bytes,`,
		`<li><a href="./sub/a.md">sub/a.md</a> (16 bytes,`,
		`<li><a href="./x&lt;y.txt">x&lt;y.txt</a>`,
		base,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("listing does not contain %q:\n%s", want, body)
		}
	}
	if strings.Contains(body, "<x<y.txt>") {
		t.Errorf("listing escaped the filename wrong:\n%s", body)
	}
}

func TestIndexHTMLWinsOverListing(t *testing.T) {
	h := newTestServer(t, "test-key")
	base := createTestBin(t, h, "test-key")

	if rec := put(t, h, base+"page.html", "test-key", "<p>other</p>"); rec.Code != http.StatusCreated {
		t.Fatalf("PUT page.html = %d, want %d", rec.Code, http.StatusCreated)
	}
	if rec := put(t, h, base+"index.html", "test-key", "<h1>Custom index</h1>"); rec.Code != http.StatusCreated {
		t.Fatalf("PUT index.html = %d, want %d", rec.Code, http.StatusCreated)
	}

	rec := get(t, h, base)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET bin base = %d, want %d", rec.Code, http.StatusOK)
	}
	if got := rec.Body.String(); got != "<h1>Custom index</h1>" {
		t.Errorf("GET bin base body = %q, want the stored index.html verbatim", got)
	}
}

func TestBinPassword(t *testing.T) {
	h := newTestServer(t, "test-key")

	req := httptest.NewRequest(http.MethodPost, "/api/bins", strings.NewReader(`{"password":"sesame"}`))
	req.Header.Set("X-API-Key", "test-key")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST /api/bins with a bin password = %d, want %d; body %q", rec.Code, http.StatusCreated, rec.Body.String())
	}
	base := createdBin(t, rec).URL

	rec = get(t, h, base+"page.html")
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("GET without the bin password = %d, want %d; body %q", rec.Code, http.StatusUnauthorized, rec.Body.String())
	}
	if www := rec.Header().Get("WWW-Authenticate"); !strings.HasPrefix(www, "Basic") {
		t.Errorf("WWW-Authenticate = %q, want a Basic challenge", www)
	}

	rec = get(t, h, base)
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("GET the listing without the bin password = %d, want %d", rec.Code, http.StatusUnauthorized)
	}

	rec = put(t, h, base+"page.html", "test-key", "<p>x</p>")
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("PUT without the bin password = %d, want %d", rec.Code, http.StatusUnauthorized)
	}

	req = httptest.NewRequest(http.MethodPut, base+"page.html", strings.NewReader("<h1>Secret</h1>"))
	req.Header.Set("X-API-Key", "test-key")
	req.SetBasicAuth(strings.Trim(base, "/"), "wrong")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("PUT with a wrong bin password = %d, want %d", rec.Code, http.StatusUnauthorized)
	}

	req = httptest.NewRequest(http.MethodPut, base+"page.html", strings.NewReader("<h1>Secret</h1>"))
	req.Header.Set("X-API-Key", "test-key")
	req.SetBasicAuth("anyone", "sesame")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("PUT with the bin password = %d, want %d; body %q", rec.Code, http.StatusCreated, rec.Body.String())
	}

	rec = get(t, h, base+"page.html")
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("GET without the password on a protected bin = %d, want %d", rec.Code, http.StatusUnauthorized)
	}

	req = httptest.NewRequest(http.MethodGet, base+"page.html", nil)
	req.SetBasicAuth("anyone", "sesame")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET with the bin password = %d, want %d; body %q", rec.Code, http.StatusOK, rec.Body.String())
	}
	if got := rec.Body.String(); got != "<h1>Secret</h1>" {
		t.Errorf("body = %q, want %q", got, "<h1>Secret</h1>")
	}

	req = httptest.NewRequest(http.MethodGet, base, nil)
	req.SetBasicAuth("anyone", "sesame")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET the listing with the bin password = %d, want %d", rec.Code, http.StatusOK)
	}
	if !strings.Contains(rec.Body.String(), "page.html") {
		t.Errorf("protected listing = %q, want it to list page.html", rec.Body.String())
	}
}

func TestBinPasswordTooLongIsRejected(t *testing.T) {
	h := newTestServer(t, "test-key")

	req := httptest.NewRequest(http.MethodPost, "/api/bins", strings.NewReader(`{"password":"`+strings.Repeat("p", 100)+`"}`))
	req.Header.Set("X-API-Key", "test-key")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("POST /api/bins with a 100 byte bin password = %d, want %d; body %q", rec.Code, http.StatusBadRequest, rec.Body.String())
	}

	req = httptest.NewRequest(http.MethodPost, "/api/bins", strings.NewReader(`{"password":"`+strings.Repeat("p", 72)+`"}`))
	req.Header.Set("X-API-Key", "test-key")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Errorf("POST /api/bins with a 72 byte bin password = %d, want %d", rec.Code, http.StatusCreated)
	}
}

func TestPUTNeedsTheAPIKeyEvenWithTheBinPassword(t *testing.T) {
	h := newTestServer(t, "test-key")
	base := createTestBinWithPassword(t, h, "sesame")

	req := httptest.NewRequest(http.MethodPut, base+"page.html", strings.NewReader("<p>x</p>"))
	req.SetBasicAuth("anyone", "sesame")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("PUT with the bin password but no API key = %d, want %d", rec.Code, http.StatusForbidden)
	}
}

func TestBinPasswordLongerThanBcryptCanCompareIsUnauthorized(t *testing.T) {
	h := newTestServer(t, "test-key")
	// bcrypt only ever compares the first 72 bytes, so an 80 byte candidate whose
	// first 72 bytes match must still be refused.
	base := createTestBinWithPassword(t, h, strings.Repeat("p", 72))

	req := httptest.NewRequest(http.MethodGet, base, nil)
	req.SetBasicAuth("anyone", strings.Repeat("p", 80))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("GET with a longer matching prefix = %d, want %d", rec.Code, http.StatusUnauthorized)
	}
}

// TestANSIFileIsRendered pins the .ansi preview shell: the rendered <pre class="ansi"> no
// longer stands alone but sits inside the branded docs shell — doctype, title, brandCSS,
// footer — beside the Download link that points at the raw bytes. No breadcrumb: a bin page
// is not under the Documentation.
func TestANSIFileIsRendered(t *testing.T) {
	h := newTestServer(t, "test-key")
	base := createTestBin(t, h, "test-key")

	body := "\x1b[1mReport\x1b[0m done\n"
	if rec := put(t, h, base+"report.ansi", "test-key", body); rec.Code != http.StatusCreated {
		t.Fatalf("PUT report.ansi = %d, want %d", rec.Code, http.StatusCreated)
	}

	rec := get(t, h, base+"report.ansi")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET report.ansi = %d, want %d", rec.Code, http.StatusOK)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "text/html; charset=utf-8" {
		t.Errorf("Content-Type = %q, want text/html; charset=utf-8", ct)
	}
	page := rec.Body.String()
	for _, want := range []string{
		"<!doctype html>",
		"<title>report.ansi</title>",
		`<link rel="icon" type="image/svg+xml" href="/favicon.svg">`,
		"--sandbin-purple:#4E1680",
		"pre.ansi{background:#000;color:#e5e5e5}",
		"Powered by Sandbin | version:",
		"<a class=\"copy\" href=\"?raw=1\" download>Download</a>",
		`<pre class="ansi"><span style="font-weight:bold">Report</span> done` + "\n</pre>",
	} {
		if !strings.Contains(page, want) {
			t.Errorf("the ANSI preview page misses %q in:\n%s", want, page)
		}
	}
	if strings.Contains(page, "<nav class=\"breadcrumb\"") {
		t.Errorf("the ANSI preview page carries a docs breadcrumb it does not belong under:\n%s", page)
	}
	if strings.Contains(page, "logo-dark") {
		t.Errorf("the ANSI preview page still carries a retired logo-dark twin")
	}
}

// TestMarkdownPreviewPage pins the .md preview shell: rendered markdown (headings, lists, and
// relative links left alone — a link inside a bin file belongs to the bin), the author's own
// inline HTML passed through untouched, the View Raw toggle beside its hidden escaped source
// pane, and the same Download link and shell as the ANSI page, breadcrumb-free.
func TestMarkdownPreviewPage(t *testing.T) {
	h := newTestServer(t, "test-key")
	base := createTestBin(t, h, "test-key")

	body := "# Notes\n\n- see [other.md](other.md)\n\n<strong>own html</strong>\n\n<script>alert(1)</script>\n"
	if rec := put(t, h, base+"notes.md", "test-key", body); rec.Code != http.StatusCreated {
		t.Fatalf("PUT notes.md = %d, want %d", rec.Code, http.StatusCreated)
	}

	rec := get(t, h, base+"notes.md")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET notes.md = %d, want %d", rec.Code, http.StatusOK)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "text/html; charset=utf-8" {
		t.Errorf("Content-Type = %q, want text/html; charset=utf-8", ct)
	}
	page := rec.Body.String()
	for _, want := range []string{
		"<!doctype html>",
		"<title>notes.md</title>",
		`<link rel="icon" type="image/svg+xml" href="/favicon.svg">`,
		"--sandbin-purple:#4E1680",
		"<h1>Notes</h1>",
		"<a href=\"other.md\">other.md</a>",
		"<strong>own html</strong>",
		"<script>alert(1)</script>",
		"<button type=\"button\" class=\"copy preview-toggle\" onclick=\"sandbinTogglePreview()\">View Raw</button>",
		"<a class=\"copy\" href=\"?raw=1\" download>Download</a>",
		"<pre class=\"preview-raw\" hidden># Notes\n\n- see [other.md](other.md)\n\n&lt;strong&gt;own html&lt;/strong&gt;\n\n&lt;script&gt;alert(1)&lt;/script&gt;\n</pre>",
		"function sandbinTogglePreview()",
	} {
		if !strings.Contains(page, want) {
			t.Errorf("the markdown preview page misses %q in:\n%s", want, page)
		}
	}
	// The View Raw pane carries the file escaped, never its raw bytes dropped into the shell:
	// exactly one unescaped <script>alert(1)</script> exists, the rendered view's own.
	if got := strings.Count(page, "<script>alert(1)</script>"); got != 1 {
		t.Errorf("the page carries %d unescaped <script>alert(1)</script>, want the rendered view's one alone", got)
	}
	if strings.Contains(page, "<nav class=\"breadcrumb\"") {
		t.Errorf("the markdown preview page carries a docs breadcrumb it does not belong under:\n%s", page)
	}
	if strings.Contains(page, "logo-dark") {
		t.Errorf("the markdown preview page still carries a retired logo-dark twin")
	}
}

// TestPreviewRawOptOut pins the ?raw shape on both preview extensions: raw=1 and raw=true
// (any spelling of true) answer the stored bytes as text/plain with an attachment
// disposition; every other value — bare, empty, 0, false — stays the rendered shell. This
// check deliberately does not copy the PUT-side archive flag's presence rule.
func TestPreviewRawOptOut(t *testing.T) {
	h := newTestServer(t, "test-key")
	base := createTestBin(t, h, "test-key")

	const mdBody = "# Notes\n\na *markdown* body\n"
	const ansiBody = "\x1b[32mbuild ok\x1b[0m\n"
	for file, body := range map[string]string{"notes.md": mdBody, "report.ansi": ansiBody} {
		if rec := put(t, h, base+file, "test-key", body); rec.Code != http.StatusCreated {
			t.Fatalf("PUT %s = %d, want %d", file, rec.Code, http.StatusCreated)
		}
		for _, query := range []string{"?raw=1", "?raw=true", "?raw=True", "?raw=TRUE"} {
			rec := get(t, h, base+file+query)
			if rec.Code != http.StatusOK {
				t.Errorf("GET %s%s = %d, want %d", file, query, rec.Code, http.StatusOK)
				continue
			}
			if ct := rec.Header().Get("Content-Type"); ct != "text/plain; charset=utf-8" {
				t.Errorf("GET %s%s Content-Type = %q, want text/plain; charset=utf-8", file, query, ct)
			}
			if cd := rec.Header().Get("Content-Disposition"); cd != "attachment; filename*=UTF-8''"+file {
				t.Errorf("GET %s%s Content-Disposition = %q, want attachment; filename*=UTF-8''%s", file, query, cd, file)
			}
			if rec.Body.String() != body {
				t.Errorf("GET %s%s body = %q, want the stored bytes back", file, query, rec.Body.String())
			}
		}
		for _, query := range []string{"", "?raw", "?raw=", "?raw=0", "?raw=false"} {
			rec := get(t, h, base+file+query)
			if rec.Code != http.StatusOK {
				t.Errorf("GET %s%s = %d, want %d", file, query, rec.Code, http.StatusOK)
				continue
			}
			if ct := rec.Header().Get("Content-Type"); ct != "text/html; charset=utf-8" {
				t.Errorf("GET %s%s Content-Type = %q, want the shell's text/html; charset=utf-8", file, query, ct)
				continue
			}
			if page := rec.Body.String(); !strings.Contains(page, "<!doctype html>") || !strings.Contains(page, "href=\"?raw=1\"") {
				t.Errorf("GET %s%s did not answer the preview shell:\n%s", file, query, page)
			}
		}
	}
}

// TestPreviewThemeOff pins the ?theme=false / ?theme=0 opt-out on both preview extensions:
// theme=false (case-insensitive) and theme=0 strip all Sandbin theme elements, styles,
// scripts, wrappers, and buttons, returning only bare rendered HTML; every other value keeps
// the full branded shell; ?raw=1 takes precedence over ?theme=false; and HEAD matches GET's
// Content-Length.
func TestPreviewThemeOff(t *testing.T) {
	h := newTestServer(t, "test-key")
	base := createTestBin(t, h, "test-key")

	const mdBody = "# Notes\n\na *markdown* body\n"
	const ansiBody = "\x1b[32mbuild ok\x1b[0m\n"
	cases := []struct {
		file      string
		body      string
		content   string
		wantStyle string
	}{
		{"notes.md", mdBody, "<h1>Notes</h1>", ""},
		{"report.ansi", ansiBody, `<pre class="ansi"><span style="color:#00aa00">build ok</span>`, bareANSICSS},
	}

	for _, tc := range cases {
		if rec := put(t, h, base+tc.file, "test-key", tc.body); rec.Code != http.StatusCreated {
			t.Fatalf("PUT %s = %d, want %d", tc.file, rec.Code, http.StatusCreated)
		}

		for _, query := range []string{"?theme=false", "?theme=False", "?theme=FALSE", "?theme=0"} {
			rec := get(t, h, base+tc.file+query)
			if rec.Code != http.StatusOK {
				t.Errorf("GET %s%s = %d, want %d", tc.file, query, rec.Code, http.StatusOK)
				continue
			}
			if ct := rec.Header().Get("Content-Type"); ct != "text/html; charset=utf-8" {
				t.Errorf("GET %s%s Content-Type = %q, want text/html; charset=utf-8", tc.file, query, ct)
			}
			page := rec.Body.String()
			for _, want := range []string{
				"<!doctype html>",
				`<meta charset="utf-8">`,
				"<title>" + tc.file + "</title>",
				"<body>",
				tc.content,
				"</body>",
			} {
				if !strings.Contains(page, want) {
					t.Errorf("GET %s%s missing %q in:\n%s", tc.file, query, want, page)
				}
			}
			if tc.wantStyle != "" {
				if !strings.Contains(page, "<style>\n"+tc.wantStyle+"</style>") {
					t.Errorf("GET %s%s missing minimal style %q in:\n%s", tc.file, query, tc.wantStyle, page)
				}
				if !strings.Contains(page, "background:#000;color:#e5e5e5") {
					t.Errorf("GET %s%s missing black terminal background style in:\n%s", tc.file, query, page)
				}
			} else if strings.Contains(page, "<style>") {
				t.Errorf("GET %s%s unexpectedly contains <style> in:\n%s", tc.file, query, page)
			}
			for _, forbid := range []string{
				"--sandbin-purple",
				"<script>",
				"<header",
				"<footer",
				"<main>",
				"preview-bar",
				"preview-rendered",
				"preview-raw",
				"Download",
				"View Raw",
				"Powered by Sandbin",
				`href="?raw=1"`,
				"favicon.svg",
			} {
				if strings.Contains(page, forbid) {
					t.Errorf("GET %s%s unexpectedly contains %q in:\n%s", tc.file, query, forbid, page)
				}
			}
		}

		for _, query := range []string{"", "?theme", "?theme=", "?theme=1", "?theme=true"} {
			rec := get(t, h, base+tc.file+query)
			if rec.Code != http.StatusOK {
				t.Errorf("GET %s%s = %d, want %d", tc.file, query, rec.Code, http.StatusOK)
				continue
			}
			if ct := rec.Header().Get("Content-Type"); ct != "text/html; charset=utf-8" {
				t.Errorf("GET %s%s Content-Type = %q, want text/html; charset=utf-8", tc.file, query, ct)
			}
			page := rec.Body.String()
			for _, want := range []string{
				`<header class="page-head">`,
				`<footer class="site-footer">`,
				"Powered by Sandbin",
				`class="preview-bar"`,
			} {
				if !strings.Contains(page, want) {
					t.Errorf("GET %s%s missing %q in:\n%s", tc.file, query, want, page)
				}
			}
		}

		// ?raw=1 takes precedence over ?theme=false.
		rawRec := get(t, h, base+tc.file+"?raw=1&theme=false")
		if rawRec.Code != http.StatusOK {
			t.Errorf("GET %s?raw=1&theme=false = %d, want %d", tc.file, rawRec.Code, http.StatusOK)
		}
		if ct := rawRec.Header().Get("Content-Type"); ct != "text/plain; charset=utf-8" {
			t.Errorf("GET %s?raw=1&theme=false Content-Type = %q, want text/plain; charset=utf-8", tc.file, ct)
		}
		if cd := rawRec.Header().Get("Content-Disposition"); cd != "attachment; filename*=UTF-8''"+tc.file {
			t.Errorf("GET %s?raw=1&theme=false Content-Disposition = %q, want attachment; filename*=UTF-8''%s", tc.file, cd, tc.file)
		}
		if rawRec.Body.String() != tc.body {
			t.Errorf("GET %s?raw=1&theme=false body = %q, want %q", tc.file, rawRec.Body.String(), tc.body)
		}

		// HEAD with ?theme=false matches GET's Content-Length and sends no body.
		getRec := get(t, h, base+tc.file+"?theme=false")
		headReq := httptest.NewRequest(http.MethodHead, base+tc.file+"?theme=false", nil)
		headRec := httptest.NewRecorder()
		h.ServeHTTP(headRec, headReq)
		if headRec.Code != http.StatusOK {
			t.Errorf("HEAD %s?theme=false = %d, want %d", tc.file, headRec.Code, http.StatusOK)
		}
		if ct := headRec.Header().Get("Content-Type"); ct != "text/html; charset=utf-8" {
			t.Errorf("HEAD %s?theme=false Content-Type = %q, want text/html; charset=utf-8", tc.file, ct)
		}
		if headRec.Body.Len() != 0 {
			t.Errorf("HEAD %s?theme=false wrote %d bytes, want 0", tc.file, headRec.Body.Len())
		}
		wantLen := strconv.Itoa(getRec.Body.Len())
		if gotLen := headRec.Header().Get("Content-Length"); gotLen != wantLen {
			t.Errorf("HEAD %s?theme=false Content-Length = %q, want %q", tc.file, gotLen, wantLen)
		}
	}
}

// TestJavaScriptAndCSSContentTypes verifies that common web assets (.js, .mjs, .css, .json)
// resolve to their standard MIME types via mime.TypeByExtension (case-insensitively), while
// unmapped extensions fall back to application/octet-stream when carrying a NUL byte (as
// TestPostPutGetRoundTrip asserts for blob.dat) or text/plain; charset=utf-8 otherwise.
func TestJavaScriptAndCSSContentTypes(t *testing.T) {
	h := newTestServer(t, "test-key")
	base := createTestBin(t, h, "test-key")

	for _, want := range []struct {
		path string
		body string
		ct   string
	}{
		{"app.js", "document.title = 'x'\n", "text/javascript; charset=utf-8"},
		{"sub/app.mjs", "export const x = 1\n", "text/javascript; charset=utf-8"},
		{"style.css", "body { color: red }\n", "text/css; charset=utf-8"},
		{"App.JS", "an upper case extension is the same file\n", "text/javascript; charset=utf-8"},
		{"data.json", "{\"x\": 1}\n", "application/json"},
		{"notes.sandbinunknown", "an unmapped text extension with no NUL byte\n", "text/plain; charset=utf-8"},
	} {
		if rec := put(t, h, base+want.path, "test-key", want.body); rec.Code != http.StatusCreated {
			t.Fatalf("PUT %s = %d, want %d; body %q", want.path, rec.Code, http.StatusCreated, rec.Body.String())
		}
		rec := get(t, h, base+want.path)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s = %d, want %d; body %q", want.path, rec.Code, http.StatusOK, rec.Body.String())
		}
		if ct := rec.Header().Get("Content-Type"); ct != want.ct {
			t.Errorf("GET %s Content-Type = %q, want %q", want.path, ct, want.ct)
		}
	}
}

// TestImageContentTypes pins the Content-Type headers for SVG and standard raster/vector
// web image formats in Go's built-in MIME table: each extension returns its image/* MIME
// type (evaluated case-insensitively and before the NUL-byte fallback, so binary image
// payloads containing NUL bytes are served as image/* with their bytes untouched; .apng
// and .ico accept both IANA and OS MIME table spellings), while unmapped extensions fall
// back to application/octet-stream or text/plain; charset=utf-8.
func TestImageContentTypes(t *testing.T) {
	h := newTestServer(t, "test-key")
	base := createTestBin(t, h, "test-key")

	const svgBody = "<svg xmlns=\"http://www.w3.org/2000/svg\" viewBox=\"0 0 16 16\"><circle cx=\"8\" cy=\"8\" r=\"6\"/></svg>\n"

	for _, want := range []struct {
		path string
		body string
		cts  []string
	}{
		{"logo.svg", svgBody, []string{"image/svg+xml"}},
		{"photo.png", "\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR", []string{"image/png"}},
		{"anim.apng", "\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR\x00acTL", []string{"image/apng", "image/vnd.mozilla.apng"}},
		{"pic.jpg", "\xff\xd8\xff\xe0\x00\x10JFIF\x00", []string{"image/jpeg"}},
		{"pic.jpeg", "\xff\xd8\xff\xe0\x00\x10JFIF\x00", []string{"image/jpeg"}},
		{"pic.jfif", "\xff\xd8\xff\xe0\x00\x10JFIF\x00", []string{"image/jpeg"}},
		{"anim.gif", "GIF89a\x00\x01\x00\x01", []string{"image/gif"}},
		{"hero.webp", "RIFF\x00\x00\x00\x00WEBP", []string{"image/webp"}},
		{"hero.avif", "\x00\x00\x00\x1cftypavif", []string{"image/avif"}},
		{"favicon.ico", "\x00\x00\x01\x00\x01\x00", []string{"image/vnd.microsoft.icon", "image/x-icon"}},
		{"bitmap.bmp", "BM\x00\x00\x00\x00", []string{"image/bmp"}},
		{"scan.tif", "II*\x00\x08\x00\x00\x00", []string{"image/tiff"}},
		{"scan.tiff", "II*\x00\x08\x00\x00\x00", []string{"image/tiff"}},
		// Case-insensitivity and nested paths.
		{"assets/LOGO.SVG", svgBody, []string{"image/svg+xml"}},
		{"img/sub/Photo.PNG", "\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR", []string{"image/png"}},
		{"PIC.JPEG", "\xff\xd8\xff\xe0\x00\x10JFIF\x00", []string{"image/jpeg"}},
		// Portable fallback boundaries.
		{"blob.dat", "raw\x00bytes", []string{"application/octet-stream"}},
		{"notes.sandbinunknown", "plain text fallback\n", []string{"text/plain; charset=utf-8"}},
	} {
		if rec := put(t, h, base+want.path, "test-key", want.body); rec.Code != http.StatusCreated {
			t.Fatalf("PUT %s = %d, want %d; body %q", want.path, rec.Code, http.StatusCreated, rec.Body.String())
		}
		rec := get(t, h, base+want.path)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s = %d, want %d; body %q", want.path, rec.Code, http.StatusOK, rec.Body.String())
		}
		if ct := rec.Header().Get("Content-Type"); !slices.Contains(want.cts, ct) {
			t.Errorf("GET %s Content-Type = %q, want one of %q", want.path, ct, want.cts)
		}
		if got := rec.Body.String(); got != want.body {
			t.Errorf("GET %s body = %q, want %q", want.path, got, want.body)
		}
	}
}

// TestContentTypeOverridesAndWebTypes pins stdlib mime.TypeByExtension resolution for common
// web types, sandbin's explicit .md and .ansi ?raw=1 overrides, and the NUL-byte fallback
// for extensionless and unmapped paths.
func TestContentTypeOverridesAndWebTypes(t *testing.T) {
	h := newTestServer(t, "test-key")
	base := createTestBin(t, h, "test-key")

	for _, want := range []struct {
		path  string
		query string
		body  string
		ct    string
	}{
		// Common web types resolved via stdlib mime.TypeByExtension.
		{"data.json", "", "{\"ok\":true}\n", "application/json"},
		{"module.wasm", "", "\x00asm\x01\x00\x00\x00", "application/wasm"},
		{"doc.pdf", "", "%PDF-1.7\n\x00%%EOF\n", "application/pdf"},
		// Extensionless files fall back based on NUL bytes.
		{"README", "", "plain extensionless readme\n", "text/plain; charset=utf-8"},
		{"BIN", "", "\x7fELF\x00binary", "application/octet-stream"},
		// Truly unmapped extensions fall back based on NUL bytes.
		{"notes.sandbinunknown", "", "plain text with unknown ext\n", "text/plain; charset=utf-8"},
		{"raw.sandbinunknown", "", "raw\x00binary with unknown ext", "application/octet-stream"},
		// Sandbin overrides: .md ?raw=1 always stays text/plain; .ansi ?raw=1 uses the NUL-byte fallback.
		{"notes.md", "?raw=1", "# Heading\n", "text/plain; charset=utf-8"},
		{"text.ansi", "?raw=1", "\x1b[32mok\x1b[0m\n", "text/plain; charset=utf-8"},
		{"bin.ansi", "?raw=1", "\x1b[32mok\x00\x1b[0m", "application/octet-stream"},
	} {
		if rec := put(t, h, base+want.path, "test-key", want.body); rec.Code != http.StatusCreated {
			t.Fatalf("PUT %s = %d, want %d; body %q", want.path, rec.Code, http.StatusCreated, rec.Body.String())
		}
		target := want.path + want.query
		rec := get(t, h, base+target)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s = %d, want %d; body %q", target, rec.Code, http.StatusOK, rec.Body.String())
		}
		if ct := rec.Header().Get("Content-Type"); ct != want.ct {
			t.Errorf("GET %s Content-Type = %q, want %q", target, ct, want.ct)
		}
		if got := rec.Body.String(); got != want.body {
			t.Errorf("GET %s body = %q, want %q", target, got, want.body)
		}
	}
}

func TestPathTraversal(t *testing.T) {
	h := newTestServer(t, "test-key")
	base := createTestBin(t, h, "test-key")

	for _, bad := range []struct {
		path, want string
		// getFolder marks a single-trailing-slash path that PUT still rejects with 400
		// while GET treats it as a subfolder index.html lookup (covered by
		// TestSubfolderIndexHTML and TestGetMalformedTrailingSlashesStay400).
		getFolder bool
	}{
		{path: "../secret", want: "path must not escape the bin"},
		{path: "a/../../secret", want: "path must not contain ., .., // or a trailing slash"},
		{path: "a/../../x", want: "path must not contain ., .., // or a trailing slash"},
		{path: "..", want: "path must not escape the bin"},
		{path: "../other/page.html", want: "path must not escape the bin"}, // path.Clean leaves a leading .. alone
		{path: "./x", want: "path must not contain ., .., // or a trailing slash"},
		{path: "a//b", want: "path must not contain ., .., // or a trailing slash"},
		{path: "a/", want: "path must not contain ., .., // or a trailing slash", getFolder: true},
		{path: "a/\\b", want: "path may not contain backslashes"},
		{path: "/abs", want: "path must be relative"},
		{path: strings.Repeat("a/", 20) + "x", want: "path has too many segments"},
		{path: strings.Repeat("a", maxPathLen+1), want: "path too long"},
	} {
		rec := put(t, h, base+bad.path, "test-key", "x")
		if rec.Code != http.StatusBadRequest || rec.Body.String() != apiEnvelope(http.StatusBadRequest, bad.want) {
			t.Errorf("PUT %q = %d; body %q, want the %q envelope", bad.path, rec.Code, rec.Body.String(), bad.want)
		}
		if bad.getFolder {
			continue
		}
		rec = get(t, h, base+bad.path)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("GET %q = %d, want %d", bad.path, rec.Code, http.StatusBadRequest)
		}
	}
}

// postFrom POSTs /api/bins with no body — the empty request — from a fixed socket address; an
// empty apiKey omits the header.
func postFrom(t *testing.T, h http.Handler, remoteAddr, apiKey string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/bins", nil)
	req.RemoteAddr = remoteAddr
	if apiKey != "" {
		req.Header.Set("X-API-Key", apiKey)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

// putFrom PUTs under a bin from a fixed socket address; an empty apiKey omits the header.
func putFrom(t *testing.T, h http.Handler, remoteAddr, path, apiKey, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPut, path, strings.NewReader(body))
	req.RemoteAddr = remoteAddr
	if apiKey != "" {
		req.Header.Set("X-API-Key", apiKey)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

// getFrom GETs a path from a fixed socket address; an empty apiKey omits the header.
func getFrom(t *testing.T, h http.Handler, remoteAddr, path, apiKey string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.RemoteAddr = remoteAddr
	if apiKey != "" {
		req.Header.Set("X-API-Key", apiKey)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

// del DELETEs a path with the API key and returns the recorder.
func del(t *testing.T, h http.Handler, path, apiKey string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodDelete, path, nil)
	req.Header.Set("X-API-Key", apiKey)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

// delFrom DELETEs a path from a fixed socket address; an empty apiKey omits the header.
func delFrom(t *testing.T, h http.Handler, remoteAddr, path, apiKey string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodDelete, path, nil)
	req.RemoteAddr = remoteAddr
	if apiKey != "" {
		req.Header.Set("X-API-Key", apiKey)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

// delWithBody DELETEs a path while sending a body, which is the shape a DELETE must refuse.
func delWithBody(t *testing.T, h http.Handler, path, apiKey, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodDelete, path, strings.NewReader(body))
	req.Header.Set("X-API-Key", apiKey)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

// deletedBody is the JSON a DELETE answers: status:ok first, then the removed paths under a
// "deleted" key, with the same trailing newline the PATCH answer carries.
func deletedBody(t *testing.T, paths ...string) string {
	t.Helper()
	out, err := json.Marshal(struct {
		Status  string   `json:"status"`
		Deleted []string `json:"deleted"`
	}{"ok", paths})
	if err != nil {
		t.Fatalf("marshal the deleted body: %v", err)
	}
	return string(out) + "\n"
}

// retryAfter parses the recorder's Retry-After header.
func retryAfter(t *testing.T, rec *httptest.ResponseRecorder) int {
	t.Helper()
	value := rec.Header().Get("Retry-After")
	seconds, err := strconv.Atoi(value)
	if err != nil || seconds <= 0 {
		t.Fatalf("Retry-After = %q, want a positive whole number of seconds", value)
	}
	return seconds
}

// storedBlock reads the ip_blocks row for ip and reports the failure count and
// how long the stored block lasts, blocked_until minus updated_at.
func storedBlock(t *testing.T, s *server, ip string) (int, time.Duration) {
	t.Helper()
	var failures int
	var untilRaw, updatedRaw string
	err := s.store.db.QueryRow(`SELECT failures, blocked_until, updated_at FROM ip_blocks WHERE ip=?`, ip).
		Scan(&failures, &untilRaw, &updatedRaw)
	if err != nil {
		t.Fatalf("read ip_blocks row for %q: %v", ip, err)
	}
	until, err := time.Parse(time.RFC3339Nano, untilRaw)
	if err != nil {
		t.Fatalf("parse blocked_until %q: %v", untilRaw, err)
	}
	updated, err := time.Parse(time.RFC3339Nano, updatedRaw)
	if err != nil {
		t.Fatalf("parse updated_at %q: %v", updatedRaw, err)
	}
	return failures, until.Sub(updated)
}

func TestWrongKeyBlocksAddress(t *testing.T) {
	s := newTestServer(t, "test-key")

	rec := postFrom(t, s, "203.0.113.7:1234", "wrong")
	if rec.Code != http.StatusForbidden {
		t.Fatalf("first wrong key = %d, want %d; body %q", rec.Code, http.StatusForbidden, rec.Body.String())
	}
	if ra := rec.Header().Get("Retry-After"); ra != "" {
		t.Errorf("403 carries Retry-After %q, want none", ra)
	}
	if failures, dur := storedBlock(t, s, "203.0.113.7"); failures != 1 || dur != blockStep {
		t.Errorf("after the first failure = failures %d, block %v; want 1 failure, %v", failures, dur, blockStep)
	}

	// The address is now blocked, even with the correct key.
	rec = postFrom(t, s, "203.0.113.7:1234", "test-key")
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("blocked POST = %d, want %d; body %q", rec.Code, http.StatusTooManyRequests, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "too many bad API keys") {
		t.Errorf("429 body = %q, want the too many bad API keys message", rec.Body.String())
	}
	if failures, dur := storedBlock(t, s, "203.0.113.7"); failures != 2 || dur != 2*blockStep {
		t.Errorf("after a blocked attempt = failures %d, block %v; want 2 failures, %v", failures, dur, 2*blockStep)
	}
	ra1 := retryAfter(t, rec)
	if ra1 <= 1800-30 || ra1 > 1800 {
		t.Errorf("Retry-After = %d, want the first block's 1800 seconds less the elapsed time", ra1)
	}

	// Attempting while blocked escalates to the second block.
	rec = postFrom(t, s, "203.0.113.7:1234", "test-key")
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("second blocked POST = %d, want %d", rec.Code, http.StatusTooManyRequests)
	}
	ra2 := retryAfter(t, rec)
	if ra2 <= ra1 {
		t.Errorf("Retry-After went from %d to %d; the block must grow while hammered", ra1, ra2)
	}
	if failures, dur := storedBlock(t, s, "203.0.113.7"); failures != 3 || dur != 3*blockStep {
		t.Errorf("after the third failure = failures %d, block %v; want 3 failures, %v", failures, dur, 3*blockStep)
	}

	// An unrelated address is untouched by another one's block.
	if rec := postFrom(t, s, "198.51.100.9:1234", "test-key"); rec.Code != http.StatusCreated {
		t.Errorf("unrelated POST = %d, want %d; body %q", rec.Code, http.StatusCreated, rec.Body.String())
	}
}

func TestMissingAPIKeyCountsAsFailure(t *testing.T) {
	s := newTestServer(t, "test-key")

	rec := postFrom(t, s, "203.0.113.8:1234", "")
	if rec.Code != http.StatusForbidden {
		t.Fatalf("POST without the header = %d, want %d", rec.Code, http.StatusForbidden)
	}
	rec = postFrom(t, s, "203.0.113.8:1234", "")
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("second header-less POST = %d, want %d", rec.Code, http.StatusTooManyRequests)
	}
	if failures, dur := storedBlock(t, s, "203.0.113.8"); failures != 2 || dur != 2*blockStep {
		t.Errorf("missing headers = failures %d, block %v; want 2 failures, %v", failures, dur, 2*blockStep)
	}
}

func TestBlockedAddressKeepsGetService(t *testing.T) {
	s := newTestServer(t, "test-key")

	const addr = "198.51.100.5:1234"
	rec := postFrom(t, s, addr, "test-key")
	if rec.Code != http.StatusCreated {
		t.Fatalf("create bin = %d, want %d; body %q", rec.Code, http.StatusCreated, rec.Body.String())
	}
	base := createdBin(t, rec).URL
	if rec := putFrom(t, s, addr, base+"notes.md", "test-key", "# Notes"); rec.Code != http.StatusCreated {
		t.Fatalf("PUT notes.md = %d, want %d", rec.Code, http.StatusCreated)
	}

	// One bad key blocks the address from writes.
	if rec := postFrom(t, s, addr, "wrong"); rec.Code != http.StatusForbidden {
		t.Fatalf("wrong key = %d, want %d", rec.Code, http.StatusForbidden)
	}

	// GETs stay open for the blocked address, even with a wrong key attached.
	rec = getFrom(t, s, addr, base, "wrong")
	if rec.Code != http.StatusOK {
		t.Errorf("blocked GET listing = %d, want %d", rec.Code, http.StatusOK)
	} else if !strings.Contains(rec.Body.String(), "notes.md") {
		t.Errorf("listing = %q, want it to list notes.md", rec.Body.String())
	}
	// ?raw=1 reads the file whole past the preview shell the GET now answers.
	if rec := getFrom(t, s, addr, base+"notes.md?raw=1", ""); rec.Code != http.StatusOK || rec.Body.String() != "# Notes" {
		t.Errorf("blocked GET file = %d, body %q; want 200 and the stored body", rec.Code, rec.Body.String())
	}
	// A GET never charges, so the row still holds exactly one failure.
	if failures, dur := storedBlock(t, s, "198.51.100.5"); failures != 1 || dur != blockStep {
		t.Errorf("GETs charged the block = failures %d, block %v; want 1 failure, %v", failures, dur, blockStep)
	}

	// The blocked write is refused with an honest wait.
	rec = putFrom(t, s, addr, base+"other.md", "test-key", "x")
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("blocked PUT = %d, want %d", rec.Code, http.StatusTooManyRequests)
	}
	if ra := retryAfter(t, rec); ra <= 1800-30 || ra > 1800 {
		t.Errorf("blocked PUT Retry-After = %d, want about 1800", ra)
	}
}

func TestPutFailureEscalates(t *testing.T) {
	s := newTestServer(t, "test-key")
	base := createTestBin(t, s, "test-key")

	const addr = "198.51.100.6:1234"
	rec := putFrom(t, s, addr, base+"page.html", "wrong", "x")
	if rec.Code != http.StatusForbidden {
		t.Fatalf("PUT with wrong key = %d, want %d", rec.Code, http.StatusForbidden)
	}
	if failures, dur := storedBlock(t, s, "198.51.100.6"); failures != 1 || dur != blockStep {
		t.Errorf("PUT failure = failures %d, block %v; want 1 failure, %v", failures, dur, blockStep)
	}

	rec = putFrom(t, s, addr, base+"page.html", "wrong", "x")
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("blocked PUT = %d, want %d", rec.Code, http.StatusTooManyRequests)
	}
	ra1 := retryAfter(t, rec)
	if ra1 <= 1800-30 || ra1 > 1800 {
		t.Errorf("Retry-After = %d, want about 1800", ra1)
	}

	rec = putFrom(t, s, addr, base+"page.html", "wrong", "x")
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("hammered PUT = %d, want %d", rec.Code, http.StatusTooManyRequests)
	}
	ra2 := retryAfter(t, rec)
	if ra2 <= ra1 {
		t.Errorf("PUT Retry-After went from %d to %d; want it to grow", ra1, ra2)
	}
	if failures, dur := storedBlock(t, s, "198.51.100.6"); failures != 3 || dur != 3*blockStep {
		t.Errorf("after three PUT failures = failures %d, block %v; want 3 failures, %v", failures, dur, 3*blockStep)
	}
}

func TestBlockSurvivesRestart(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "sandbin.db")
	store, err := openStore(dbPath)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	s := &server{store: store, apiKey: []byte("test-key")}
	if rec := postFrom(t, s, "203.0.113.9:1234", "wrong"); rec.Code != http.StatusForbidden {
		t.Fatalf("first wrong key = %d, want %d", rec.Code, http.StatusForbidden)
	}
	if err := store.Close(); err != nil {
		t.Fatalf("close store: %v", err)
	}

	restarted, err := openStore(dbPath)
	if err != nil {
		t.Fatalf("reopen store: %v", err)
	}
	t.Cleanup(func() { restarted.Close() })
	s2 := &server{store: restarted, apiKey: []byte("test-key")}

	rec := postFrom(t, s2, "203.0.113.9:1234", "test-key")
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("POST after a restart = %d, want %d; body %q", rec.Code, http.StatusTooManyRequests, rec.Body.String())
	}
	if ra := retryAfter(t, rec); ra <= 1800-30 || ra > 1800 {
		t.Errorf("Retry-After after the restart = %d, want about 1800", ra)
	}
}

func TestForgedXFFFromPublicAddress(t *testing.T) {
	s := newTestServer(t, "test-key")

	req := httptest.NewRequest(http.MethodPost, "/api/bins", nil)
	req.RemoteAddr = "8.8.8.8:1234"
	req.Header.Set("X-Forwarded-For", "198.51.100.4")
	req.Header.Set("X-API-Key", "wrong")
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("forged-XFF POST = %d, want %d", rec.Code, http.StatusForbidden)
	}
	if _, blocked := s.store.IsBlocked("8.8.8.8", time.Now()); !blocked {
		t.Errorf("8.8.8.8 not charged although it held the socket")
	}
	if _, blocked := s.store.IsBlocked("198.51.100.4", time.Now()); blocked {
		t.Errorf("198.51.100.4 blocked although it only appeared in a forged header")
	}

	// Rotating forged headers cannot buy a fresh identity.
	req = httptest.NewRequest(http.MethodPost, "/api/bins", nil)
	req.RemoteAddr = "8.8.8.8:1234"
	req.Header.Set("X-Forwarded-For", "198.51.100.99")
	req.Header.Set("X-API-Key", "test-key")
	rec = httptest.NewRecorder()
	s.ServeHTTP(rec, req)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("second POST from 8.8.8.8 = %d, want %d", rec.Code, http.StatusTooManyRequests)
	}
	retryAfter(t, rec)

	// The address named in the forged header is unaffected.
	if rec := postFrom(t, s, "198.51.100.4:1234", "test-key"); rec.Code != http.StatusCreated {
		t.Errorf("POST from the named address = %d, want %d", rec.Code, http.StatusCreated)
	}
}

func TestLocalProxyXFFChargesRightmost(t *testing.T) {
	s := newTestServer(t, "test-key")

	req := httptest.NewRequest(http.MethodPost, "/api/bins", nil)
	req.RemoteAddr = "127.0.0.1:1234"
	req.Header.Set("X-Forwarded-For", "203.0.113.7, 198.51.100.4")
	req.Header.Set("X-API-Key", "wrong")
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("local-proxy POST = %d, want %d", rec.Code, http.StatusForbidden)
	}
	if _, blocked := s.store.IsBlocked("198.51.100.4", time.Now()); !blocked {
		t.Errorf("198.51.100.4 not charged, although it is the rightmost X-Forwarded-For entry")
	}
	if _, blocked := s.store.IsBlocked("203.0.113.7", time.Now()); blocked {
		t.Errorf("203.0.113.7 charged, although only the rightmost header entry is believed")
	}
	if _, blocked := s.store.IsBlocked("127.0.0.1", time.Now()); blocked {
		t.Errorf("127.0.0.1 charged, although the header made it a proxy hop")
	}

	// The proxy address itself is a different identity and stays allowed.
	if rec := postFrom(t, s, "127.0.0.1:1234", "test-key"); rec.Code != http.StatusCreated {
		t.Errorf("header-less POST from 127.0.0.1 = %d, want %d; body %q", rec.Code, http.StatusCreated, rec.Body.String())
	}
}

// TestTrustedProxyChargesHeaderAddress is the lockout asserted end to end through a
// configured public proxy: one wrong key from a header-named address blocks that
// address, not the proxy, and the proxy itself keeps working.
func TestTrustedProxyChargesHeaderAddress(t *testing.T) {
	proxies, err := loadTrustedProxies("198.51.100.0/24", "")
	if err != nil {
		t.Fatalf("loadTrustedProxies: %v", err)
	}
	s := newTestServer(t, "test-key")
	s.trustedProxies = proxies

	req := httptest.NewRequest(http.MethodPost, "/api/bins", nil)
	req.RemoteAddr = "198.51.100.9:43210" // a socket inside the trusted range
	req.Header.Set("X-Forwarded-For", "203.0.113.9")
	req.Header.Set("X-API-Key", "wrong")
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("wrong key behind the trusted proxy = %d, want %d; body %q", rec.Code, http.StatusForbidden, rec.Body.String())
	}
	if failures, dur := storedBlock(t, s, "203.0.113.9"); failures != 1 || dur != blockStep {
		t.Errorf("charged address = failures %d, block %v; want 1 failure, %v", failures, dur, blockStep)
	}
	if _, blocked := s.store.IsBlocked("198.51.100.9", time.Now()); blocked {
		t.Errorf("the proxy socket 198.51.100.9 was blocked, although its header named 203.0.113.9")
	}

	// The blocked client address is refused even behind the proxy, and hammering escalates.
	req = httptest.NewRequest(http.MethodPost, "/api/bins", nil)
	req.RemoteAddr = "198.51.100.9:43210"
	req.Header.Set("X-Forwarded-For", "203.0.113.9")
	req.Header.Set("X-API-Key", "test-key")
	rec = httptest.NewRecorder()
	s.ServeHTTP(rec, req)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("the blocked client behind the proxy = %d, want %d; body %q", rec.Code, http.StatusTooManyRequests, rec.Body.String())
	}
	if ra := retryAfter(t, rec); ra <= 1800-30 || ra > 1800 {
		t.Errorf("Retry-After = %d, want about 1800", ra)
	}

	// The proxy socket is a different identity and still works behind its own proxy.
	if rec := postFrom(t, s, "198.51.100.9:9999", "test-key"); rec.Code != http.StatusCreated {
		t.Errorf("header-less POST from the proxy socket = %d, want %d; body %q", rec.Code, http.StatusCreated, rec.Body.String())
	}
}

// TestUntrustedPublicSocketChargesSocket keeps the plan 0003 outcome asserted for the
// same request shape when the range is not configured: the header never moves the penalty.
func TestUntrustedPublicSocketChargesSocket(t *testing.T) {
	s := newTestServer(t, "test-key") // no trusted proxies configured at all

	req := httptest.NewRequest(http.MethodPost, "/api/bins", nil)
	req.RemoteAddr = "198.51.100.9:43210"
	req.Header.Set("X-Forwarded-For", "203.0.113.9")
	req.Header.Set("X-API-Key", "wrong")
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("wrong key from an untrusted public socket = %d, want %d", rec.Code, http.StatusForbidden)
	}
	if failures, dur := storedBlock(t, s, "198.51.100.9"); failures != 1 || dur != blockStep {
		t.Errorf("charged socket = failures %d, block %v; want 1 failure, %v", failures, dur, blockStep)
	}
	if _, blocked := s.store.IsBlocked("203.0.113.9", time.Now()); blocked {
		t.Errorf("203.0.113.9 was blocked, although it only appeared in an untrusted header")
	}

	// Rotating the header cannot buy the socket a fresh identity.
	req = httptest.NewRequest(http.MethodPost, "/api/bins", nil)
	req.RemoteAddr = "198.51.100.9:43210"
	req.Header.Set("X-Forwarded-For", "203.0.113.99")
	req.Header.Set("X-API-Key", "test-key")
	rec = httptest.NewRecorder()
	s.ServeHTTP(rec, req)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("second POST from the same socket = %d, want %d", rec.Code, http.StatusTooManyRequests)
	}
	retryAfter(t, rec)
}

// storedBinCount counts the rows of bins, which is how the refused-creation tests prove no
// bin was made behind the refusal.
func storedBinCount(t *testing.T, s *server) int {
	t.Helper()
	var count int
	if err := s.store.db.QueryRow(`SELECT COUNT(*) FROM bins`).Scan(&count); err != nil {
		t.Fatalf("count bins: %v", err)
	}
	return count
}

// storedMeta reads back the metadata a bin holds, so every metadata test can say what the
// row actually says after the request it just made.
func storedMeta(t *testing.T, s *server, base string) (string, string) {
	t.Helper()
	bin, ok, err := s.store.GetBin(strings.Trim(base, "/"))
	if err != nil || !ok {
		t.Fatalf("GetBin(%q) = ok %v, err %v", base, ok, err)
	}
	return bin.Title, bin.Description
}

func TestPostBinMetadata(t *testing.T) {
	s := newTestServer(t, "test-key")

	base := createTestBinWithMetadata(t, s, "test-key", "Test report", "findings of the audit")
	if title, description := storedMeta(t, s, base); title != "Test report" || description != "findings of the audit" {
		t.Errorf("stored metadata = %q / %q, want the fields the POST body carried", title, description)
	}

	// A bin whose body names neither field is the same bin as ever: empty metadata.
	plain := createTestBin(t, s, "test-key")
	if title, description := storedMeta(t, s, plain); title != "" || description != "" {
		t.Errorf("metadata of a bin with no fields = %q / %q, want both empty", title, description)
	}
}

// TestPostRefusesBadMetadata is the cap and the single-line rule at creation: a refusal
// answers 400 with the wording the README carries, and no bin is created.
func TestPostRefusesBadMetadata(t *testing.T) {
	s := newTestServer(t, "test-key")
	before := storedBinCount(t, s)

	for _, bad := range []struct {
		title, description, want string
	}{
		{strings.Repeat("t", maxTitleBytes+1), "", apiEnvelope(400, "title over 200 bytes")},
		// 101 two-byte characters are 202 bytes, so the cap counts bytes and not characters.
		{strings.Repeat("é", maxTitleBytes/2+1), "", apiEnvelope(400, "title over 200 bytes")},
		{"", strings.Repeat("d", maxDescriptionBytes+1), apiEnvelope(400, "description over 2000 bytes")},
		{"a\nb", "", apiEnvelope(400, "title may not contain control characters")},
		{"a\tb", "", apiEnvelope(400, "title may not contain control characters")},
		{"a\x7fb", "", apiEnvelope(400, "title may not contain control characters")},
		{"fine title", "a\nb", apiEnvelope(400, "description may not contain control characters")},
	} {
		rec := postAPIBins(t, s, "", "test-key", createBodyJSON(t, bad.title, bad.description, ""))
		if rec.Code != http.StatusBadRequest {
			t.Errorf("POST with title %q / description %q = %d, want %d; body %q",
				bad.title, bad.description, rec.Code, http.StatusBadRequest, rec.Body.String())
			continue
		}
		if got := rec.Body.String(); got != bad.want {
			t.Errorf("POST with title %q body = %q, want %q", bad.title, got, bad.want)
		}
	}

	if after := storedBinCount(t, s); after != before {
		t.Errorf("bins after the refusals = %d, want the same %d as before", after, before)
	}

	// Exactly at the cap is accepted.
	if base := createTestBinWithMetadata(t, s, "test-key",
		strings.Repeat("t", maxTitleBytes), strings.Repeat("d", maxDescriptionBytes)); storedBinCount(t, s) != before+1 {
		t.Errorf("bins after a bin at the cap = %d, want %d", storedBinCount(t, s), before+1)
	} else if title, description := storedMeta(t, s, base); title == "" || description == "" {
		t.Errorf("metadata at the cap = %d / %d bytes, want both stored", len(title), len(description))
	}
}

// TestPatchBinMetadataCombinations is the semantics table: for each body on its own, a given
// field replaces, an absent one leaves, an empty value clears. The json answer is the row as
// it now stands, read back after every PATCH.
func TestPatchBinMetadataCombinations(t *testing.T) {
	s := newTestServer(t, "test-key")
	base := createTestBinWithMetadata(t, s, "test-key", "first title", "first description")
	hash := strings.Trim(base, "/")
	const addr = "198.51.100.11:1234"

	for i, tc := range []struct {
		body                       string
		wantTitle, wantDescription string
	}{
		// No field given: nothing changes.
		{`{}`, "first title", "first description"},
		// One field replaces its value and says nothing about the other.
		{`{"title":"second title"}`, "second title", "first description"},
		{`{"description":"second description"}`, "second title", "second description"},
		{`{"title":"third title","description":"third description"}`, "third title", "third description"},
		// An empty value clears its field and leaves the other alone.
		{`{"title":""}`, "", "third description"},
		{`{"description":""}`, "", ""},
		// A cleared field stays cleared when the next PATCH does not mention it.
		{`{"title":"fourth title"}`, "fourth title", ""},
	} {
		rec := patchBinsJSON(t, s, addr, "/api/bins/"+hash, "test-key", tc.body, "", "")
		if rec.Code != http.StatusOK {
			t.Fatalf("PATCH #%d body %s = %d, want %d; body %q", i+1, tc.body, rec.Code, http.StatusOK, rec.Body.String())
		}
		if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
			t.Errorf("PATCH #%d Content-Type = %q, want application/json", i+1, ct)
		}
		answer := readBinAnswer(t, rec)
		if answer.Title != tc.wantTitle || answer.Description != tc.wantDescription {
			t.Errorf("PATCH #%d answer metadata = %q / %q, want %q / %q",
				i+1, answer.Title, answer.Description, tc.wantTitle, tc.wantDescription)
		}
		if title, description := storedMeta(t, s, base); title != tc.wantTitle || description != tc.wantDescription {
			t.Errorf("after PATCH #%d: stored metadata = %q / %q, want %q / %q",
				i+1, title, description, tc.wantTitle, tc.wantDescription)
		}
	}
}

func TestPatchUnknownBinAndSubPath(t *testing.T) {
	s := newTestServer(t, "test-key")
	base := createTestBin(t, s, "test-key")
	hash := strings.Trim(base, "/")

	rec := patchBinsJSON(t, s, "198.51.100.12:1234", "/api/bins/deadbeef", "test-key", `{"title":"x"}`, "", "")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("PATCH unknown bin = %d, want %d; body %q", rec.Code, http.StatusNotFound, rec.Body.String())
	}

	// The old header spelling retires with patchBin: the bin base and a sub path under it
	// answer the plain 405 the router gives every method it does not name there.
	for _, p := range []string{base, base + "page.html"} {
		rec := patchBinsJSON(t, s, "198.51.100.12:1234", p, "test-key", "", "", "")
		if rec.Code != http.StatusMethodNotAllowed {
			t.Errorf("PATCH %s = %d, want %d", p, rec.Code, http.StatusMethodNotAllowed)
		}
	}

	// A JSON PATCH stores no file: the bin's files stay as they were.
	if rec := patchBinsJSON(t, s, "198.51.100.12:1234", "/api/bins/"+hash, "test-key", `{"title":"a title"}`, "", ""); rec.Code != http.StatusOK {
		t.Fatalf("PATCH with a body = %d, want %d; body %q", rec.Code, http.StatusOK, rec.Body.String())
	}
	files, err := s.store.ListFiles(hash)
	if err != nil {
		t.Fatalf("ListFiles: %v", err)
	}
	if len(files) != 0 {
		t.Errorf("the PATCH body left %d files behind, want none", len(files))
	}
}

// TestPatchOverLongMetadataChangesNothing is the PATCH half of the cap: the refusal is a 400
// and the row keeps what it already held.
func TestPatchOverLongMetadataChangesNothing(t *testing.T) {
	s := newTestServer(t, "test-key")
	base := createTestBinWithMetadata(t, s, "test-key", "kept title", "kept description")
	hash := strings.Trim(base, "/")

	rec := patchBinsJSON(t, s, "198.51.100.14:1234", "/api/bins/"+hash, "test-key",
		`{"title":"`+strings.Repeat("t", maxTitleBytes+1)+`","description":"`+strings.Repeat("d", maxDescriptionBytes+1)+`"}`, "", "")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("PATCH with over-long metadata = %d, want %d; body %q", rec.Code, http.StatusBadRequest, rec.Body.String())
	}
	if got := rec.Body.String(); got != apiEnvelope(400, "title over 200 bytes") {
		t.Errorf("body = %q, want the title refusal envelope", got)
	}

	rec = patchBinsJSON(t, s, "198.51.100.14:1234", "/api/bins/"+hash, "test-key", `{"title":"a\nnewline"}`, "", "")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("PATCH with a control character = %d, want %d; body %q", rec.Code, http.StatusBadRequest, rec.Body.String())
	}
	if got := rec.Body.String(); got != apiEnvelope(400, "title may not contain control characters") {
		t.Errorf("body = %q, want the control character refusal envelope", got)
	}

	if title, description := storedMeta(t, s, base); title != "kept title" || description != "kept description" {
		t.Errorf("stored metadata after the refusals = %q / %q, want the stored values unchanged", title, description)
	}
}

// TestPatchWrongKeyChargesTheAddress keeps the lockout rules for PATCH exactly what they are
// for POST and PUT: one bad key is a charged 403, a blocked attempt is a charged 429, and
// neither writes anything.
func TestPatchWrongKeyChargesTheAddress(t *testing.T) {
	s := newTestServer(t, "test-key")
	base := createTestBinWithMetadata(t, s, "test-key", "kept title", "kept description")
	hash := strings.Trim(base, "/")
	const addr = "203.0.113.20:1234"

	rec := patchBinsJSON(t, s, addr, "/api/bins/"+hash, "wrong", `{"title":"written?"}`, "", "")
	if rec.Code != http.StatusForbidden {
		t.Fatalf("PATCH with a wrong key = %d, want %d; body %q", rec.Code, http.StatusForbidden, rec.Body.String())
	}
	if failures, dur := storedBlock(t, s, "203.0.113.20"); failures != 1 || dur != blockStep {
		t.Errorf("after a PATCH failure = failures %d, block %v; want 1 failure, %v", failures, dur, blockStep)
	}

	rec = patchBinsJSON(t, s, addr, "/api/bins/"+hash, "test-key", `{"title":"written?"}`, "", "")
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("PATCH from the blocked address = %d, want %d; body %q", rec.Code, http.StatusTooManyRequests, rec.Body.String())
	}
	if failures, dur := storedBlock(t, s, "203.0.113.20"); failures != 2 || dur != 2*blockStep {
		t.Errorf("after a blocked PATCH = failures %d, block %v; want 2 failures, %v", failures, dur, 2*blockStep)
	}
	retryAfter(t, rec)

	rec = patchBinsJSON(t, s, addr, "/api/bins/"+hash, "test-key", `{"title":"written?"}`, "", "")
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("hammered PATCH = %d, want %d", rec.Code, http.StatusTooManyRequests)
	}
	if failures, dur := storedBlock(t, s, "203.0.113.20"); failures != 3 || dur != 3*blockStep {
		t.Errorf("after three PATCH failures = failures %d, block %v; want 3 failures, %v", failures, dur, 3*blockStep)
	}

	if title, description := storedMeta(t, s, base); title != "kept title" || description != "kept description" {
		t.Errorf("stored metadata after the charged refusals = %q / %q, want it unchanged", title, description)
	}
}

// TestPatchProtectedBinChargesNothing verifies PATCH /api/bins/{hash} on a protected bin
// works with X-API-Key alone and does not touch the IP block table.
func TestPatchProtectedBinChargesNothing(t *testing.T) {
	s := newTestServer(t, "test-key")
	base := createTestBinWithPassword(t, s, "sesame")
	hash := strings.Trim(base, "/")
	const addr = "198.51.100.13:1234"

	rec := patchBinsJSON(t, s, addr, "/api/bins/"+hash, "test-key", `{"title":"quiet title"}`, "", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("PATCH without the bin password = %d, want %d; body %q", rec.Code, http.StatusOK, rec.Body.String())
	}
	answer := readBinAnswer(t, rec)
	if answer.Title != "quiet title" || answer.Description != "" {
		t.Errorf("answer metadata = %q / %q, want the resulting row", answer.Title, answer.Description)
	}
	if _, ok := ipBlockRow(t, s.store, "198.51.100.13"); ok {
		t.Errorf("the working PATCH charged 198.51.100.13, want no row in ip_blocks")
	}
}

func TestHeadFile(t *testing.T) {
	s := newTestServer(t, "test-key")
	base := createTestBin(t, s, "test-key")

	put(t, s, base+"hello.txt", "test-key", "hello world")
	put(t, s, base+"notes.md", "test-key", "# Title\n")
	put(t, s, base+"blob.bin", "test-key", "a\x00b")

	for _, tc := range []struct {
		path   string
		wantCT string
		wantCL string
	}{
		{"hello.txt", "text/plain; charset=utf-8", "11"},
		{"notes.md?raw=1", "text/plain; charset=utf-8", "8"},
		{"blob.bin", "application/octet-stream", "3"},
	} {
		req := httptest.NewRequest(http.MethodHead, base+tc.path, nil)
		rec := httptest.NewRecorder()
		s.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("HEAD %s = %d, want 200", tc.path, rec.Code)
		}
		if ct := rec.Header().Get("Content-Type"); ct != tc.wantCT {
			t.Errorf("HEAD %s Content-Type = %q, want %q", tc.path, ct, tc.wantCT)
		}
		if cl := rec.Header().Get("Content-Length"); cl != tc.wantCL {
			t.Errorf("HEAD %s Content-Length = %q, want %q", tc.path, cl, tc.wantCL)
		}
		if rec.Body.Len() != 0 {
			t.Errorf("HEAD %s body = %q, want empty", tc.path, rec.Body.String())
		}
	}

	// HEAD on rendered .md preview matches GET's Content-Type and Content-Length without body.
	getReq := httptest.NewRequest(http.MethodGet, base+"notes.md", nil)
	getRec := httptest.NewRecorder()
	s.ServeHTTP(getRec, getReq)
	headReq := httptest.NewRequest(http.MethodHead, base+"notes.md", nil)
	headRec := httptest.NewRecorder()
	s.ServeHTTP(headRec, headReq)
	if headRec.Code != http.StatusOK {
		t.Fatalf("HEAD notes.md = %d, want 200", headRec.Code)
	}
	if headRec.Header().Get("Content-Type") != "text/html; charset=utf-8" {
		t.Errorf("HEAD notes.md Content-Type = %q, want text/html; charset=utf-8", headRec.Header().Get("Content-Type"))
	}
	if headRec.Header().Get("Content-Length") != strconv.Itoa(getRec.Body.Len()) {
		t.Errorf("HEAD notes.md Content-Length = %q, want %d", headRec.Header().Get("Content-Length"), getRec.Body.Len())
	}
	if headRec.Body.Len() != 0 {
		t.Errorf("HEAD notes.md body = %q, want empty", headRec.Body.String())
	}

	// HEAD on protected bin without Basic Auth returns 401.
	protBase := createTestBinWithPassword(t, s, "sesame")
	put(t, s, protBase+"secret.txt", "test-key", "top secret")
	protReq := httptest.NewRequest(http.MethodHead, protBase+"secret.txt", nil)
	protRec := httptest.NewRecorder()
	s.ServeHTTP(protRec, protReq)
	if protRec.Code != http.StatusUnauthorized {
		t.Errorf("HEAD protected without Basic = %d, want 401", protRec.Code)
	}
}

// TestGetBinBaseNoMetadataHeaders is ruling R1's handler-side pin: the metadata headers retire
// with patchBin, on the raw index.html branch as well as the listing one — a bin page shows its
// title and description in the body only, and a sub-path GET carries neither.
func TestGetBinBaseNoMetadataHeaders(t *testing.T) {
	s := newTestServer(t, "test-key")
	base := createTestBinWithMetadata(t, s, "test-key", "Test report", "findings of the audit")

	rec := get(t, s, base)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET the bin base = %d, want %d; body %q", rec.Code, http.StatusOK, rec.Body.String())
	}
	if body := rec.Body.String(); !strings.Contains(body, "Test report") || !strings.Contains(body, "findings of the audit") {
		t.Errorf("the listing does not show the stored title/description:\n%s", body)
	}
	if got := rec.Header().Get("X-Bin-Title"); got != "" {
		t.Errorf("X-Bin-Title = %q, want no metadata header on a bin page", got)
	}
	if got := rec.Header().Get("X-Bin-Description"); got != "" {
		t.Errorf("X-Bin-Description = %q, want no metadata header on a bin page", got)
	}

	if rec := put(t, s, base+"notes.md", "test-key", "# Notes"); rec.Code != http.StatusCreated {
		t.Fatalf("PUT notes.md = %d, want %d", rec.Code, http.StatusCreated)
	}
	rec = get(t, s, base+"notes.md")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET notes.md = %d, want %d", rec.Code, http.StatusOK)
	}
	if got := rec.Header().Get("X-Bin-Title"); got != "" {
		t.Errorf("X-Bin-Title on a sub path = %q, want no metadata there", got)
	}
	if got := rec.Header().Get("X-Bin-Description"); got != "" {
		t.Errorf("X-Bin-Description on a sub path = %q, want no metadata there", got)
	}

	// The raw index.html shortcut keeps the page verbatim and adds no headers either.
	if rec := put(t, s, base+"index.html", "test-key", "<h1>Custom index</h1>"); rec.Code != http.StatusCreated {
		t.Fatalf("PUT index.html = %d, want %d", rec.Code, http.StatusCreated)
	}
	rec = get(t, s, base)
	if got := rec.Body.String(); got != "<h1>Custom index</h1>" {
		t.Errorf("body of the raw index.html = %q, want it served unmodified", got)
	}
	if got := rec.Header().Get("X-Bin-Title"); got != "" {
		t.Errorf("X-Bin-Title on the raw index.html = %q, want it absent", got)
	}

	// Empty metadata sends no header, on either branch.
	plain := createTestBin(t, s, "test-key")
	rec = get(t, s, plain) // the listing branch
	if got := rec.Header().Get("X-Bin-Title"); got != "" {
		t.Errorf("X-Bin-Title of a bin with no title = %q, want it absent", got)
	}
	if got := rec.Header().Get("X-Bin-Description"); got != "" {
		t.Errorf("X-Bin-Description of a bin with no description = %q, want it absent", got)
	}
	if rec := put(t, s, plain+"index.html", "test-key", "<p>x</p>"); rec.Code != http.StatusCreated {
		t.Fatalf("PUT the plain bin's index.html = %d, want %d", rec.Code, http.StatusCreated)
	}
	rec = get(t, s, plain) // the raw index.html branch
	if got := rec.Body.String(); got != "<p>x</p>" {
		t.Errorf("body = %q, want the stored index.html verbatim", got)
	}
	if got := rec.Header().Get("X-Bin-Title"); got != "" {
		t.Errorf("X-Bin-Title on a plain bin's raw index.html = %q, want it absent", got)
	}
	if got := rec.Header().Get("X-Bin-Description"); got != "" {
		t.Errorf("X-Bin-Description on a plain bin's raw index.html = %q, want it absent", got)
	}
}

// TestListingShowsBinMetadata compares each listing body byte for byte: a bin with nothing to
// say is listed exactly as it was listed before metadata existed, and a bin with metadata gains
// one styled paragraph above an otherwise unchanged file list.
func TestListingShowsBinMetadata(t *testing.T) {
	s := newTestServer(t, "test-key")

	const head = "<!doctype html>\n<meta charset=\"utf-8\">\n"
	const style = "<style>.bin-meta{color:#555;margin:0 0 1em}</style>\n"
	for _, tc := range []struct {
		title, description string
		meta               string // the HTML the listing must carry, empty for no paragraph
	}{
		{
			`x" onload="y`,
			"<script>alert(1)</script> & ünïcödé",
			"<strong>x&#34; onload=&#34;y</strong><br>&lt;script&gt;alert(1)&lt;/script&gt; &amp; ünïcödé",
		},
		{"Just a title", "", "<strong>Just a title</strong>"},
		{"", "Just a description", "Just a description"},
		{"", "", ""},
	} {
		base := createTestBinWithMetadata(t, s, "test-key", tc.title, tc.description)
		rec := get(t, s, base)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET the listing of bin %q = %d, want %d", base, rec.Code, http.StatusOK)
		}
		if ct := rec.Header().Get("Content-Type"); ct != "text/html; charset=utf-8" {
			t.Errorf("listing Content-Type = %q, want text/html; charset=utf-8", ct)
		}

		want := head + "<title>/%s/</title>\n<h1>/%s/</h1>\n"
		if tc.meta != "" {
			want += style + "<p class=\"bin-meta\">" + tc.meta + "</p>\n"
		}
		want += "<p>empty bin</p>\n"
		want = fmt.Sprintf(want, strings.Trim(base, "/"), strings.Trim(base, "/"))
		if got := rec.Body.String(); got != want {
			t.Errorf("listing of bin %q with metadata %q / %q =\n%q\nwant\n%q", base, tc.title, tc.description, got, want)
		}
	}

	// The quote-shaped title reaches the page as text, never as markup.
	base := createTestBinWithMetadata(t, s, "test-key", `x" onload="y`, "")
	if body := get(t, s, base).Body.String(); strings.Contains(body, `<h1>x" onload="y</h1>`) {
		t.Errorf("listing let a quote shape markup:\n%s", body)
	}

	// Above the file list, and the file list itself keeps the rows it always had.
	messy := createTestBinWithMetadata(t, s, "test-key", "Button grid", "A grid of pressable <buttons>")
	plain := createTestBinWithMetadata(t, s, "test-key", "", "")
	for _, bin := range []string{messy, plain} {
		rec := put(t, s, bin+"a.html", "test-key", "<p>a</p>")
		if rec.Code != http.StatusCreated {
			t.Fatalf("PUT a.html into %q = %d, want %d", bin, rec.Code, http.StatusCreated)
		}
	}
	messyBody := get(t, s, messy).Body.String()
	plainBody := get(t, s, plain).Body.String()
	// The rows are compared without their timestamps, which are written per PUT.
	rows := func(body string) []string {
		var out []string
		for _, line := range strings.Split(body, "\n") {
			if i := strings.Index(line, "<li>"); i >= 0 {
				out = append(out, strings.SplitN(line[i:], " (", 2)[0])
			}
		}
		return out
	}
	if got, want := fmt.Sprint(rows(messyBody)), fmt.Sprint(rows(plainBody)); got != want {
		t.Errorf("listed rows with metadata = %s, want the rows without it: %s", got, want)
	}
	if !strings.Contains(messyBody, "<p class=\"bin-meta\"><strong>Button grid</strong><br>A grid of pressable &lt;buttons&gt;</p>\n") {
		t.Errorf("listing carries no metadata paragraph:\n%s", messyBody)
	}
	if strings.Index(messyBody, "bin-meta") > strings.Index(messyBody, "<ul>") {
		t.Errorf("metadata paragraph does not come before the file list:\n%s", messyBody)
	}
}

// postAPIKeyFrom POSTs /api/key from a fixed socket address; an empty apiKey omits the header.
func postAPIKeyFrom(t *testing.T, h http.Handler, remoteAddr, apiKey string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/key", nil)
	req.RemoteAddr = remoteAddr
	if apiKey != "" {
		req.Header.Set("X-API-Key", apiKey)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

// TestAPIKeyAnswersOKBody is the key check's happy path: the correct key answers
// 200 with {"status":"ok"}, and a correct call creates no bin and charges nothing.
func TestAPIKeyAnswersOKBody(t *testing.T) {
	s := newTestServer(t, "test-key")

	rec := postAPIKeyFrom(t, s, "198.51.100.21:1234", "test-key")
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/key with the correct key = %d, want %d; body %q", rec.Code, http.StatusOK, rec.Body.String())
	}
	if got := rec.Body.String(); got != "{\"status\":\"ok\"}\n" {
		t.Errorf("200 body = %q, want {\"status\":\"ok\"} with its trailing newline", got)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
		t.Errorf("Content-Type = %q, want application/json on the 200", ct)
	}
	if _, ok := ipBlockRow(t, s.store, "198.51.100.21"); ok {
		t.Errorf("a key-correct /api/key charged 198.51.100.21, want no row in ip_blocks")
	}
	if count := storedBinCount(t, s); count != 0 {
		t.Errorf("bins = %d, want /api/key to create no bin", count)
	}
}

// TestAPIKeyWrongKeyChargesTheAddress keeps the lockout rules for /api/key exactly
// what they are for POST /: one wrong or missing key is a charged 403, an attempt while
// blocked is a charged 429 with a Retry-After, and hammering walks the penalty up.
func TestAPIKeyWrongKeyChargesTheAddress(t *testing.T) {
	s := newTestServer(t, "test-key")

	rec := postAPIKeyFrom(t, s, "203.0.113.21:1234", "wrong")
	if rec.Code != http.StatusForbidden {
		t.Fatalf("wrong key = %d, want %d; body %q", rec.Code, http.StatusForbidden, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "invalid API key") {
		t.Errorf("403 body = %q, want the invalid API key message", rec.Body.String())
	}
	if ra := rec.Header().Get("Retry-After"); ra != "" {
		t.Errorf("403 carries Retry-After %q, want none", ra)
	}
	if failures, dur := storedBlock(t, s, "203.0.113.21"); failures != 1 || dur != blockStep {
		t.Errorf("after a wrong key = failures %d, block %v; want 1 failure, %v", failures, dur, blockStep)
	}

	// A missing header counts as a failure the way it does at POST /.
	rec = postAPIKeyFrom(t, s, "203.0.113.22:1234", "")
	if rec.Code != http.StatusForbidden {
		t.Fatalf("missing header = %d, want %d; body %q", rec.Code, http.StatusForbidden, rec.Body.String())
	}
	if failures, dur := storedBlock(t, s, "203.0.113.22"); failures != 1 || dur != blockStep {
		t.Errorf("after a missing header = failures %d, block %v; want 1 failure, %v", failures, dur, blockStep)
	}

	// The blocked address is refused even with the correct key, and the attempt
	// itself is charged.
	rec = postAPIKeyFrom(t, s, "203.0.113.21:1234", "test-key")
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("blocked /api/key = %d, want %d; body %q", rec.Code, http.StatusTooManyRequests, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "too many bad API keys") {
		t.Errorf("429 body = %q, want the too many bad API keys message", rec.Body.String())
	}
	ra1 := retryAfter(t, rec)
	if ra1 <= 1800-30 || ra1 > 1800 {
		t.Errorf("Retry-After = %d, want the first block's 1800 seconds less the elapsed time", ra1)
	}
	if failures, dur := storedBlock(t, s, "203.0.113.21"); failures != 2 || dur != 2*blockStep {
		t.Errorf("after a blocked attempt = failures %d, block %v; want 2 failures, %v", failures, dur, 2*blockStep)
	}

	rec = postAPIKeyFrom(t, s, "203.0.113.21:1234", "test-key")
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("second blocked /api/key = %d, want %d", rec.Code, http.StatusTooManyRequests)
	}
	ra2 := retryAfter(t, rec)
	if ra2 <= ra1 {
		t.Errorf("Retry-After went from %d to %d; the block must grow while hammered", ra1, ra2)
	}
}

// TestAPIKeyIsNoKeyOracle is the 405/204 answer: only POST checks a key, so no other
// method can probe one — not for free, and not by charging either. OPTIONS answers
// 204 as CORS preflight without checking the key.
func TestAPIKeyIsNoKeyOracle(t *testing.T) {
	s := newTestServer(t, "test-key")

	for _, method := range []string{http.MethodGet, http.MethodHead, http.MethodPut, http.MethodPatch, http.MethodDelete} {
		req := httptest.NewRequest(method, "/api/key", nil)
		req.RemoteAddr = "198.51.100.22:1234"
		req.Header.Set("X-API-Key", "test-key")
		rec := httptest.NewRecorder()
		s.ServeHTTP(rec, req)
		if rec.Code != http.StatusMethodNotAllowed {
			t.Errorf("%s /api/key = %d, want %d; body %q", method, rec.Code, http.StatusMethodNotAllowed, rec.Body.String())
		}
	}
	req := httptest.NewRequest(http.MethodOptions, "/api/key", nil)
	req.RemoteAddr = "198.51.100.22:1234"
	req.Header.Set("X-API-Key", "wrong-key")
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, req)
	if rec.Code != http.StatusNoContent {
		t.Errorf("OPTIONS /api/key = %d, want %d; body %q", rec.Code, http.StatusNoContent, rec.Body.String())
	}
	if _, ok := ipBlockRow(t, s.store, "198.51.100.22"); ok {
		t.Errorf("the 405/204 answers charged 198.51.100.22, want no row in ip_blocks")
	}
}

// TestAPIKeyDoesNotShadowBins proves the /api branch stays clear of bin hashes: a
// file literally named api/key under a bin is an ordinary file, stored and served.
func TestAPIKeyDoesNotShadowBins(t *testing.T) {
	s := newTestServer(t, "test-key")
	base := createTestBin(t, s, "test-key")

	if rec := put(t, s, base+"api/key", "test-key", "an ordinary file"); rec.Code != http.StatusCreated {
		t.Fatalf("PUT %sapi/key = %d, want %d; body %q", base, rec.Code, http.StatusCreated, rec.Body.String())
	}
	rec := get(t, s, base+"api/key")
	if rec.Code != http.StatusOK || rec.Body.String() != "an ordinary file" {
		t.Errorf("GET %sapi/key = %d, body %q; want 200 and the stored body", base, rec.Code, rec.Body.String())
	}
}

// TestSkillRouteServesRepoSkillFile is the freshness guarantee: the skill GET answers the
// repo's skills/sandbin-preview/SKILL.md rendered through the same text/template the
// server uses, so the embed can never serve a stale fork of it. No key is sent:
// reading the skill needs none.
func TestSkillRouteServesRepoSkillFile(t *testing.T) {
	h := newTestServer(t, "test-key")

	rec := get(t, h, "/skills/sandbin-preview/SKILL.md")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /skills/sandbin-preview/SKILL.md = %d, want %d; body %q", rec.Code, http.StatusOK, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); ct != "text/markdown; charset=utf-8" {
		t.Errorf("Content-Type = %q, want text/markdown; charset=utf-8", ct)
	}
	want, err := os.ReadFile(filepath.Join("..", "..", "skills", "sandbin-preview", "SKILL.md"))
	if err != nil {
		t.Fatalf("read repo skill file: %v", err)
	}
	// The repo file is a template; freshness compares the render with the base this
	// request arrived at (httptest defaults: Host example.com on loopback).
	tmpl, err := template.New("skill").Parse(string(want))
	if err != nil {
		t.Fatalf("repo skill file does not parse as a template: %v", err)
	}
	if !bytes.Contains(want, []byte("{{.Base}}")) {
		t.Errorf("repo skill file carries no {{.Base}} token to fill")
	}
	var buf bytes.Buffer
	if err := tmpl.Execute(&buf, map[string]string{"Base": "http://example.com"}); err != nil {
		t.Fatalf("render repo skill file: %v", err)
	}
	if got := rec.Body.Bytes(); !bytes.Equal(got, buf.Bytes()) {
		t.Errorf("served body = %d bytes, rendered repo file = %d bytes; want them byte-identical", len(got), buf.Len())
	}
	if !bytes.Contains(rec.Body.Bytes(), []byte("description:")) {
		t.Errorf("served skill carries no frontmatter description:\n%s", rec.Body.String())
	}
}

// TestSkillRenderUnaffectedByClientVersion guards plan 0019's byte-identity rule: the
// new skillData field is not a token the skill template references, so filling it
// changes not one byte of the rendered and served SKILL.md — its first-use build line
// stays the literal @latest, the resilience path plan 0019 leaves unpinned on purpose.
func TestSkillRenderUnaffectedByClientVersion(t *testing.T) {
	h := newTestServer(t, "test-key")
	rec := get(t, h, "/skills/sandbin-preview/SKILL.md")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /skills/sandbin-preview/SKILL.md = %d, want %d; body %q", rec.Code, http.StatusOK, rec.Body.String())
	}
	var bare, filled bytes.Buffer
	if err := skillTemplate.Execute(&bare, skillData{Base: "http://example.com"}); err != nil {
		t.Fatalf("render skill without the new field: %v", err)
	}
	if err := skillTemplate.Execute(&filled, skillData{Base: "http://example.com", ClientVersion: installPin()}); err != nil {
		t.Fatalf("render skill with the new field: %v", err)
	}
	if !bytes.Equal(bare.Bytes(), filled.Bytes()) {
		t.Errorf("filling ClientVersion changed the rendered SKILL.md: %d bytes vs %d", bare.Len(), filled.Len())
	}
	if !bytes.Equal(rec.Body.Bytes(), filled.Bytes()) {
		t.Errorf("served SKILL.md differs from the render carrying the new field: %d bytes vs %d", len(rec.Body.Bytes()), filled.Len())
	}
	if !bytes.Contains(filled.Bytes(), []byte("cmd/sandbin@latest")) {
		t.Errorf("SKILL.md's first-use build line no longer stays @latest:\n%s", filled.String())
	}
}

// TestSkillRouteFillsTheVisitorsHost is the point of the template: every address in
// the served skill is the one the request arrived at, no token survives, and the old
// stand-in host is gone.
func TestSkillRouteFillsTheVisitorsHost(t *testing.T) {
	h := newTestServer(t, "test-key")
	cases := []struct {
		name       string
		host       string
		forwarded  string
		proto      string
		remoteAddr string
		tls        bool
		want       string
	}{
		{"plain loopback", "skill.example.net", "", "", "127.0.0.1:1234", false, "http://skill.example.net"},
		{"tls socket", "bin.example.org", "", "", "127.0.0.1:1234", true, "https://bin.example.org"},
		{"loopback proxy https", "localhost:8080", "behind.example.org", "https", "127.0.0.1:1234", false, "https://behind.example.org"},
		{"hostile forwarded host falls back", "direct.example.org", "evil.example.org/x", "https", "127.0.0.1:1234", false, "https://this.host"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/skills/sandbin-preview/SKILL.md", nil)
			req.Host = c.host
			req.RemoteAddr = c.remoteAddr
			if c.tls {
				req.TLS = &tls.ConnectionState{}
			}
			if c.forwarded != "" {
				req.Header.Set("X-Forwarded-Host", c.forwarded)
			}
			if c.proto != "" {
				req.Header.Set("X-Forwarded-Proto", c.proto)
			}
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("GET SKILL.md = %d, want %d", rec.Code, http.StatusOK)
			}
			body := rec.Body.String()
			for _, want := range []string{
				"init --url " + c.want,
				"description: Upload files or whole folders to the sandbin server at " + c.want,
				"`" + c.want + "/<bin>/`",
			} {
				if !strings.Contains(body, want) {
					t.Errorf("served skill missing %q in:\n%s", want, body)
				}
			}
			for _, absent := range []string{"{{", "sandbin.example"} {
				if strings.Contains(body, absent) {
					t.Errorf("served skill still carries %q:\n%s", absent, body)
				}
			}
		})
	}
}

// TestSkillRouteMethodDiscipline is the 405 answer and the charging rule: only GET
// answers, the 405 fires before any key is looked at (a wrong key is still a 405, not a
// 403), and neither a 405 nor a GET touches the block table.
func TestSkillRouteMethodDiscipline(t *testing.T) {
	s := newTestServer(t, "test-key")

	for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodHead, http.MethodOptions} {
		req := httptest.NewRequest(method, "/skills/sandbin-preview/SKILL.md", nil)
		req.RemoteAddr = "198.51.100.31:1234"
		req.Header.Set("X-API-Key", "wrong")
		rec := httptest.NewRecorder()
		s.ServeHTTP(rec, req)
		if rec.Code != http.StatusMethodNotAllowed {
			t.Errorf("%s the skill path = %d, want %d; body %q", method, rec.Code, http.StatusMethodNotAllowed, rec.Body.String())
		}
	}
	if _, ok := ipBlockRow(t, s.store, "198.51.100.31"); ok {
		t.Errorf("the 405 answers charged 198.51.100.31, want no row in ip_blocks")
	}
	if rec := get(t, s, "/skills/sandbin-preview/SKILL.md"); rec.Code != http.StatusOK {
		t.Errorf("GET after the 405 battery = %d, want %d", rec.Code, http.StatusOK)
	}
}

// TestOtherSkillPathsAreUnknownBins keeps the static route to its one exact path: every
// other /skills/... path falls through to the ordinary router, which answers the page not
// found page — "skills" is no eight-hex hash.
func TestOtherSkillPathsAreUnknownBins(t *testing.T) {
	h := newTestServer(t, "test-key")

	for _, p := range []string{"/skills/other", "/skills/"} {
		rec := get(t, h, p)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("GET %s = %d, want %d; body %q", p, rec.Code, http.StatusNotFound, rec.Body.String())
		}
		checkPrettyNotFoundPage(t, rec.Body.String(), "page not found")
	}
}

// TestSkillRouteDoesNotShadowBins is the review focus: a bin's own skills/... paths are
// ordinary files, stored, listed and served, although the root answers one skill path.
// TestBinBaseWantsItsTrailingSlash is the GitHub-style redirect: GET /<hash> on an
// existing bin moves to /<hash>/ so relative paths inside the bin resolve. Unknown
// hashes, every other method, and the query-preserving shape are all pinned here.
func TestBinBaseWantsItsTrailingSlash(t *testing.T) {
	h := newTestServer(t, "test-key")

	hash := strings.Trim(createTestBin(t, h, "test-key"), "/")

	rec := get(t, h, "/"+hash)
	if rec.Code != http.StatusMovedPermanently {
		t.Fatalf("GET /%s = %d, want %d; body %q", hash, rec.Code, http.StatusMovedPermanently, rec.Body.String())
	}
	if got := rec.Header().Get("Location"); got != "/"+hash+"/" {
		t.Errorf("Location = %q, want %q", got, "/"+hash+"/")
	}

	// The query survives the hop.
	req := httptest.NewRequest(http.MethodGet, "/"+hash+"?a=1", nil)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if got := rec.Header().Get("Location"); got != "/"+hash+"/?a=1" {
		t.Errorf("query-carrying Location = %q, want %q", got, "/"+hash+"/?a=1")
	}

	// A protected bin redirects too: existence is already public at /<hash>/ (401
	// against 404), so the redirect leaks nothing new.
	protectedHash := strings.Trim(createTestBinWithPassword(t, h, "sesame"), "/")
	rec = get(t, h, "/"+protectedHash)
	if rec.Code != http.StatusMovedPermanently {
		t.Errorf("GET /%s (protected) = %d, want %d", protectedHash, rec.Code, http.StatusMovedPermanently)
	}

	// Unknown hashes answer the bin not found page on a GET, and so does every other method
	// on /<hash> with a 404: a redirect would silently change what PUT or DELETE meant.
	rec = get(t, h, "/deadbeef")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("GET /deadbeef = %d, want %d; body %q", rec.Code, http.StatusNotFound, rec.Body.String())
	}
	checkPrettyNotFoundPage(t, rec.Body.String(), "bin not found")
	for _, method := range []string{http.MethodPut, http.MethodPatch, http.MethodDelete, http.MethodHead, http.MethodOptions} {
		req := httptest.NewRequest(method, "/"+hash, nil)
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Errorf("%s /%s = %d, want 404 (no redirect outside GET)", method, hash, rec.Code)
		}
	}

	// Nothing about this is charged: it is a GET, and the refusals are 404s.
	rows, err := h.store.ListBlocks()
	if err != nil {
		t.Fatalf("read block table: %v", err)
	}
	if len(rows) != 0 {
		t.Errorf("block table has %d rows after the redirect battery, want 0", len(rows))
	}
}

func TestSkillRouteDoesNotShadowBins(t *testing.T) {
	s := newTestServer(t, "test-key")
	base := createTestBin(t, s, "test-key")

	if rec := put(t, s, base+"skills/x.txt", "test-key", "an ordinary file"); rec.Code != http.StatusCreated {
		t.Fatalf("PUT %sskills/x.txt = %d, want %d; body %q", base, rec.Code, http.StatusCreated, rec.Body.String())
	}
	rec := get(t, s, base+"skills/x.txt")
	if rec.Code != http.StatusOK || rec.Body.String() != "an ordinary file" {
		t.Errorf("GET %sskills/x.txt = %d, body %q; want 200 and the stored body", base, rec.Code, rec.Body.String())
	}
	if body := get(t, s, base).Body.String(); !strings.Contains(body, "skills/x.txt") {
		t.Errorf("the listing does not show skills/x.txt:\n%s", body)
	}
}

// TestDeleteFileRoundTrip is the single-file case: the answer names the path, the file is
// gone from the store, from a GET and from the listing, and its siblings are untouched.
func TestDeleteFileRoundTrip(t *testing.T) {
	s := newTestServer(t, "test-key")
	base := createTestBin(t, s, "test-key")

	for _, name := range []string{"notes.md", "other.md", "hello/keep.txt"} {
		if rec := put(t, s, base+name, "test-key", "body of "+name); rec.Code != http.StatusCreated {
			t.Fatalf("PUT %s = %d, want %d; body %q", name, rec.Code, http.StatusCreated, rec.Body.String())
		}
	}

	rec := del(t, s, base+"notes.md", "test-key")
	if rec.Code != http.StatusOK {
		t.Fatalf("DELETE notes.md = %d, want %d; body %q", rec.Code, http.StatusOK, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
		t.Errorf("DELETE Content-Type = %q, want application/json", ct)
	}
	if want := deletedBody(t, "notes.md"); rec.Body.String() != want {
		t.Errorf("DELETE body = %q, want %q", rec.Body.String(), want)
	}

	hash := strings.Trim(base, "/")
	if _, ok, err := s.store.GetFile(hash, "notes.md"); err != nil || ok {
		t.Errorf("GetFile(notes.md) after the delete = ok %v, err %v; want gone, no error", ok, err)
	}
	if rec := get(t, s, base+"notes.md"); rec.Code != http.StatusNotFound {
		t.Errorf("GET notes.md after the delete = %d, want %d", rec.Code, http.StatusNotFound)
	}
	body := get(t, s, base).Body.String()
	if strings.Contains(body, "notes.md") {
		t.Errorf("the listing still names notes.md:\n%s", body)
	}
	// ?raw=1 reads each survivor whole past the .md preview shell's rendering.
	for _, name := range []string{"other.md", "hello/keep.txt"} {
		if rec := get(t, s, base+name+"?raw=1"); rec.Code != http.StatusOK || rec.Body.String() != "body of "+name {
			t.Errorf("GET %s after the delete = %d, body %q; want 200 and the stored body", name, rec.Code, rec.Body.String())
		}
	}

	// A second delete of the same path is a 404 that removed nothing.
	if rec := del(t, s, base+"notes.md", "test-key"); rec.Code != http.StatusNotFound || rec.Body.String() != apiEnvelope(404, "path not found") {
		t.Errorf("second DELETE notes.md = %d, body %q; want 404 path not found envelope", rec.Code, rec.Body.String())
	}
}

// TestDeleteFolderRoundTrip is the recursive case, including the boundaries: a file named
// exactly like the folder and a sibling whose name merely starts with it both survive.
func TestDeleteFolderRoundTrip(t *testing.T) {
	s := newTestServer(t, "test-key")
	base := createTestBin(t, s, "test-key")
	hash := strings.Trim(base, "/")

	seed := []string{"hello/b.txt", "hello/deep/x.txt", "hello", "helloworld/x.txt", "drafts/one.md"}
	for _, name := range seed {
		if rec := put(t, s, base+name, "test-key", "body of "+name); rec.Code != http.StatusCreated {
			t.Fatalf("PUT %s = %d, want %d; body %q", name, rec.Code, http.StatusCreated, rec.Body.String())
		}
	}

	rec := del(t, s, base+"hello/", "test-key")
	if rec.Code != http.StatusOK {
		t.Fatalf("DELETE hello/ = %d, want %d; body %q", rec.Code, http.StatusOK, rec.Body.String())
	}
	want := deletedBody(t, "hello/b.txt", "hello/deep/x.txt")
	if rec.Body.String() != want {
		t.Errorf("DELETE hello/ body = %q, want %q", rec.Body.String(), want)
	}
	for _, name := range []string{"hello/b.txt", "hello/deep/x.txt"} {
		if _, ok, err := s.store.GetFile(hash, name); err != nil || ok {
			t.Errorf("GetFile(%q) after the folder delete = ok %v, err %v; want gone", name, ok, err)
		}
	}
	// ?raw=1 reads each survivor whole past the .md preview shell's rendering.
	for _, name := range []string{"hello", "helloworld/x.txt", "drafts/one.md"} {
		if rec := get(t, s, base+name+"?raw=1"); rec.Code != http.StatusOK || rec.Body.String() != "body of "+name {
			t.Errorf("GET %s after the folder delete = %d, body %q; want 200 and the stored body", name, rec.Code, rec.Body.String())
		}
	}

	// Without the trailing slash a folder name is a plain path lookup: 404, never recursive.
	if rec := del(t, s, base+"drafts", "test-key"); rec.Code != http.StatusNotFound || rec.Body.String() != apiEnvelope(404, "path not found") {
		t.Errorf("DELETE drafts (no slash) = %d, body %q; want 404 path not found envelope", rec.Code, rec.Body.String())
	}
	if rec := get(t, s, base+"drafts/one.md"); rec.Code != http.StatusOK {
		t.Errorf("GET drafts/one.md after the slash-less delete = %d, want 200: the folder was never touched", rec.Code)
	}

	// A folder nothing lives under is a 404, and the bin is exactly as it was.
	if rec := del(t, s, base+"nope/", "test-key"); rec.Code != http.StatusNotFound || rec.Body.String() != apiEnvelope(404, "path not found") {
		t.Errorf("DELETE nope/ = %d, body %q; want 404 path not found envelope", rec.Code, rec.Body.String())
	}
}

// TestDeleteUnknownBinAndBase checks DELETE never deletes a bin: an unknown bin is 404, the
// bin base is 405, and DELETE keeps every other route's existing refusal.
func TestDeleteUnknownBinAndBase(t *testing.T) {
	s := newTestServer(t, "test-key")
	base := createTestBin(t, s, "test-key")

	if rec := del(t, s, "/deadbeef/notes.md", "test-key"); rec.Code != http.StatusNotFound || rec.Body.String() != apiEnvelope(404, "bin not found") {
		t.Errorf("DELETE in an unknown bin = %d, body %q; want 404 bin not found envelope", rec.Code, rec.Body.String())
	}
	for _, p := range []string{base, strings.TrimRight(base, "/")} {
		rec := del(t, s, p, "test-key")
		if p == base {
			// the bin base is not a path, so DELETE there is method not allowed
			if rec.Code != http.StatusMethodNotAllowed {
				t.Errorf("DELETE %s = %d, body %q; want 405 method not allowed", p, rec.Code, rec.Body.String())
			}
			continue
		}
		// a bin named without its trailing slash keeps the 404, answered there by the
		// classification in the envelope's bin not found
		if rec.Code != http.StatusNotFound || rec.Body.String() != apiEnvelope(404, "bin not found") {
			t.Errorf("DELETE %s = %d, body %q; want 404 bin not found envelope", p, rec.Code, rec.Body.String())
		}
	}

	// The root and the fixed routes answer DELETE exactly as they answer any other method.
	for _, p := range []string{"/", "/api/health", "/api/key", "/skills/sandbin-preview/SKILL.md"} {
		rec := del(t, s, p, "test-key")
		if rec.Code != http.StatusMethodNotAllowed {
			t.Errorf("DELETE %s = %d, body %q; want 405", p, rec.Code, rec.Body.String())
		}
	}

	// The bin survives every refusal above.
	if rec := get(t, s, base); rec.Code != http.StatusOK {
		t.Errorf("GET the bin base after the refusals = %d, want 200", rec.Code)
	}
}

// TestDeleteChargesWrongKeyLikeOtherWrites is the charging battery: one wrong-key DELETE is
// one failure, a blocked address is 429 with Retry-After and counts again, and a good key
// finding nothing charges nothing.
func TestDeleteChargesWrongKeyLikeOtherWrites(t *testing.T) {
	s := newTestServer(t, "test-key")
	base := createTestBin(t, s, "test-key")
	const addr = "203.0.113.41:1234"

	rec := delFrom(t, s, addr, base+"notes.md", "wrong")
	if rec.Code != http.StatusForbidden || rec.Body.String() != apiEnvelope(403, "invalid API key") {
		t.Fatalf("DELETE with a wrong key = %d, body %q; want 403 with the invalid API key envelope", rec.Code, rec.Body.String())
	}
	if failures, dur := storedBlock(t, s, "203.0.113.41"); failures != 1 || dur != blockStep {
		t.Errorf("after a wrong-key DELETE = failures %d, block %v; want 1 failure, %v", failures, dur, blockStep)
	}

	rec = delFrom(t, s, addr, base+"notes.md", "test-key")
	if rec.Code != http.StatusTooManyRequests || rec.Body.String() != apiEnvelope(429, "too many bad API keys") {
		t.Fatalf("DELETE from the blocked address = %d, body %q; want 429", rec.Code, rec.Body.String())
	}
	if ra := retryAfter(t, rec); ra <= 1800-30 || ra > 1800 {
		t.Errorf("blocked DELETE Retry-After = %d, want about 1800", ra)
	}
	if failures, dur := storedBlock(t, s, "203.0.113.41"); failures != 2 || dur != 2*blockStep {
		t.Errorf("after a blocked DELETE = failures %d, block %v; want 2 failures, %v", failures, dur, 2*blockStep)
	}

	// A header-less DELETE is a missing key, which counts like a wrong one.
	const bareAddr = "203.0.113.42:1234"
	if rec := delFrom(t, s, bareAddr, base+"notes.md", ""); rec.Code != http.StatusForbidden {
		t.Errorf("DELETE without the header = %d, want %d", rec.Code, http.StatusForbidden)
	}
	if failures, dur := storedBlock(t, s, "203.0.113.42"); failures != 1 || dur != blockStep {
		t.Errorf("after a header-less DELETE = failures %d, block %v; want 1 failure, %v", failures, dur, blockStep)
	}

	// Good key, unknown path: a 404 that leaves no row at all.
	const cleanAddr = "198.51.100.41:1234"
	rec = delFrom(t, s, cleanAddr, base+"missing.md", "test-key")
	if rec.Code != http.StatusNotFound || rec.Body.String() != apiEnvelope(404, "path not found") {
		t.Fatalf("DELETE of an unknown path = %d, body %q; want 404 path not found envelope", rec.Code, rec.Body.String())
	}
	if _, ok := ipBlockRow(t, s.store, "198.51.100.41"); ok {
		t.Errorf("a good-key 404 DELETE charged 198.51.100.41, want no row in ip_blocks")
	}

	// The bin and its file are exactly as they were before all that.
	if rec := put(t, s, base+"notes.md", "test-key", "# Notes"); rec.Code != http.StatusCreated {
		t.Fatalf("PUT notes.md after the refusals = %d, want %d", rec.Code, http.StatusCreated)
	}
	if rec := del(t, s, base+"notes.md", "test-key"); rec.Code != http.StatusOK {
		t.Errorf("the good-key DELETE after the refusals = %d, want %d; body %q", rec.Code, http.StatusOK, rec.Body.String())
	}
}

// TestDeleteProtectedBin is the bin-password rule: a protected bin refuses a DELETE without
// its password, charges nothing for that, and a Basic Auth DELETE with the password deletes.
func TestDeleteProtectedBin(t *testing.T) {
	s := newTestServer(t, "test-key")
	base := createTestBinWithPassword(t, s, "sesame")
	hash := strings.Trim(base, "/")

	req := httptest.NewRequest(http.MethodPut, base+"secret.txt", strings.NewReader("protected body"))
	req.Header.Set("X-API-Key", "test-key")
	req.SetBasicAuth(hash, "sesame")
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("PUT with the bin password = %d, want %d; body %q", rec.Code, http.StatusCreated, rec.Body.String())
	}

	const addr = "198.51.100.42:1234"
	rec = delFrom(t, s, addr, base+"secret.txt", "test-key")
	if rec.Code != http.StatusUnauthorized || rec.Body.String() != apiEnvelope(401, "bin password required") {
		t.Fatalf("DELETE without the bin password = %d, body %q; want 401 envelope", rec.Code, rec.Body.String())
	}
	if _, ok := ipBlockRow(t, s.store, "198.51.100.42"); ok {
		t.Errorf("a missing bin password charged 198.51.100.42, want no row in ip_blocks")
	}

	req = httptest.NewRequest(http.MethodDelete, base+"secret.txt", nil)
	req.Header.Set("X-API-Key", "test-key")
	req.SetBasicAuth(hash, "wrong")
	rec = httptest.NewRecorder()
	s.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("DELETE with a wrong bin password = %d, want %d", rec.Code, http.StatusUnauthorized)
	}
	if _, ok := ipBlockRow(t, s.store, "127.0.0.1"); ok {
		t.Errorf("a wrong bin password charged the socket address, want no row in ip_blocks")
	}

	req = httptest.NewRequest(http.MethodDelete, base+"secret.txt", nil)
	req.Header.Set("X-API-Key", "test-key")
	req.SetBasicAuth(hash, "sesame")
	rec = httptest.NewRecorder()
	s.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("DELETE with the bin password = %d, want %d; body %q", rec.Code, http.StatusOK, rec.Body.String())
	}
	if want := deletedBody(t, "secret.txt"); rec.Body.String() != want {
		t.Errorf("DELETE body = %q, want %q", rec.Body.String(), want)
	}
	if _, ok, err := s.store.GetFile(hash, "secret.txt"); err != nil || ok {
		t.Errorf("GetFile(secret.txt) after the delete = ok %v, err %v; want gone", ok, err)
	}
}

// TestDeleteRefusesABody picks the shape the plan names: a DELETE with a non-empty body is a
// 400, and the file it aimed at is untouched.
func TestDeleteRefusesABody(t *testing.T) {
	s := newTestServer(t, "test-key")
	base := createTestBin(t, s, "test-key")
	hash := strings.Trim(base, "/")

	if rec := put(t, s, base+"notes.md", "test-key", "# Notes"); rec.Code != http.StatusCreated {
		t.Fatalf("PUT notes.md = %d, want %d", rec.Code, http.StatusCreated)
	}

	rec := delWithBody(t, s, base+"notes.md", "test-key", "a body a DELETE refuses")
	if rec.Code != http.StatusBadRequest || rec.Body.String() != apiEnvelope(400, "delete takes no body") {
		t.Errorf("DELETE with a body = %d, body %q; want 400 delete takes no body envelope", rec.Code, rec.Body.String())
	}
	if content, ok, err := s.store.GetFile(hash, "notes.md"); err != nil || !ok || string(content) != "# Notes" {
		t.Errorf("notes.md after the refused DELETE = ok %v, err %v, content %q; want untouched", ok, err, content)
	}

	// An empty body is the ordinary DELETE.
	if rec := del(t, s, base+"notes.md", "test-key"); rec.Code != http.StatusOK {
		t.Errorf("DELETE with no body = %d, want %d; body %q", rec.Code, http.StatusOK, rec.Body.String())
	}
}

// TestDeleteEmptiedBinSurvives proves the bin outlives its files: the listing answers, the
// metadata stands, PATCH still works, and the next upload lands in the same bin.
func TestDeleteEmptiedBinSurvives(t *testing.T) {
	s := newTestServer(t, "test-key")
	base := createTestBinWithMetadata(t, s, "test-key", "kept title", "kept description")

	for _, name := range []string{"notes.md", "drafts/one.md", "drafts/deep/two.md"} {
		if rec := put(t, s, base+name, "test-key", "body of "+name); rec.Code != http.StatusCreated {
			t.Fatalf("PUT %s = %d, want %d", name, rec.Code, http.StatusCreated)
		}
	}

	if rec := del(t, s, base+"notes.md", "test-key"); rec.Code != http.StatusOK {
		t.Fatalf("DELETE notes.md = %d, want %d; body %q", rec.Code, http.StatusOK, rec.Body.String())
	}
	rec := del(t, s, base+"drafts/", "test-key")
	if rec.Code != http.StatusOK {
		t.Fatalf("DELETE drafts/ = %d, want %d; body %q", rec.Code, http.StatusOK, rec.Body.String())
	}
	want := deletedBody(t, "drafts/deep/two.md", "drafts/one.md")
	if rec.Body.String() != want {
		t.Errorf("DELETE drafts/ body = %q, want %q", rec.Body.String(), want)
	}

	// The emptied bin lists, keeps its words, and answers PATCH.
	rec = get(t, s, base)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET the emptied bin = %d, want %d", rec.Code, http.StatusOK)
	}
	for _, name := range []string{"notes.md", "drafts/one.md", "drafts/deep/two.md"} {
		if strings.Contains(rec.Body.String(), name) {
			t.Errorf("the emptied bin still lists %s:\n%s", name, rec.Body.String())
		}
	}
	if title, description := storedMeta(t, s, base); title != "kept title" || description != "kept description" {
		t.Errorf("stored metadata after the deletes = %q / %q, want it untouched", title, description)
	}
	rec = patchBinsJSON(t, s, "198.51.100.43:1234", "/api/bins/"+strings.Trim(base, "/"), "test-key", `{"title":"new title"}`, "", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("PATCH the emptied bin = %d, want %d; body %q", rec.Code, http.StatusOK, rec.Body.String())
	}
	if title, _ := storedMeta(t, s, base); title != "new title" {
		t.Errorf("stored title after the PATCH = %q, want new title", title)
	}

	// A new upload lands in the same bin.
	if rec := put(t, s, base+"fresh.md", "test-key", "# Fresh"); rec.Code != http.StatusCreated {
		t.Fatalf("PUT fresh.md into the emptied bin = %d, want %d", rec.Code, http.StatusCreated)
	}
	if body := get(t, s, base).Body.String(); !strings.Contains(body, "fresh.md") {
		t.Errorf("the listing after the new upload does not name fresh.md:\n%s", body)
	}
	if count := storedBinCount(t, s); count != 1 {
		t.Errorf("the store holds %d bins after the deletes, want 1", count)
	}
}

// fallbackBody is the page a bin with a root 404.html answers an unmatched path with. The
// escape byte is there to prove the fallback is served raw: the name is .html, so nothing
// is wrapped or rendered.
const fallbackBody = "<!doctype html>\n<h1>Not in this bin</h1>\n<script>route(location.pathname)</script>\x1b[0m\n"

// TestNotFoundServesTheBinsFallback is the fallback itself: the status stays 404, the body is
// the stored 404.html byte for byte, and a bin without one keeps the plain answer.
func TestNotFoundServesTheBinsFallback(t *testing.T) {
	s := newTestServer(t, "test-key")
	base := createTestBinWithMetadata(t, s, "test-key", "kept title", "kept description")

	// Before the bin holds a 404.html, an unmatched path in an existing bin answers the
	// bin content not found page.
	if rec := get(t, s, base+"missing.txt"); rec.Code != http.StatusNotFound {
		t.Fatalf("GET missing.txt before the fallback = %d, body %q; want 404", rec.Code, rec.Body.String())
	} else {
		checkPrettyNotFoundPage(t, rec.Body.String(), "bin content not found")
	}

	if rec := put(t, s, base+"404.html", "test-key", fallbackBody); rec.Code != http.StatusCreated {
		t.Fatalf("PUT 404.html = %d, want %d; body %q", rec.Code, http.StatusCreated, rec.Body.String())
	}

	for _, p := range []string{"missing.txt", "deep/missing.txt", "route/with/segments"} {
		rec := get(t, s, base+p)
		if rec.Code != http.StatusNotFound {
			t.Errorf("GET %s = %d, want 404: the fallback is a 404 answer, not a 200 one", p, rec.Code)
			continue
		}
		if ct := rec.Header().Get("Content-Type"); ct != "text/html; charset=utf-8" {
			t.Errorf("GET %s Content-Type = %q, want text/html; charset=utf-8", p, ct)
		}
		if rec.Body.String() != fallbackBody {
			t.Errorf("GET %s body = %q, want the stored 404.html byte for byte", p, rec.Body.String())
		}
		// The bin's own words ride the bin base, not a path answer.
		if title := rec.Header().Get("X-Bin-Title"); title != "" {
			t.Errorf("GET %s carries X-Bin-Title %q, want none on a fallback answer", p, title)
		}
	}

	// A bin whose files include 404.html still answers a DELETE of a missing path with the
	// path not found envelope — only the GET half falls back — and the fallback itself is an
	// ordinary file.
	if rec := del(t, s, base+"missing.txt", "test-key"); rec.Code != http.StatusNotFound || rec.Body.String() != apiEnvelope(404, "path not found") {
		t.Errorf("DELETE missing.txt = %d, body %q; want 404 path not found envelope", rec.Code, rec.Body.String())
	}
	rec := get(t, s, base+"404.html")
	if rec.Code != http.StatusOK || rec.Body.String() != fallbackBody {
		t.Errorf("GET 404.html = %d, body %q; want 200 and the stored bytes", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); ct != "text/html; charset=utf-8" {
		t.Errorf("GET 404.html Content-Type = %q, want text/html; charset=utf-8", ct)
	}
}

// TestFallbackNeverShadowsAnything is the review focus as a matrix: a real file wins, only the
// root 404.html counts, the bin base is untouched, and only GET falls back.
func TestFallbackNeverShadowsAnything(t *testing.T) {
	s := newTestServer(t, "test-key")
	base := createTestBin(t, s, "test-key")

	seed := map[string]string{
		"app/route.js":   "a real file",
		"hello/404.html": "<h1>an ordinary nested file</h1>",
		"index.html":     "<h1>The bin front page</h1>",
		"notes.md":       "# Notes",
	}
	for name, body := range seed {
		if rec := put(t, s, base+name, "test-key", body); rec.Code != http.StatusCreated {
			t.Fatalf("PUT %s = %d, want %d", name, rec.Code, http.StatusCreated)
		}
	}

	// No root 404.html yet: every unmatched path is the bin content not found page, and the
	// base is the stored index.html.
	if rec := get(t, s, base+"app/missing.js"); rec.Code != http.StatusNotFound {
		t.Errorf("GET app/missing.js without a fallback = %d, body %q; want 404", rec.Code, rec.Body.String())
	} else {
		checkPrettyNotFoundPage(t, rec.Body.String(), "bin content not found")
	}
	if rec := get(t, s, base+"hello/404.html"); rec.Code != http.StatusOK || rec.Body.String() != "<h1>an ordinary nested file</h1>" {
		t.Errorf("GET hello/404.html = %d, body %q; want 200 and the stored file", rec.Code, rec.Body.String())
	}
	if rec := get(t, s, base); rec.Code != http.StatusOK || rec.Body.String() != "<h1>The bin front page</h1>" {
		t.Errorf("GET the bin base = %d, body %q; want 200 and the stored index.html", rec.Code, rec.Body.String())
	}

	if rec := put(t, s, base+"404.html", "test-key", fallbackBody); rec.Code != http.StatusCreated {
		t.Fatalf("PUT 404.html = %d, want %d", rec.Code, http.StatusCreated)
	}

	// A real file still wins, the base still serves index.html, and the nested 404.html is
	// still just a file.
	if rec := get(t, s, base+"app/route.js"); rec.Code != http.StatusOK || rec.Body.String() != "a real file" {
		t.Errorf("GET app/route.js after the fallback = %d, body %q; want 200 and the stored file", rec.Code, rec.Body.String())
	}
	if rec := get(t, s, base); rec.Code != http.StatusOK || rec.Body.String() != "<h1>The bin front page</h1>" {
		t.Errorf("GET the bin base after the fallback = %d, body %q; want 200 and the stored index.html", rec.Code, rec.Body.String())
	}
	if rec := get(t, s, base+"hello/404.html"); rec.Code != http.StatusOK || rec.Body.String() != "<h1>an ordinary nested file</h1>" {
		t.Errorf("GET hello/404.html after the fallback = %d, body %q; want 200 and the stored file", rec.Code, rec.Body.String())
	}
	if rec := get(t, s, base+"hello/missing.txt"); rec.Code != http.StatusNotFound || rec.Body.String() != fallbackBody {
		t.Errorf("GET hello/missing.txt = %d, body %q; want 404 and the root fallback", rec.Code, rec.Body.String())
	}

	// The other methods under a bin never fall back: their answers are their own.
	if rec := put(t, s, base+"app/new.js", "test-key", "written"); rec.Code != http.StatusCreated {
		t.Errorf("PUT app/new.js in a bin with a fallback = %d, want %d", rec.Code, http.StatusCreated)
	}
	if rec := patchBinsJSON(t, s, "198.51.100.44:1234", base+"notes.md", "test-key", "", "", ""); rec.Code != http.StatusMethodNotAllowed || rec.Body.String() != "method not allowed\n" {
		t.Errorf("PATCH a file path in a bin with a fallback = %d, body %q; want 405", rec.Code, rec.Body.String())
	}
	if rec := del(t, s, base+"gone.txt", "test-key"); rec.Code != http.StatusNotFound || rec.Body.String() != apiEnvelope(404, "path not found") {
		t.Errorf("DELETE a missing path in a bin with a fallback = %d, body %q; want 404 path not found envelope", rec.Code, rec.Body.String())
	}

	// Delete the index.html and the base is the directory listing, still not the fallback.
	if rec := del(t, s, base+"index.html", "test-key"); rec.Code != http.StatusOK {
		t.Fatalf("DELETE index.html = %d, want %d; body %q", rec.Code, http.StatusOK, rec.Body.String())
	}
	rec := get(t, s, base)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET the base without index.html = %d, want 200", rec.Code)
	}
	if rec.Body.String() == fallbackBody {
		t.Errorf("the bin base answered with the fallback page:\n%s", rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "app/route.js") {
		t.Errorf("the base without index.html does not list the bin:\n%s", rec.Body.String())
	}
}

// TestFallbackInAProtectedBin puts the bin password first: a protected bin answers 401 before
// any fallback byte is looked up or sent.
func TestFallbackInAProtectedBin(t *testing.T) {
	s := newTestServer(t, "test-key")
	base := createTestBinWithPassword(t, s, "sesame")
	hash := strings.Trim(base, "/")

	req := httptest.NewRequest(http.MethodPut, base+"404.html", strings.NewReader(fallbackBody))
	req.Header.Set("X-API-Key", "test-key")
	req.SetBasicAuth(hash, "sesame")
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("PUT 404.html with the bin password = %d, want %d", rec.Code, http.StatusCreated)
	}

	rec = get(t, s, base+"missing.txt")
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("GET a missing path without the bin password = %d, want 401", rec.Code)
	}
	if rec.Body.String() != "bin password required\n" {
		t.Errorf("the 401 body = %q, want the plain refusal, not fallback bytes", rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); strings.Contains(ct, "text/html") {
		t.Errorf("the 401 Content-Type = %q, want no html on a protected refusal", ct)
	}

	req = httptest.NewRequest(http.MethodGet, base+"missing.txt", nil)
	req.SetBasicAuth(hash, "sesame")
	rec = httptest.NewRecorder()
	s.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound || rec.Body.String() != fallbackBody {
		t.Errorf("GET a missing path with the bin password = %d, body %q; want 404 and the fallback", rec.Code, rec.Body.String())
	}
}

// assertRefusalEnvelope pins one refusal to the exact envelope: the status just answered as
// its code, the sentence verbatim, the pinned field order, the trailing newline, and the
// application/json Content-Type the envelope always carries.
func assertRefusalEnvelope(t *testing.T, what string, rec *httptest.ResponseRecorder, status int, message string) {
	t.Helper()
	if rec.Code != status {
		t.Errorf("%s = %d, want %d; body %q", what, rec.Code, status, rec.Body.String())
		return
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
		t.Errorf("%s Content-Type = %q, want application/json", what, ct)
	}
	if got := rec.Body.String(); got != apiEnvelope(status, message) {
		t.Errorf("%s body = %q, want %q", what, got, apiEnvelope(status, message))
	}
}

// TestFileRouteRefusalsAreEnvelopes is the outside-/api half of decision 0033: every refusal
// produced while serving PUT or DELETE on a file route answers the envelope with its existing
// sentence and its unchanged status — the 404 pair reads bin not found and path not found, and
// the archive family carries its dynamic 400/413 status inside the code field.
func TestFileRouteRefusalsAreEnvelopes(t *testing.T) {
	withBodyLimits(t, 1<<20, 4<<20)
	s := newTestServer(t, "test-key")
	base := createTestBin(t, s, "test-key")

	assertRefusalEnvelope(t, "PUT the bin base", put(t, s, base, "test-key", "x"),
		http.StatusBadRequest, "empty path")
	assertRefusalEnvelope(t, "DELETE the bin base", del(t, s, base, "test-key"),
		http.StatusMethodNotAllowed, "method not allowed")
	assertRefusalEnvelope(t, "PUT a dot path", put(t, s, base+"./x", "test-key", "x"),
		http.StatusBadRequest, "path must not contain ., .., // or a trailing slash")
	assertRefusalEnvelope(t, "PUT an over-100-MiB body", put(t, s, base+"big.txt", "test-key", strings.Repeat("x", int(maxBodyBytes)+1)),
		http.StatusRequestEntityTooLarge, "body over 100 MiB")

	slip := makeZip(t, zipEntry{name: "../escape", body: "hostile"})
	assertRefusalEnvelope(t, "PUT a zip whose entry escapes the bin", put(t, s, base+"slip.zip", "test-key", string(slip)),
		http.StatusBadRequest, "path must not escape the bin")
	over := makeZip(t, zipEntry{name: "big.txt", body: strings.Repeat("x", int(maxBodyBytes)+1)})
	assertRefusalEnvelope(t, "PUT a zip with an entry over 100 MiB", put(t, s, base+"over.zip", "test-key", string(over)),
		http.StatusRequestEntityTooLarge, "extracted file over 100 MiB")

	assertRefusalEnvelope(t, "DELETE a path nothing lives under", del(t, s, base+"gone.txt", "test-key"),
		http.StatusNotFound, "path not found")
	assertRefusalEnvelope(t, "PUT into an unknown bin", put(t, s, "/deadbeef/page.html", "test-key", "x"),
		http.StatusNotFound, "bin not found")
}

// TestFilePutPassword401IsEnvelope is review focus 3 on the file pair: the wrapped 401 keeps
// the bin password required wording and its WWW-Authenticate challenge.
func TestFilePutPassword401IsEnvelope(t *testing.T) {
	s := newTestServer(t, "test-key")
	base := createTestBinWithPassword(t, s, "sesame")

	rec := put(t, s, base+"page.html", "test-key", "<p>x</p>")
	assertRefusalEnvelope(t, "PUT a protected bin without its password", rec,
		http.StatusUnauthorized, "bin password required")
	if www := rec.Header().Get("WWW-Authenticate"); www != `Basic realm="sandbin"` {
		t.Errorf("WWW-Authenticate = %q, want the Basic challenge the envelope must not lose", www)
	}
}

// TestFileGetRefusalsStayPlain is the boundary that must not leak: the GET side of the refused
// shapes answers 404s as the pretty pages the router gives every GET that finds nothing, and
// the 401 keeps its plain body byte for byte.
func TestFileGetRefusalsStayPlain(t *testing.T) {
	s := newTestServer(t, "test-key")
	base := createTestBin(t, s, "test-key")

	rec := get(t, s, "/deadbeef/page.html")
	if rec.Code != http.StatusNotFound {
		t.Errorf("GET unknown bin = %d, body %q; want 404", rec.Code, rec.Body.String())
	} else {
		checkPrettyNotFoundPage(t, rec.Body.String(), "bin not found")
	}
	if ct := rec.Header().Get("Content-Type"); ct != "text/html; charset=utf-8" {
		t.Errorf("GET unknown bin Content-Type = %q, want text/html; charset=utf-8", ct)
	}

	rec = get(t, s, base+"gone.txt")
	if rec.Code != http.StatusNotFound {
		t.Errorf("GET unknown path = %d, body %q; want 404", rec.Code, rec.Body.String())
	} else {
		checkPrettyNotFoundPage(t, rec.Body.String(), "bin content not found")
	}

	protected := createTestBinWithPassword(t, s, "sesame")
	rec = get(t, s, protected+"page.html")
	if rec.Code != http.StatusUnauthorized || rec.Body.String() != "bin password required\n" {
		t.Errorf("GET a protected bin = %d, body %q; want 401 bin password required plain", rec.Code, rec.Body.String())
	}
	if www := rec.Header().Get("WWW-Authenticate"); !strings.HasPrefix(www, "Basic") {
		t.Errorf("WWW-Authenticate = %q, want a Basic challenge", www)
	}
}

// TestDotPathRefusalFollowsMethod pins the classification refusals to their method: PUT
// answers the 400 envelope, GET answers today's plain sentence, on the sub path judged by
// cleanPath and on the dot spelled as the bin segment itself.
func TestDotPathRefusalFollowsMethod(t *testing.T) {
	s := newTestServer(t, "test-key")
	base := createTestBin(t, s, "test-key")

	const escapeSentence = "path must not escape the bin"
	assertRefusalEnvelope(t, "PUT "+base+"../x", put(t, s, base+"../x", "test-key", "y"),
		http.StatusBadRequest, escapeSentence)
	rec := get(t, s, base+"../x")
	if rec.Code != http.StatusBadRequest || rec.Body.String() != escapeSentence+"\n" {
		t.Errorf("GET %s../x = %d, body %q; want 400 and the plain sentence unchanged", base, rec.Code, rec.Body.String())
	}

	const classSentence = "path must not contain . or .."
	assertRefusalEnvelope(t, "PUT /../x", put(t, s, "/../x", "test-key", "y"),
		http.StatusBadRequest, classSentence)
	rec = get(t, s, "/../x")
	if rec.Code != http.StatusBadRequest || rec.Body.String() != classSentence+"\n" {
		t.Errorf("GET /../x = %d, body %q; want 400 and the plain sentence unchanged", rec.Code, rec.Body.String())
	}
}

func TestSubfolderIndexHTML(t *testing.T) {
	s := newTestServer(t, "test-key")
	base := createTestBin(t, s, "test-key")

	const mypathHTML = "<h1>mypath index</h1>"
	const deepHTML = "<h1>deep nested index</h1>"
	const spaceHTML = "<h1>spaced folder index</h1>"

	for p, body := range map[string]string{
		"mypath/index.html":   mypathHTML,
		"a/b/c/index.html":    deepHTML,
		"my%20dir/index.html": spaceHTML,
	} {
		if rec := put(t, s, base+p, "test-key", body); rec.Code != http.StatusCreated {
			t.Fatalf("PUT %s = %d, want %d; body %q", p, rec.Code, http.StatusCreated, rec.Body.String())
		}
	}

	// Trailing slash serves subfolder index.html raw.
	rec := get(t, s, base+"mypath/")
	if rec.Code != http.StatusOK || rec.Body.String() != mypathHTML {
		t.Errorf("GET mypath/ = %d, body %q; want 200 %q", rec.Code, rec.Body.String(), mypathHTML)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "text/html; charset=utf-8" {
		t.Errorf("GET mypath/ Content-Type = %q, want text/html; charset=utf-8", ct)
	}

	// Deeply nested subfolder trailing slash serves a/b/c/index.html raw.
	rec = get(t, s, base+"a/b/c/")
	if rec.Code != http.StatusOK || rec.Body.String() != deepHTML {
		t.Errorf("GET a/b/c/ = %d, body %q; want 200 %q", rec.Code, rec.Body.String(), deepHTML)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "text/html; charset=utf-8" {
		t.Errorf("GET a/b/c/ Content-Type = %q, want text/html; charset=utf-8", ct)
	}

	// Unslashed subfolder redirects 301 to the slashed canonical URL.
	rec = get(t, s, base+"mypath")
	if rec.Code != http.StatusMovedPermanently {
		t.Errorf("GET mypath = %d, want %d; body %q", rec.Code, http.StatusMovedPermanently, rec.Body.String())
	}
	if loc := rec.Header().Get("Location"); loc != base+"mypath/" {
		t.Errorf("GET mypath Location = %q, want %q", loc, base+"mypath/")
	}

	// Query string survives the 301 redirect.
	rec = get(t, s, base+"mypath?tab=1&x=2")
	if rec.Code != http.StatusMovedPermanently {
		t.Errorf("GET mypath?tab=1&x=2 = %d, want %d", rec.Code, http.StatusMovedPermanently)
	}
	if loc := rec.Header().Get("Location"); loc != base+"mypath/?tab=1&x=2" {
		t.Errorf("GET mypath?tab=1&x=2 Location = %q, want %q", loc, base+"mypath/?tab=1&x=2")
	}

	// Percent-encoding survives the 301 redirect and the trailing-slash GET serves 200.
	rec = get(t, s, base+"my%20dir?q=1")
	if rec.Code != http.StatusMovedPermanently {
		t.Errorf("GET my%%20dir?q=1 = %d, want %d", rec.Code, http.StatusMovedPermanently)
	}
	if loc := rec.Header().Get("Location"); loc != base+"my%20dir/?q=1" {
		t.Errorf("GET my%%20dir?q=1 Location = %q, want %q", loc, base+"my%20dir/?q=1")
	}
	rec = get(t, s, base+"my%20dir/")
	if rec.Code != http.StatusOK || rec.Body.String() != spaceHTML {
		t.Errorf("GET my%%20dir/ = %d, body %q; want 200 %q", rec.Code, rec.Body.String(), spaceHTML)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "text/html; charset=utf-8" {
		t.Errorf("GET my%%20dir/ Content-Type = %q, want text/html; charset=utf-8", ct)
	}

	// Direct index.html path still serves 200.
	rec = get(t, s, base+"mypath/index.html")
	if rec.Code != http.StatusOK || rec.Body.String() != mypathHTML {
		t.Errorf("GET mypath/index.html = %d, body %q; want 200 %q", rec.Code, rec.Body.String(), mypathHTML)
	}
}

func TestSubfolderWithoutIndexFallsThroughTo404(t *testing.T) {
	s := newTestServer(t, "test-key")
	base := createTestBin(t, s, "test-key")

	if rec := put(t, s, base+"assets/app.js", "test-key", "console.log(1);"); rec.Code != http.StatusCreated {
		t.Fatalf("PUT assets/app.js = %d, want %d", rec.Code, http.StatusCreated)
	}

	// Without root 404.html, both slashed and unslashed requests to a folder lacking index.html
	// fall through to the pretty bin-content-not-found 404 (never 301, never directory listing).
	for _, p := range []string{"assets/", "assets"} {
		rec := get(t, s, base+p)
		if rec.Code != http.StatusNotFound {
			t.Errorf("GET %s without 404.html = %d, want 404; Location %q", p, rec.Code, rec.Header().Get("Location"))
			continue
		}
		checkPrettyNotFoundPage(t, rec.Body.String(), "bin content not found")
		if strings.Contains(rec.Body.String(), "assets/app.js") {
			t.Errorf("GET %s rendered a directory listing:\n%s", p, rec.Body.String())
		}
	}

	// With root 404.html and a separate folder holding index.html, missing-index folders serve
	// root 404.html at 404 while folders with index.html still serve 200.
	const mypathHTML = "<h1>mypath page</h1>"
	if rec := put(t, s, base+"404.html", "test-key", fallbackBody); rec.Code != http.StatusCreated {
		t.Fatalf("PUT 404.html = %d, want %d", rec.Code, http.StatusCreated)
	}
	if rec := put(t, s, base+"mypath/index.html", "test-key", mypathHTML); rec.Code != http.StatusCreated {
		t.Fatalf("PUT mypath/index.html = %d, want %d", rec.Code, http.StatusCreated)
	}

	for _, p := range []string{"assets/", "assets"} {
		rec := get(t, s, base+p)
		if rec.Code != http.StatusNotFound || rec.Body.String() != fallbackBody {
			t.Errorf("GET %s with 404.html = %d, body %q; want 404 and root 404.html", p, rec.Code, rec.Body.String())
		}
		if ct := rec.Header().Get("Content-Type"); ct != "text/html; charset=utf-8" {
			t.Errorf("GET %s Content-Type = %q, want text/html; charset=utf-8", p, ct)
		}
	}

	rec := get(t, s, base+"mypath/")
	if rec.Code != http.StatusOK || rec.Body.String() != mypathHTML {
		t.Errorf("GET mypath/ with 404.html present = %d, body %q; want 200 %q", rec.Code, rec.Body.String(), mypathHTML)
	}
}

func TestSubfolderFileVsFolderPrecedence(t *testing.T) {
	s := newTestServer(t, "test-key")
	base := createTestBin(t, s, "test-key")

	// Plain file only: unslashed serves the file; trailing slash is 404 and never serves the plain file.
	if rec := put(t, s, base+"item", "test-key", "plain item"); rec.Code != http.StatusCreated {
		t.Fatalf("PUT item = %d, want %d", rec.Code, http.StatusCreated)
	}
	if rec := get(t, s, base+"item"); rec.Code != http.StatusOK || rec.Body.String() != "plain item" {
		t.Errorf("GET item = %d, body %q; want 200 \"plain item\"", rec.Code, rec.Body.String())
	}
	rec := get(t, s, base+"item/")
	if rec.Code != http.StatusNotFound {
		t.Errorf("GET item/ = %d, body %q; want 404 (never serve plain file on trailing slash)", rec.Code, rec.Body.String())
	} else {
		checkPrettyNotFoundPage(t, rec.Body.String(), "bin content not found")
	}

	// Both exact file "both" and "both/index.html": unslashed serves exact file, slashed serves index.html.
	if rec := put(t, s, base+"both", "test-key", "exact file body"); rec.Code != http.StatusCreated {
		t.Fatalf("PUT both = %d, want %d", rec.Code, http.StatusCreated)
	}
	if rec := put(t, s, base+"both/index.html", "test-key", "<h1>folder index</h1>"); rec.Code != http.StatusCreated {
		t.Fatalf("PUT both/index.html = %d, want %d", rec.Code, http.StatusCreated)
	}
	if rec := get(t, s, base+"both"); rec.Code != http.StatusOK || rec.Body.String() != "exact file body" {
		t.Errorf("GET both = %d, body %q; want 200 \"exact file body\"", rec.Code, rec.Body.String())
	}
	rec = get(t, s, base+"both/")
	if rec.Code != http.StatusOK || rec.Body.String() != "<h1>folder index</h1>" {
		t.Errorf("GET both/ = %d, body %q; want 200 \"<h1>folder index</h1>\"", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); ct != "text/html; charset=utf-8" {
		t.Errorf("GET both/ Content-Type = %q, want text/html; charset=utf-8", ct)
	}
}

func TestSubfolderProtectedBinRequiresAuthBeforeRedirect(t *testing.T) {
	s := newTestServer(t, "test-key")
	base := createTestBinWithPassword(t, s, "sesame")
	hash := strings.Trim(base, "/")

	const secretHTML = "<h1>top secret</h1>"
	req := httptest.NewRequest(http.MethodPut, base+"secret/index.html", strings.NewReader(secretHTML))
	req.Header.Set("X-API-Key", "test-key")
	req.SetBasicAuth(hash, "sesame")
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("PUT secret/index.html = %d, want %d; body %q", rec.Code, http.StatusCreated, rec.Body.String())
	}

	// Unauthenticated requests to both unslashed and slashed subfolder must return 401 (never 301).
	for _, p := range []string{"secret", "secret/"} {
		rec := get(t, s, base+p)
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("unauthenticated GET %s = %d, want 401; Location %q", p, rec.Code, rec.Header().Get("Location"))
		}
		if www := rec.Header().Get("WWW-Authenticate"); www != `Basic realm="sandbin"` {
			t.Errorf("unauthenticated GET %s WWW-Authenticate = %q, want Basic realm=\"sandbin\"", p, www)
		}
		if loc := rec.Header().Get("Location"); loc != "" {
			t.Errorf("unauthenticated GET %s leaked Location = %q", p, loc)
		}
	}

	// Authenticated unslashed request redirects 301 to /{hash}/secret/.
	req = httptest.NewRequest(http.MethodGet, base+"secret", nil)
	req.SetBasicAuth(hash, "sesame")
	rec = httptest.NewRecorder()
	s.ServeHTTP(rec, req)
	if rec.Code != http.StatusMovedPermanently || rec.Header().Get("Location") != base+"secret/" {
		t.Errorf("authenticated GET secret = %d, Location %q; want 301 %q", rec.Code, rec.Header().Get("Location"), base+"secret/")
	}

	// Authenticated slashed request serves secret/index.html at 200.
	req = httptest.NewRequest(http.MethodGet, base+"secret/", nil)
	req.SetBasicAuth(hash, "sesame")
	rec = httptest.NewRecorder()
	s.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || rec.Body.String() != secretHTML {
		t.Errorf("authenticated GET secret/ = %d, body %q; want 200 %q", rec.Code, rec.Body.String(), secretHTML)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "text/html; charset=utf-8" {
		t.Errorf("authenticated GET secret/ Content-Type = %q, want text/html; charset=utf-8", ct)
	}
}

func TestGetMalformedTrailingSlashesStay400(t *testing.T) {
	s := newTestServer(t, "test-key")
	base := createTestBin(t, s, "test-key")

	// Seed root and nested index.html so any accidental normalization would serve 200 instead of 400.
	if rec := put(t, s, base+"index.html", "test-key", "<h1>root</h1>"); rec.Code != http.StatusCreated {
		t.Fatalf("PUT index.html = %d, want %d", rec.Code, http.StatusCreated)
	}
	if rec := put(t, s, base+"a/index.html", "test-key", "<h1>a</h1>"); rec.Code != http.StatusCreated {
		t.Fatalf("PUT a/index.html = %d, want %d", rec.Code, http.StatusCreated)
	}

	for _, bad := range []string{"/", "./", "a//", "a/./", "a/../", "../"} {
		rec := get(t, s, base+bad)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("GET %s%s = %d, want %d; body %q", base, bad, rec.Code, http.StatusBadRequest, rec.Body.String())
		}
	}
}
