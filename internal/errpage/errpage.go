// Package errpage renders Sandbin's branded 404 error pages and embeds the 5 CSS-classed
// two-color SVG illustrations designed for them.
//
// Each 404 page is a self-contained, headerless, footerless HTML document parsed once at
// package init: it shares the server's BrandCSS custom properties, ThemeJS dark-theme boot
// script, and /favicon.svg link, pairs a dedicated inline SVG icon with the 404 cause, and
// makes no external font or CDN requests.
package errpage

import (
	_ "embed"
	"html"
	"io"
	"net/url"
	"text/template"
)

// Embedded two-color SVG illustrations. Each uses color-only CSS classes bound to
// --sandbin-purple and --sandbin-amber with light-mode fallbacks and uniquely prefixed IDs.
var (
	//go:embed icon-dug-hole.svg
	IconDugHoleSVG string

	//go:embed icon-empty-bucket.svg
	IconEmptyBucketSVG string

	//go:embed icon-tipped-bucket.svg
	IconTippedBucketSVG string

	//go:embed icon-hiding-mascot.svg
	IconHidingMascotSVG string

	//go:embed icon-melted-sandcastle.svg
	IconMeltedSandcastleSVG string
)

var (
	//go:embed 404-bin-not-found.html
	binNotFoundHTML string

	//go:embed 404-bin-content-not-found.html
	binContentNotFoundHTML string

	//go:embed 404-page-not-found.html
	pageNotFoundHTML string
)

var (
	binNotFoundTemplate        = template.Must(template.New("404-bin-not-found").Parse(binNotFoundHTML))
	binContentNotFoundTemplate = template.Must(template.New("404-bin-content-not-found").Parse(binContentNotFoundHTML))
	pageNotFoundTemplate       = template.Must(template.New("404-page-not-found").Parse(pageNotFoundHTML))
)

// Data holds the caller-supplied values rendered into an error page. BrandCSS is the shared
// CSS variable sheet, ThemeJS is the pre-paint theme boot script, and BinHash (used on
// RenderBinContentNotFound) is the existing bin's eight-hex identifier for the "Open bin home"
// link; it is URL-path-escaped and HTML-escaped before insertion.
type Data struct {
	BrandCSS string
	ThemeJS  string
	BinHash  string
}

type pageData struct {
	Data
	Icon string
}

// RenderBinNotFound writes the 404 page for a missing eight-hex bin.
func RenderBinNotFound(w io.Writer, d Data) error {
	return binNotFoundTemplate.Execute(w, pageData{
		Data: d,
		Icon: IconDugHoleSVG,
	})
}

// RenderBinContentNotFound writes the 404 page for a missing path inside an existing bin.
// When d.BinHash is non-empty, an "Open bin home" button links to /<BinHash>/.
func RenderBinContentNotFound(w io.Writer, d Data) error {
	if d.BinHash != "" {
		d.BinHash = html.EscapeString(url.PathEscape(d.BinHash))
	}
	return binContentNotFoundTemplate.Execute(w, pageData{
		Data: d,
		Icon: IconEmptyBucketSVG,
	})
}

// RenderPageNotFound writes the 404 page for an unrecognized non-bin route.
func RenderPageNotFound(w io.Writer, d Data) error {
	return pageNotFoundTemplate.Execute(w, pageData{
		Data: d,
		Icon: IconTippedBucketSVG,
	})
}
