package main

import (
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/urfave/cli/v2"
)

func colorFlag() cli.Flag {
	return &cli.StringFlag{
		Name:  "color",
		Value: "auto",
		Usage: "colorize output: always, auto, or no (yes aliases always)",
	}
}

// styler wraps text in ANSI SGR codes when enabled is true.
type styler struct {
	enabled bool
}

func newStyler(mode string, jsonOut bool, out io.Writer) (styler, error) {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "", "auto":
		if jsonOut {
			return styler{enabled: false}, nil
		}
		if os.Getenv("NO_COLOR") != "" {
			return styler{enabled: false}, nil
		}
		term := os.Getenv("TERM")
		if term == "" || term == "dumb" {
			return styler{enabled: false}, nil
		}
		return styler{enabled: isTerminal(out)}, nil
	case "always", "yes":
		if jsonOut {
			return styler{enabled: false}, nil
		}
		return styler{enabled: true}, nil
	case "no":
		return styler{enabled: false}, nil
	default:
		return styler{}, fmt.Errorf("invalid --color value %q: must be always, yes, auto, or no", mode)
	}
}

func (s styler) wrap(code, text string) string {
	if !s.enabled || text == "" {
		return text
	}
	return "\x1b[" + code + "m" + text + "\x1b[0m"
}

func (s styler) bold(text string) string   { return s.wrap("1", text) }
func (s styler) dim(text string) string    { return s.wrap("2", text) }
func (s styler) red(text string) string    { return s.wrap("31", text) }
func (s styler) green(text string) string  { return s.wrap("32", text) }
func (s styler) yellow(text string) string { return s.wrap("33", text) }
func (s styler) cyan(text string) string   { return s.wrap("36", text) }
