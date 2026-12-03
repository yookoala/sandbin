package errpage

import (
	"bytes"
	"io"
	"regexp"
	"strings"
	"testing"
)

const (
	sampleCSS     = ":root{--sandbin-purple:#4E1680;--sandbin-amber:#EA9B25}\n:root[data-theme=\"dark\"]{--sandbin-purple:#E2C2FF}"
	sampleThemeJS = "function sandbinToggleTheme() { document.documentElement.setAttribute(\"data-theme\", \"dark\"); }"
)

var (
	svgIDRE    = regexp.MustCompile(`id="([^"]+)"`)
	svgStyleRE = regexp.MustCompile(`(?s)<style>(.*?)</style>`)
)

func TestEmbeddedSVGIconsUseBrandClassesAndDisjointIDs(t *testing.T) {
	icons := []struct {
		name           string
		prefix         string
		svg            string
		hasPurpleStrok bool
		hasAmberStroke bool
	}{
		{"dug-hole", "icon-dug-hole-", IconDugHoleSVG, true, false},
		{"empty-bucket", "icon-empty-bucket-", IconEmptyBucketSVG, false, false},
		{"tipped-bucket", "icon-tipped-bucket-", IconTippedBucketSVG, false, false},
		{"hiding-mascot", "icon-hiding-mascot-", IconHidingMascotSVG, false, true},
		{"melted-sandcastle", "icon-melted-sandcastle-", IconMeltedSandcastleSVG, true, false},
	}

	seenIDs := make(map[string]string)

	for _, tc := range icons {
		t.Run(tc.name, func(t *testing.T) {
			if !strings.Contains(tc.svg, "<svg ") {
				t.Fatalf("%s does not contain <svg", tc.name)
			}
			for _, want := range []string{
				".icon-purple { fill: var(--sandbin-purple, #4E1680); }",
				".icon-amber { fill: var(--sandbin-amber, #EA9B25); }",
			} {
				if !strings.Contains(tc.svg, want) {
					t.Errorf("%s missing CSS rule %q", tc.name, want)
				}
			}
			if tc.hasPurpleStrok {
				want := ".icon-purple-stroke { fill: none; stroke: var(--sandbin-purple, #4E1680); }"
				if !strings.Contains(tc.svg, want) {
					t.Errorf("%s missing CSS rule %q", tc.name, want)
				}
			}
			if tc.hasAmberStroke {
				want := ".icon-amber-stroke { fill: none; stroke: var(--sandbin-amber, #EA9B25); }"
				if !strings.Contains(tc.svg, want) {
					t.Errorf("%s missing CSS rule %q", tc.name, want)
				}
			}

			// Style blocks must stay color-only: geometry attributes belong on SVG elements.
			styleMatch := svgStyleRE.FindStringSubmatch(tc.svg)
			if styleMatch == nil {
				t.Fatalf("%s has no <style> block", tc.name)
			}
			for _, bad := range []string{"stroke-width", "stroke-dasharray", "stroke-linecap", "stroke-linejoin"} {
				if strings.Contains(styleMatch[1], bad) {
					t.Errorf("%s <style> block carries geometry property %q", tc.name, bad)
				}
			}

			// Every id= must carry this icon's unique prefix and never collide across icons.
			matches := svgIDRE.FindAllStringSubmatch(tc.svg, -1)
			if len(matches) == 0 {
				t.Fatalf("%s has no id= attributes", tc.name)
			}
			for _, m := range matches {
				id := m[1]
				if !strings.HasPrefix(id, tc.prefix) {
					t.Errorf("%s id %q does not start with %q", tc.name, id, tc.prefix)
				}
				if prev, dup := seenIDs[id]; dup {
					t.Errorf("id %q collides between %s and %s", id, prev, tc.name)
				}
				seenIDs[id] = tc.name
			}
		})
	}
}

func TestTemplatesParseAtInit(t *testing.T) {
	for name, tmpl := range map[string]any{
		"binNotFoundTemplate":        binNotFoundTemplate,
		"binContentNotFoundTemplate": binContentNotFoundTemplate,
		"pageNotFoundTemplate":       pageNotFoundTemplate,
	} {
		if tmpl == nil {
			t.Fatalf("%s is nil", name)
		}
	}
}

