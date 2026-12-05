package main

import (
	"strings"
	"testing"
	"time"
)

func TestANSIToHTMLPlain(t *testing.T) {
	got := ansiToHTML("plain text")
	want := `<pre class="ansi">plain text</pre>`
	if got != want {
		t.Errorf("ansiToHTML(plain) = %q, want %q", got, want)
	}
}

func TestANSIToHTMLBoldColorReset(t *testing.T) {
	got := ansiToHTML("\x1b[1;31mred bold\x1b[0m plain")
	want := `<pre class="ansi"><span style="color:#aa0000;font-weight:bold">red bold</span> plain</pre>`
	if got != want {
		t.Errorf("bold + color + reset = %q, want %q", got, want)
	}

	got = ansiToHTML("\x1b[32mgreen\x1b[39m default")
	want = `<pre class="ansi"><span style="color:#00aa00">green</span> default</pre>`
	if got != want {
		t.Errorf("color then 39 = %q, want %q", got, want)
	}

	got = ansiToHTML("\x1b[1mbold\x1b[22mnormal")
	want = `<pre class="ansi"><span style="font-weight:bold">bold</span>normal</pre>`
	if got != want {
		t.Errorf("bold then 22 = %q, want %q", got, want)
	}
}

func TestANSIToHTMLAttributes(t *testing.T) {
	got := ansiToHTML("\x1b[2;3;4mfaint italic under\x1b[22;23;24m rest")
	want := `<pre class="ansi"><span style="opacity:0.5;font-style:italic;text-decoration:underline">faint italic under</span> rest</pre>`
	if got != want {
		t.Errorf("attributes = %q, want %q", got, want)
	}

	got = ansiToHTML("\x1b[7minverted\x1b[27m plain")
	want = `<pre class="ansi"><span style="color:#ffffff;background-color:#000000">inverted</span> plain</pre>`
	if got != want {
		t.Errorf("inverse = %q, want %q", got, want)
	}

	got = ansiToHTML("\x1b[41mred background\x1b[49m plain")
	want = `<pre class="ansi"><span style="background-color:#aa0000">red background</span> plain</pre>`
	if got != want {
		t.Errorf("background = %q, want %q", got, want)
	}
}

func TestANSIToHTMLColors(t *testing.T) {
	cases := []struct {
		seq  string
		want string
	}{
		{"\x1b[30mblack\x1b[0m", `<span style="color:#000000">black</span>`},
		{"\x1b[37mwhite\x1b[0m", `<span style="color:#aaaaaa">white</span>`},
		{"\x1b[93mbright yellow\x1b[0m", `<span style="color:#ffff55">bright yellow</span>`},
		{"\x1b[104mbright blue bg\x1b[0m", `<span style="background-color:#5555ff">bright blue bg</span>`},
		{"\x1b[38;5;196mfg cube\x1b[0m", `<span style="color:#ff0000">fg cube</span>`},
		{"\x1b[38;5;21mfg cube\x1b[0m", `<span style="color:#0000ff">fg cube</span>`},
		{"\x1b[48;5;46mbg cube\x1b[0m", `<span style="background-color:#00ff00">bg cube</span>`},
		{"\x1b[38;5;232mdark grey\x1b[0m", `<span style="color:#080808">dark grey</span>`},
		{"\x1b[38;5;255mlight grey\x1b[0m", `<span style="color:#eeeeee">light grey</span>`},
		{"\x1b[38;5;196;48;5;21mboth\x1b[0m", `<span style="color:#ff0000;background-color:#0000ff">both</span>`},
		{"\x1b[38;2;255;100;0mtruecolor\x1b[0m", `<span style="color:#ff6400">truecolor</span>`},
		{"\x1b[48;2;28;30;36mbg truecolor\x1b[0m", `<span style="background-color:#1c1e24">bg truecolor</span>`},
		{"\x1b[38;2;255;100;0;48;2;15;23;42mboth rgb\x1b[0m", `<span style="color:#ff6400;background-color:#0f172a">both rgb</span>`},
		{"\x1b[38;2;94,234,212mcomma fg\x1b[0m", `<span style="color:#5eead4">comma fg</span>`},
		{"\x1b[48;2;28,30,36mcomma bg\x1b[0m", `<span style="background-color:#1c1e24">comma bg</span>`},
		{"\x1b[1;38;2;94,234,212mOption B\x1b[0m", `<span style="color:#5eead4;font-weight:bold">Option B</span>`},
		{"\x1b[38:2:94:234:212mcolon fg\x1b[0m", `<span style="color:#5eead4">colon fg</span>`},
		{"\x1b[38:2::94:234:212mcolon cs fg\x1b[0m", `<span style="color:#5eead4">colon cs fg</span>`},
		{"\x1b[48:2::28:30:36mcolon cs bg\x1b[0m", `<span style="background-color:#1c1e24">colon cs bg</span>`},
		{"\x1b[38:5:196mcolon 256 fg\x1b[0m", `<span style="color:#ff0000">colon 256 fg</span>`},
		{"\x1b[48:5:46mcolon 256 bg\x1b[0m", `<span style="background-color:#00ff00">colon 256 bg</span>`},
	}
	for _, c := range cases {
		got := ansiToHTML(c.seq)
		want := `<pre class="ansi">` + c.want + `</pre>`
		if got != want {
			t.Errorf("ansiToHTML(%q) = %q, want %q", c.seq, got, want)
		}
	}
}

