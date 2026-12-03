// Package sandbin carries the module-root files the cmd programs embed.
package sandbin

import "embed"

// PreviewSkillMD is the agent skill template served at /skills/sandbin-preview/SKILL.md;
// sandbin renders its {{.Base}} with the address the request arrived at, so every
// served copy names the exact server the visitor downloaded it from.
//
//go:embed skills/sandbin-preview/SKILL.md
var PreviewSkillMD string

// InstallScript is the one-liner installer template served at
// /skills/sandbin-preview/install.sh; sandbin renders its {{.Base}} with the address
// the request arrived at before writing it out.
//
//go:embed skills/sandbin-preview/install.sh
var InstallScript string

// UsageDocs is the usage documentation tree the server renders under /docs: the nine
// docs/usages/*.md files travel inside the binary, so a running server never reads docs/
// from disk and a container image needs no docs volume.
//
//go:embed docs/usages/*.md
var UsageDocs embed.FS

// LogoSVG is the markup of docs/assets/sandbin-logo.svg. Its CSS classes bind to
// --sandbin-purple and --sandbin-amber with light-mode fallbacks, so rendered pages inline
// it once and let :root[data-theme="dark"] recolor it without duplicating a dark twin.
//
//go:embed docs/assets/sandbin-logo.svg
var LogoSVG string

// LogoDarkSVG is the markup of docs/assets/sandbin-logo-dark.svg, the standalone dark-theme
// wordmark kept for external dark contexts and direct asset links.
//
//go:embed docs/assets/sandbin-logo-dark.svg
var LogoDarkSVG string

// FaviconSVG is the markup of docs/assets/sandbin-favicon.svg, the 1:1 square mark served at
// /favicon.svg for Sandbin's own pages.
//
//go:embed docs/assets/sandbin-favicon.svg
var FaviconSVG string