func TestRenderAllThree404Pages(t *testing.T) {
	cases := []struct {
		name      string
		render    func(io.Writer, Data) error
		data      Data
		tagline   string
		icon      string
		wantLinks []string
	}{
		{
			name:    "bin not found",
			render:  RenderBinNotFound,
			data:    Data{BrandCSS: sampleCSS, ThemeJS: sampleThemeJS},
			tagline: "bin not found",
			icon:    IconDugHoleSVG,
			wantLinks: []string{
				`href="/">Back to the home page</a>`,
				`href="/docs">Browse documentation</a>`,
			},
		},
		{
			name:    "bin content not found with hash",
			render:  RenderBinContentNotFound,
			data:    Data{BrandCSS: sampleCSS, ThemeJS: sampleThemeJS, BinHash: "a1b2c3d4"},
			tagline: "bin content not found",
			icon:    IconEmptyBucketSVG,
			wantLinks: []string{
				`href="/a1b2c3d4/">Open bin home</a>`,
				`href="/">Back to the home page</a>`,
			},
		},
		{
			name:    "page not found",
			render:  RenderPageNotFound,
			data:    Data{BrandCSS: sampleCSS, ThemeJS: sampleThemeJS},
			tagline: "page not found",
			icon:    IconTippedBucketSVG,
			wantLinks: []string{
				`href="/">Back to the home page</a>`,
				`href="/docs">Browse documentation</a>`,
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var buf bytes.Buffer
			if err := tc.render(&buf, tc.data); err != nil {
				t.Fatalf("render %s: %v", tc.name, err)
			}
			body := buf.String()

			for _, want := range []string{
				"<!doctype html>",
				`<meta charset="utf-8">`,
				`<meta name="viewport" content="width=device-width, initial-scale=1">`,
				"<title>404 Not Found</title>",
				`<link rel="icon" type="image/svg+xml" href="/favicon.svg">`,
				sampleCSS,
				sampleThemeJS,
				tc.icon,
				"<h1>404 Not Found</h1>",
				`<p class="tagline">` + tc.tagline + `</p>`,
			} {
				if !strings.Contains(body, want) {
					t.Errorf("%s missing %q", tc.name, want)
				}
			}

			// Favicon and theme script sit before </head>.
			headEnd := strings.Index(body, "</head>")
			if headEnd < 0 {
				t.Fatalf("%s missing </head>", tc.name)
			}
			if idx := strings.Index(body, `<link rel="icon" type="image/svg+xml" href="/favicon.svg">`); idx < 0 || idx > headEnd {
				t.Errorf("%s favicon link not inside <head>", tc.name)
			}
			if idx := strings.Index(body, sampleThemeJS); idx < 0 || idx > headEnd {
				t.Errorf("%s ThemeJS not inside <head>", tc.name)
			}

			for _, link := range tc.wantLinks {
				if !strings.Contains(body, link) {
					t.Errorf("%s missing action link %q", tc.name, link)
				}
			}

			// No header, no footer, no leftover tokens, no external font/CDN requests.
			for _, gone := range []string{
				"<header",
				"<footer",
				"{{",
				"fonts.googleapis.com",
				"fonts.gstatic.com",
				`<link rel="stylesheet"`,
				"<script src=",
				"logo-dark",
			} {
				if strings.Contains(body, gone) {
					t.Errorf("%s unexpectedly contains %q", tc.name, gone)
				}
			}
		})
	}
}

func TestRenderBinContentNotFoundWithoutBinHash(t *testing.T) {
	var buf bytes.Buffer
	if err := RenderBinContentNotFound(&buf, Data{
		BrandCSS: sampleCSS,
		ThemeJS:  sampleThemeJS,
	}); err != nil {
		t.Fatalf("RenderBinContentNotFound(empty BinHash): %v", err)
	}
	body := buf.String()

	if strings.Contains(body, "Open bin home") {
		t.Errorf("empty BinHash should omit Open bin home button:\n%s", body)
	}
	if strings.Contains(body, `href="//"`) {
		t.Errorf("empty BinHash emitted broken link href=\"//\":\n%s", body)
	}
	if !strings.Contains(body, `href="/">Back to the home page</a>`) {
		t.Errorf("empty BinHash missing home page button:\n%s", body)
	}
}

func TestRenderBinContentNotFoundEscapesHostileBinHash(t *testing.T) {
	var buf bytes.Buffer
	hostile := `dead" onclick="alert(1)"><script>x</script>`
	if err := RenderBinContentNotFound(&buf, Data{
		BrandCSS: sampleCSS,
		ThemeJS:  sampleThemeJS,
		BinHash:  hostile,
	}); err != nil {
		t.Fatalf("RenderBinContentNotFound(hostile): %v", err)
	}
	body := buf.String()

	for _, bad := range []string{`onclick="alert(1)"`, "<script>x</script>"} {
		if strings.Contains(body, bad) {
			t.Errorf("hostile BinHash broke out into markup (%q):\n%s", bad, body)
		}
	}
	if !strings.Contains(body, "Open bin home</a>") {
		t.Errorf("expected escaped Open bin home link in:\n%s", body)
	}
}
