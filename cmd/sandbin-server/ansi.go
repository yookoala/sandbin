package main

import (
	"fmt"
	"html"
	"strconv"
	"strings"
)

// Browser defaults, used when a color has to be swapped by inverse video.
const (
	defaultFG = "#000000"
	defaultBG = "#ffffff"
)

// style is the SGR state a run of text carries.
type style struct {
	bold, faint, italic, underline, inverse bool
	fg, bg                                  string
}

type ansiRun struct {
	text string
	st   style
}

// ansiToHTML turns ANSI text into a <pre> with inline-styled spans so a browser
// can read a terminal capture.
// shortcut: carriage-return line overwrite is not modelled; \r is dropped, so a
// progress bar that redraws one line shows every frame glued together.
func ansiToHTML(s string) string {
	var b strings.Builder
	b.WriteString(`<pre class="ansi">`)
	for _, run := range parseANSI(s) {
		text := html.EscapeString(run.text)
		if css := run.st.css(); css != "" {
			fmt.Fprintf(&b, `<span style="%s">%s</span>`, css, text)
		} else {
			b.WriteString(text)
		}
	}
	b.WriteString("</pre>")
	return b.String()
}

// parseANSI splits text into runs, each with the style its escape sequences asked for.
func parseANSI(s string) []ansiRun {
	var runs []ansiRun
	st := style{}
	runStyle := st
	var cur strings.Builder
	flush := func() {
		if cur.Len() > 0 {
			runs = append(runs, ansiRun{text: cur.String(), st: runStyle})
			cur.Reset()
		}
	}
	// Each chunk is written once into the builder, so a log made of thousands of
	// same-style segments stays linear instead of re-copying the run every time.
	add := func(text string) {
		if st != runStyle {
			flush()
			runStyle = st
		}
		cur.WriteString(strings.ReplaceAll(text, "\r", ""))
	}

	for i := 0; i < len(s); {
		if s[i] != 0x1b {
			end := i
			for end < len(s) && s[end] != 0x1b {
				end++
			}
			add(s[i:end])
			i = end
			continue
		}

		j := i + 1
		if j < len(s) && s[j] == '[' {
			j++
			start := j
			// ECMA-48 CSI: parameter (0x30-0x3f) and intermediate (0x20-0x2f) bytes,
			// terminated by a final byte in 0x40-0x7e. Scanning 0x20-0x3f together also
			// covers comma-separated RGB parameters like 38;2;94,234,212m.
			for j < len(s) && s[j] >= 0x20 && s[j] <= 0x3f {
				j++
			}
			if j < len(s) && s[j] >= 0x40 && s[j] <= 0x7e {
				if s[j] == 'm' {
					applySGR(&st, s[start:j])
				}
				j++
			}
		}
		// shortcut: escape sequences that are not SGR are dropped, not rendered.
		i = j
	}
	flush()
	return runs
}

// applySGR interprets the parameters of a CSI ... m sequence.
func applySGR(st *style, params string) {
	parts := strings.Split(params, ";")
	for i := 0; i < len(parts); i++ {
		if parts[i] == "" {
			*st = style{} // an empty parameter means reset
			continue
		}
		if strings.ContainsRune(parts[i], ':') {
			applyColonColor(st, parts[i])
			continue
		}
		n, err := strconv.Atoi(parts[i])
		if err != nil {
			continue
		}
		switch {
		case n == 0:
			*st = style{}
		case n == 1:
			st.bold, st.faint = true, false
		case n == 2:
			st.bold, st.faint = false, true
		case n == 3:
			st.italic = true
		case n == 4:
			st.underline = true
		case n == 7:
			st.inverse = true
		case n == 22:
			st.bold, st.faint = false, false
		case n == 23:
			st.italic = false
		case n == 24:
			st.underline = false
		case n == 27:
			st.inverse = false
		case n >= 30 && n <= 37:
			st.fg = xtermColor(n - 30)
		case n == 39:
			st.fg = ""
		case n >= 40 && n <= 47:
			st.bg = xtermColor(n - 40)
		case n == 49:
			st.bg = ""
		case n >= 90 && n <= 97:
			st.fg = xtermColor(n - 90 + 8)
		case n >= 100 && n <= 107:
			st.bg = xtermColor(n - 100 + 8)
		case n == 38 || n == 48:
			if i+1 >= len(parts) {
				continue
			}
			var color string
			switch parts[i+1] {
			case "5":
				if i+2 < len(parts) {
					if c, err := strconv.Atoi(parts[i+2]); err == nil && c >= 0 && c < 256 {
						color = xtermColor(c)
					}
					i += 2
				} else {
					i++
				}
			case "2":
				if i+2 < len(parts) && strings.ContainsRune(parts[i+2], ',') {
					rgb := strings.Split(parts[i+2], ",")
					if len(rgb) == 3 {
						color, _ = parseRGB(rgb[0], rgb[1], rgb[2])
					}
					i += 2
				} else if i+4 < len(parts) {
					color, _ = parseRGB(parts[i+2], parts[i+3], parts[i+4])
					i += 4
				} else {
					i = len(parts) - 1
				}
			}
			if color != "" {
				if n == 38 {
					st.fg = color
				} else {
					st.bg = color
				}
			}
		}
	}
}