func TestANSIToHTMLEscapesHTML(t *testing.T) {
	got := ansiToHTML("<script>alert(1)</script>\x1b[1m<b>bold</b>\x1b[0m")
	want := `<pre class="ansi">&lt;script&gt;alert(1)&lt;/script&gt;<span style="font-weight:bold">&lt;b&gt;bold&lt;/b&gt;</span></pre>`
	if got != want {
		t.Errorf("escaping = %q, want %q", got, want)
	}
}

func TestANSIToHTMLOtherSequences(t *testing.T) {
	got := ansiToHTML("\x1b[2Jcleared")
	want := `<pre class="ansi">cleared</pre>`
	if got != want {
		t.Errorf("non-SGR sequence = %q, want %q", got, want)
	}

	got = ansiToHTML("\x1b[?25lhidden cursor\x1b[?25h")
	want = `<pre class="ansi">hidden cursor</pre>`
	if got != want {
		t.Errorf("private-mode CSI = %q, want %q", got, want)
	}

	got = ansiToHTML("\x1b[38;2;300;0;1mbad rgb\x1b[0m")
	want = `<pre class="ansi">bad rgb</pre>`
	if got != want {
		t.Errorf("out-of-range truecolor = %q, want %q", got, want)
	}

	got = ansiToHTML("\x1b[38;2mshort\x1b[0m")
	want = `<pre class="ansi">short</pre>`
	if got != want {
		t.Errorf("truncated truecolor = %q, want %q", got, want)
	}

	got = ansiToHTML("\x1b[31")
	want = `<pre class="ansi"></pre>`
	if got != want {
		t.Errorf("truncated CSI at EOF = %q, want %q", got, want)
	}

	got = ansiToHTML("\x1b[31\nnext")
	want = "<pre class=\"ansi\">\nnext</pre>"
	if got != want {
		t.Errorf("truncated CSI before newline = %q, want %q", got, want)
	}

	got = ansiToHTML("\x1b[31\x1b[32mgreen\x1b[0m")
	want = `<pre class="ansi"><span style="color:#00aa00">green</span></pre>`
	if got != want {
		t.Errorf("truncated CSI before next ESC = %q, want %q", got, want)
	}

	got = ansiToHTML("\x1b[1m\x1b[?mbold\x1b[0m")
	want = `<pre class="ansi"><span style="font-weight:bold">bold</span></pre>`
	if got != want {
		t.Errorf("non-integer SGR param should not reset style = %q, want %q", got, want)
	}

	got = ansiToHTML("\x1b[mreset only")
	want = `<pre class="ansi">reset only</pre>`
	if got != want {
		t.Errorf("bare reset = %q, want %q", got, want)
	}

	got = ansiToHTML("one\rframe\r\ntwo")
	want = "<pre class=\"ansi\">oneframe\ntwo</pre>"
	if got != want {
		t.Errorf("carriage returns = %q, want %q", got, want)
	}

	got = ansiToHTML("a\nb\x1b[1m\nbold\n\x1b[0mplain")
	want = "<pre class=\"ansi\">a\nb<span style=\"font-weight:bold\">\nbold\n</span>plain</pre>"
	if got != want {
		t.Errorf("newlines = %q, want %q", got, want)
	}
}

func TestANSIToHTMLTruecolorCommaLayout(t *testing.T) {
	input := "\x1b[1;38;2;94,234,212mOption B — Accent command row\x1b[0m\n" +
		"\x1b[48;2;28,30,36m  \x1b[1m\x1b[38;2;148,163,184mSessions\x1b[0m\n"
	got := ansiToHTML(input)
	want := `<pre class="ansi">` +
		`<span style="color:#5eead4;font-weight:bold">Option B — Accent command row</span>` + "\n" +
		`<span style="background-color:#1c1e24">  </span>` +
		`<span style="color:#94a3b8;background-color:#1c1e24;font-weight:bold">Sessions</span>` + "\n" +
		`</pre>`
	if got != want {
		t.Errorf("truecolor comma layout =\n%s\nwant:\n%s", got, want)
	}
}

// A 1 MiB log of same-style segments used to be quadratic, because every segment
// was appended to the previous run with string +=[].
func TestANSIToHTMLStaysLinearOnSegmentHeavyInput(t *testing.T) {
	input := strings.Repeat("\x1b[32mok\x1b[32m ", 1<<16)
	start := time.Now()
	got := ansiToHTML(input)
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Errorf("rendering %d bytes of segments took %v, want well under 1s", len(input), elapsed)
	}
	if n := strings.Count(got, "<span"); n != 1 {
		t.Errorf("%d spans, want the same-style segments merged into 1", n)
	}
	if !strings.HasPrefix(got, `<pre class="ansi"><span style="color:#00aa00">ok ok ok`) ||
		!strings.HasSuffix(got, "</span></pre>") {
		t.Errorf("rendered output has the wrong shape: %.80q ... %.40q", got, got[len(got)-40:])
	}
}