// applyColonColor interprets ITU T.416 colon-separated 256-color and truecolor
// parameters such as 38:5:N, 38:2:R:G:B, or 38:2::R:G:B (and 48:... equivalents).
func applyColonColor(st *style, part string) {
	sub := strings.Split(part, ":")
	if len(sub) < 3 || (sub[0] != "38" && sub[0] != "48") {
		return
	}
	var color string
	switch sub[1] {
	case "5":
		if c, err := strconv.Atoi(sub[2]); err == nil && c >= 0 && c < 256 {
			color = xtermColor(c)
		}
	case "2":
		if len(sub) >= 6 {
			color, _ = parseRGB(sub[3], sub[4], sub[5])
		} else if len(sub) == 5 {
			color, _ = parseRGB(sub[2], sub[3], sub[4])
		}
	}
	if color != "" {
		if sub[0] == "38" {
			st.fg = color
		} else {
			st.bg = color
		}
	}
}

func parseRGB(rs, gs, bs string) (string, bool) {
	r, err1 := strconv.Atoi(rs)
	g, err2 := strconv.Atoi(gs)
	b, err3 := strconv.Atoi(bs)
	if err1 != nil || err2 != nil || err3 != nil ||
		r < 0 || r > 255 || g < 0 || g > 255 || b < 0 || b > 255 {
		return "", false
	}
	return fmt.Sprintf("#%02x%02x%02x", r, g, b), true
}

// css renders the style as an inline style attribute value.
func (st style) css() string {
	fg, bg := st.fg, st.bg
	if st.inverse {
		if fg == "" {
			fg = defaultFG
		}
		if bg == "" {
			bg = defaultBG
		}
		fg, bg = bg, fg
	}

	var props []string
	if fg != "" {
		props = append(props, "color:"+fg)
	}
	if bg != "" {
		props = append(props, "background-color:"+bg)
	}
	if st.bold {
		props = append(props, "font-weight:bold")
	}
	if st.faint {
		props = append(props, "opacity:0.5")
	}
	if st.italic {
		props = append(props, "font-style:italic")
	}
	if st.underline {
		props = append(props, "text-decoration:underline")
	}
	return strings.Join(props, ";")
}

// The 16 base xterm colors; 16-255 are computed from them.
var xtermBase = []string{
	"#000000", "#aa0000", "#00aa00", "#aa5500", "#0000aa", "#aa00aa", "#00aaaa", "#aaaaaa",
	"#555555", "#ff5555", "#55ff55", "#ffff55", "#5555ff", "#ff55ff", "#55ffff", "#ffffff",
}

var cubeLevels = []int{0, 95, 135, 175, 215, 255}

// xtermColor maps a 256-color palette index to a hex color.
func xtermColor(n int) string {
	switch {
	case n < 16:
		return xtermBase[n]
	case n < 232:
		n -= 16
		return fmt.Sprintf("#%02x%02x%02x", cubeLevels[n/36], cubeLevels[(n/6)%6], cubeLevels[n%6])
	case n < 256:
		grey := 8 + (n-232)*10
		return fmt.Sprintf("#%02x%02x%02x", grey, grey, grey)
	}
	return ""
}
