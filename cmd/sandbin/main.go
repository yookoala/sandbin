// Command sandbin is the CLI client for publishing HTML, markdown, ANSI and binary
// previews to a sandbin server.
package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/urfave/cli/v2"
	"github.com/yookoala/sandbin/internal/version"
)

const (
	defaultURL          = "http://127.0.0.1:8080"
	maxPathLen          = 512
	maxPathSegs         = 16
	maxTitleBytes       = 200
	maxDescriptionBytes = 2000
	maxPasswordBytes    = 72
)

var (
	maxBodyBytes      int64 = 100 << 20 // 100 MiB per PUT
	maxArchiveEntries int64 = 1000
	maxExtractTotal   int64 = 512 << 20 // 512 MiB unpacked
)

func main() {
	if err := run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr); err != nil {
		os.Exit(1)
	}
}

func run(args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	return newClientApp(stdin, stdout, stderr).Run(append([]string{"sandbin"}, reorderClientArgs(args)...))
}

// reorderClientArgs moves known flags ahead of positional arguments for subcommands
// like `bin delete dir -r` or `bin upload file.txt --path sub`, because Go's flag
// package stops parsing flags at the first non-flag argument.
func reorderClientArgs(args []string) []string {
	prefixLen := 0
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		prefixLen = 1
		if (args[0] == "bin" || args[0] == "bins") && len(args) > 1 && !strings.HasPrefix(args[1], "-") {
			prefixLen = 2
		}
	}
	prefix := args[:prefixLen]
	tail := args[prefixLen:]

	valueFlags := map[string]bool{
		"--url": true, "--api-key": true, "--color": true, "--bin": true,
		"--title": true, "--desc": true, "--password": true,
		"--path": true, "--rename": true, "--name": true, "--exclude": true,
	}
	boolFlags := map[string]bool{
		"--json": true, "--help": true, "-h": true, "--version": true, "-v": true,
		"--reinit": true, "--no-password": true, "--archive": true,
		"--no-extract": true, "-r": true, "--recursive": true,
	}
	var flags, rest []string
	for i := 0; i < len(tail); i++ {
		a := tail[i]
		if a == "--" {
			rest = append(rest, tail[i:]...)
			break
		}
		if boolFlags[a] {
			flags = append(flags, a)
			continue
		}
		if eq := strings.IndexByte(a, '='); eq > 0 && valueFlags[a[:eq]] {
			flags = append(flags, a)
			continue
		}
		if valueFlags[a] {
			flags = append(flags, a)
			if i+1 < len(tail) {
				i++
				flags = append(flags, tail[i])
			}
			continue
		}
		rest = append(rest, a)
	}
	out := make([]string, 0, len(args))
	out = append(out, prefix...)
	out = append(out, flags...)
	out = append(out, rest...)
	return out
}

func newClientApp(stdin io.Reader, stdout, stderr io.Writer) *cli.App {
	hook := usageError(stderr)
	return &cli.App{
		Name:         "sandbin",
		Usage:        "publish HTML, markdown, ANSI and binary previews to a sandbin server",
		Version:      version.String(),
		Writer:       stdout,
		ErrWriter:    stderr,
		OnUsageError: hook,
		ExitErrHandler: func(_ *cli.Context, err error) {
			if exitErr, ok := err.(cli.ExitCoder); ok && exitErr.Error() != "" {
				fmt.Fprintln(stderr, exitErr.Error())
			}
		},
		Commands: []*cli.Command{
			pingCommand(stdout, stderr, hook),
			initCommand(stdin, stdout, stderr, hook),
			binsCommand(stdout, stderr, hook),
			binCommand(stdin, stdout, stderr, hook),
		},
	}
}

func usageError(stderr io.Writer) cli.OnUsageErrorFunc {
	return func(c *cli.Context, err error, isCommand bool) error {
		fmt.Fprintf(stderr, "Incorrect Usage: %s\n\n", err)
		switch {
		case !isCommand:
			cli.HelpPrinter(stderr, cli.AppHelpTemplate, c.App)
		case len(c.Command.Subcommands) > 0:
			cli.HelpPrinter(stderr, cli.SubcommandHelpTemplate, c.Command)
		default:
			cli.HelpPrinter(stderr, cli.CommandHelpTemplate, c.Command)
		}
		return err
	}
}

func settingFlags() []cli.Flag {
	return []cli.Flag{
		&cli.StringFlag{Name: "url", Usage: "sandbin server URL (default: SANDBIN_URL or .sandbin.yaml)"},
		&cli.StringFlag{Name: "api-key", Usage: "API key (default: SANDBIN_API_KEY or .sandbin.yaml)"},
	}
}

func commonFlags() []cli.Flag {
	return []cli.Flag{
		jsonFlag(),
		colorFlag(),
	}
}

func jsonFlag() cli.Flag {
	return &cli.BoolFlag{Name: "json", Usage: "print one JSON report on stdout"}
}

type settings struct {
	base     string
	apiKey   string
	password string
	cfg      clientConfig
	cfgFound bool
}

// readSettings resolves connection settings with precedence: flag > env > inherited .sandbin.yaml.
func readSettings(c *cli.Context, dir string) (settings, error) {
	cfg, cfgFound, err := readInheritedConfig(dir)
	if err != nil {
		return settings{}, err
	}
	base := c.String("url")
	if base == "" {
		base = os.Getenv("SANDBIN_URL")
	}
	if base == "" && cfgFound {
		base = cfg.URL
	}
	if base == "" {
		return settings{}, errors.New("no server URL: pass --url, set SANDBIN_URL or run sandbin init")
	}
	key := c.String("api-key")
	if key == "" {
		key = os.Getenv("SANDBIN_API_KEY")
	}
	if key == "" && cfgFound {
		key = cfg.APIKey
	}
	return settings{
		base:     base,
		apiKey:   key,
		password: os.Getenv("SANDBIN_BIN_PASSWORD"),
		cfg:      cfg,
		cfgFound: cfgFound,
	}, nil
}

func reportFailure(stderr io.Writer, err error) {
	var apiErr *apiError
	if errors.As(err, &apiErr) && apiErr.status == http.StatusUnauthorized {
		fmt.Fprintln(stderr, "sandbin: bin is password-protected; set SANDBIN_BIN_PASSWORD")
		return
	}
	fmt.Fprintln(stderr, "sandbin:", err)
}

func printJSONReport(stdout io.Writer, rep clientReport) {
	if rep.Actions == nil {
		rep.Actions = []clientAction{}
	}
	enc := json.NewEncoder(stdout)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(rep)
}

func failureReport(cl *client, bin string, err error) clientReport {
	var rep clientReport
	rep.Status = "error"
	rep.Bin = bin
	if cl != nil {
		if bin != "" {
			rep.URL = cl.binURL(bin)
		} else if cl.base != nil {
			rep.URL = cl.base.String()
		}
		rep.Actions = cl.actions
	}
	rep.Message = refusalMessage(err)
	return rep
}

func refusalMessage(err error) string {
	var apiErr *apiError
	if errors.As(err, &apiErr) && apiErr.status == http.StatusUnauthorized {
		return "bin is password-protected; set SANDBIN_BIN_PASSWORD"
	}
	return err.Error()
}

func finishOutcome(err error, cl *client, bin string, jsonOut bool, stdout, stderr io.Writer) error {
	if err == nil {
		return nil
	}
	if jsonOut {
		printJSONReport(stdout, failureReport(cl, bin, err))
		return err
	}
	reportFailure(stderr, err)
	return err
}

// --- ping ---

func pingCommand(stdout, stderr io.Writer, hook cli.OnUsageErrorFunc) *cli.Command {
	flags := append([]cli.Flag{
		&cli.StringFlag{Name: "url", Usage: "sandbin server URL (default: SANDBIN_URL or .sandbin.yaml)"},
	}, commonFlags()...)
	cmd := &cli.Command{
		Name:      "ping",
		Usage:     "check server connectivity via GET /api/health without an API key",
		ArgsUsage: "(no arguments)",
		Flags:     flags,
		Action: func(c *cli.Context) error {
			return runPing(c, stdout, stderr)
		},
	}
	cmd.OnUsageError = hook
	return cmd
}

func runPing(c *cli.Context, stdout, stderr io.Writer) error {
	jsonOut := c.Bool("json")
	var cl *client
	var err error
	defer func() {
		_ = finishOutcome(err, cl, "", jsonOut, stdout, stderr)
	}()

	st, err := newStyler(c.String("color"), jsonOut, stdout)
	if err != nil {
		return err
	}
	if extra := c.Args().Slice(); len(extra) > 0 {
		err = fmt.Errorf("ping takes no arguments, got %q", strings.Join(extra, " "))
		return err
	}

	dir, err := os.Getwd()
	if err != nil {
		return err
	}
	s, err := readSettings(c, dir)
	if err != nil {
		return err
	}
	cl, err = newClient(s.base, "", "")
	if err != nil {
		return err
	}
	latency, err := cl.ping()
	if err != nil {
		return err
	}

	if jsonOut {
		printJSONReport(stdout, clientReport{
			Status:  "ok",
			URL:     cl.base.String(),
			Actions: cl.actions,
		})
		return nil
	}
	fmt.Fprintf(stdout, "%s %s (%s)\n", st.green("ok"), cl.base.String(), latency.Round(1e5))
	return nil
}

// --- init ---

func initCommand(stdin io.Reader, stdout, stderr io.Writer, hook cli.OnUsageErrorFunc) *cli.Command {
	flags := append(settingFlags(),
		&cli.BoolFlag{Name: "reinit", Usage: "overwrite an existing .sandbin.yaml instead of refusing"},
	)
	flags = append(flags, commonFlags()...)
	cmd := &cli.Command{
		Name:      "init",
		Usage:     "settle this project's .sandbin.yaml with a url and key the server has just accepted",
		ArgsUsage: "(no arguments)",
		Flags:     flags,
		Action: func(c *cli.Context) error {
			return runInit(c, stdin, stdout, stderr)
		},
	}
	cmd.OnUsageError = hook
	return cmd
}

func runInit(c *cli.Context, stdin io.Reader, stdout, stderr io.Writer) (err error) {
	jsonOut := c.Bool("json")
	var cl *client
	defer func() {
		if err != nil {
			if jsonOut {
				printJSONReport(stdout, failureReport(cl, "", err))
			} else {
				fmt.Fprintln(stderr, "sandbin:", err)
			}
		}
	}()

	st, err := newStyler(c.String("color"), jsonOut, stdout)
	if err != nil {
		return err
	}
	if extra := c.Args().Slice(); len(extra) > 0 {
		return errors.New("init takes no file arguments: its settings are --url and --api-key")
	}

	dir, err := os.Getwd()
	if err != nil {
		return err
	}
	cfg, cfgFound, err := readConfig(dir)
	if err != nil {
		return err
	}

	reader := bufio.NewReader(stdin)
	reinit := c.Bool("reinit")
	if cfgFound && cfg.URL != "" && cfg.APIKey != "" && !reinit {
		if !isTerminal(stdin) || jsonOut {
			return fmt.Errorf(".sandbin.yaml is already initialized for %s: pass --reinit to overwrite it, or delete the file to start over", cfg.URL)
		}
		fmt.Fprintf(stderr, "sandbin: warning: .sandbin.yaml is already initialized for %s\n", cfg.URL)
		fmt.Fprint(stdout, "re-initialize? [y/N]: ")
		line, _ := reader.ReadString('\n')
		if answer := strings.ToLower(strings.TrimRight(line, "\r\n")); answer != "y" && answer != "yes" {
			fmt.Fprintf(stdout, "left the existing initialization for %s untouched\n", cfg.URL)
			return nil
		}
	}

	flagGiven := c.IsSet("url") && c.String("url") != ""
	keyFlagged := c.IsSet("api-key") && c.String("api-key") != ""
	base := c.String("url")
	if base == "" {
		base = os.Getenv("SANDBIN_URL")
	}
	if base == "" && cfgFound {
		base = cfg.URL
	}
	key := c.String("api-key")
	if key == "" {
		key = os.Getenv("SANDBIN_API_KEY")
	}
	if key == "" && cfgFound {
		key = cfg.APIKey
	}

	typedURL, typedKey := false, false
	if base == "" && isTerminal(stdin) && !jsonOut {
		fmt.Fprintf(stdout, "sandbin_url [%s]: ", defaultURL)
		line, _ := reader.ReadString('\n')
		base = strings.TrimRight(line, "\r\n")
		typedURL = true
		if base == "" && strings.ContainsAny(line, "\r\n") {
			base = defaultURL
		}
	}
	if base == "" {
		return errors.New("no server URL: pass --url or set SANDBIN_URL")
	}
	if key == "" && isTerminal(stdin) && !jsonOut {
		fmt.Fprint(stdout, "api_key: ")
		line, _ := reader.ReadString('\n')
		key = strings.TrimRight(line, "\r\n")
		typedKey = true
	}
	if key == "" {
		return errors.New("no API key: pass --api-key, set SANDBIN_API_KEY or answer the init prompt")
	}

	cl, err = newClient(base, key, "")
	if err != nil {
		return err
	}
	if err := cl.verifyKey(); err != nil {
		return err
	}

	next := clientConfig{Root: cfg.Root}
	if flagGiven || typedURL || (cfgFound && cfg.URL != "") {
		next.URL = base
	}
	if keyFlagged || typedKey || (cfgFound && cfg.APIKey != "") {
		next.APIKey = key
	}
	next.Bin, next.Protected = cfg.Bin, cfg.Protected
	if !cfgFound || cfg.URL != base {
		next.Bin, next.Protected = "", false
	}
	if err := writeConfig(dir, next); err != nil {
		return err
	}
	if err := ensureGitignore(dir); err != nil {
		return err
	}
	if jsonOut {
		printJSONReport(stdout, clientReport{
			Status:  "ok",
			URL:     cl.base.String(),
			Actions: cl.actions,
		})
		return nil
	}
	fmt.Fprintf(stdout, "%s %s\n", st.green("initialized"), base)
	return nil
}

// --- bins ---

func binsCommand(stdout, stderr io.Writer, hook cli.OnUsageErrorFunc) *cli.Command {
	cmd := &cli.Command{
		Name:  "bins",
		Usage: "manage bins (create, list, info, edit, delete)",
		Subcommands: []*cli.Command{
			binsCreateCommand(stdout, stderr, hook),
			binsListCommand(stdout, stderr, hook),
			binsInfoCommand(stdout, stderr, hook),
			binsEditCommand(stdout, stderr, hook),
			binsDeleteCommand(stdout, stderr, hook),
		},
	}
	cmd.OnUsageError = hook
	return cmd
}

func binsCreateCommand(stdout, stderr io.Writer, hook cli.OnUsageErrorFunc) *cli.Command {
	flags := append(settingFlags(),
		&cli.StringFlag{Name: "title", Usage: "short label for the bin"},
		&cli.StringFlag{Name: "desc", Usage: "short description for the bin"},
		&cli.StringFlag{Name: "password", Usage: "password to protect the bin (default: SANDBIN_BIN_PASSWORD)"},
	)
	flags = append(flags, commonFlags()...)
	cmd := &cli.Command{
		Name:      "create",
		Usage:     "create a new bin and save its hash to .sandbin.yaml",
		ArgsUsage: "(no arguments)",
		Flags:     flags,
		Action: func(c *cli.Context) error {
			return runBinsCreate(c, stdout, stderr)
		},
	}
	cmd.OnUsageError = hook
	return cmd
}

func runBinsCreate(c *cli.Context, stdout, stderr io.Writer) error {
	jsonOut := c.Bool("json")
	var cl *client
	var bin string
	var err error
	defer func() {
		_ = finishOutcome(err, cl, bin, jsonOut, stdout, stderr)
	}()

	st, err := newStyler(c.String("color"), jsonOut, stdout)
	if err != nil {
		return err
	}
	if extra := c.Args().Slice(); len(extra) > 0 {
		err = fmt.Errorf("bins create takes no arguments, got %q", strings.Join(extra, " "))
		return err
	}

	title := c.String("title")
	desc := c.String("desc")
	if err = cleanMetadata("title", title, maxTitleBytes); err != nil {
		return err
	}
	if err = cleanMetadata("description", desc, maxDescriptionBytes); err != nil {
		return err
	}

	dir, err := os.Getwd()
	if err != nil {
		return err
	}
	s, err := readSettings(c, dir)
	if err != nil {
		return err
	}
	if s.apiKey == "" {
		err = errors.New("no API key: pass --api-key, set SANDBIN_API_KEY or run sandbin init")
		return err
	}
	password := s.password
	if c.IsSet("password") {
		password = c.String("password")
	}
	if len(password) > maxPasswordBytes {
		err = fmt.Errorf("password over %d bytes", maxPasswordBytes)
		return err
	}

	cl, err = newClient(s.base, s.apiKey, password)
	if err != nil {
		return err
	}
	bin, err = cl.createBin(title, desc)
	if err != nil {
		return err
	}

	localCfg, _, err := readConfig(dir)
	if err != nil {
		return err
	}
	localCfg.Bin = bin
	localCfg.Protected = password != ""
	if err = writeConfig(dir, localCfg); err != nil {
		return err
	}
	if err = ensureGitignore(dir); err != nil {
		return err
	}

	if jsonOut {
		printJSONReport(stdout, clientReport{
			Status:  "ok",
			Bin:     bin,
			URL:     cl.binURL(bin),
			Actions: cl.actions,
		})
		return nil
	}
	fmt.Fprintf(stdout, "%s %s (%s)\n", st.green("created"), st.bold(bin), cl.binURL(bin))
	return nil
}

func binsListCommand(stdout, stderr io.Writer, hook cli.OnUsageErrorFunc) *cli.Command {
	flags := append(settingFlags(), commonFlags()...)
	cmd := &cli.Command{
		Name:      "list",
		Usage:     "list every bin on the server",
		ArgsUsage: "(no arguments)",
		Flags:     flags,
		Action: func(c *cli.Context) error {
			return runBinsList(c, stdout, stderr)
		},
	}
	cmd.OnUsageError = hook
	return cmd
}

func runBinsList(c *cli.Context, stdout, stderr io.Writer) error {
	jsonOut := c.Bool("json")
	var cl *client
	var err error
	defer func() {
		_ = finishOutcome(err, cl, "", jsonOut, stdout, stderr)
	}()

	st, err := newStyler(c.String("color"), jsonOut, stdout)
	if err != nil {
		return err
	}
	if extra := c.Args().Slice(); len(extra) > 0 {
		err = fmt.Errorf("bins list takes no arguments, got %q", strings.Join(extra, " "))
		return err
	}

	dir, err := os.Getwd()
	if err != nil {
		return err
	}
	s, err := readSettings(c, dir)
	if err != nil {
		return err
	}
	if s.apiKey == "" {
		err = errors.New("no API key: pass --api-key, set SANDBIN_API_KEY or run sandbin init")
		return err
	}

	cl, err = newClient(s.base, s.apiKey, "")
	if err != nil {
		return err
	}
	bins, err := cl.listBins()
	if err != nil {
		return err
	}

	if jsonOut {
		printJSONReport(stdout, clientReport{
			Status:  "ok",
			Actions: cl.actions,
		})
		return nil
	}
	if len(bins) == 0 {
		fmt.Fprintln(stdout, "(no bins)")
		return nil
	}
	for _, b := range bins {
		prot := ""
		if b.HasPassword {
			prot = st.yellow(" [protected]")
		}
		line := st.bold(b.Hash) + prot
		if b.Title != "" {
			line += "  " + b.Title
		}
		if b.CreatedAt != "" {
			line += "  " + st.dim(b.CreatedAt)
		}
		fmt.Fprintln(stdout, line)
		fmt.Fprintf(stdout, "  %s\n", st.cyan(cl.binURL(b.Hash)))
	}
	return nil
}

func binsInfoCommand(stdout, stderr io.Writer, hook cli.OnUsageErrorFunc) *cli.Command {
	flags := append(settingFlags(),
		&cli.StringFlag{Name: "bin", Usage: "target bin hash (default: .sandbin.yaml)"},
	)
	flags = append(flags, commonFlags()...)
	cmd := &cli.Command{
		Name:      "info",
		Usage:     "show bin metadata and stored files",
		ArgsUsage: "(no arguments)",
		Flags:     flags,
		Action: func(c *cli.Context) error {
			return runBinsInfo(c, stdout, stderr)
		},
	}
	cmd.OnUsageError = hook
	return cmd
}

func runBinsInfo(c *cli.Context, stdout, stderr io.Writer) error {
	jsonOut := c.Bool("json")
	var cl *client
	var bin string
	var err error
	defer func() {
		_ = finishOutcome(err, cl, bin, jsonOut, stdout, stderr)
	}()

	st, err := newStyler(c.String("color"), jsonOut, stdout)
	if err != nil {
		return err
	}
	if extra := c.Args().Slice(); len(extra) > 0 {
		err = fmt.Errorf("bins info takes no arguments, got %q", strings.Join(extra, " "))
		return err
	}

	dir, err := os.Getwd()
	if err != nil {
		return err
	}
	s, err := readSettings(c, dir)
	if err != nil {
		return err
	}
	bin, err = resolveExistingBin(s, c.String("bin"))
	if err != nil {
		return err
	}

	cl, err = newClient(s.base, s.apiKey, s.password)
	if err != nil {
		return err
	}
	if s.cfgFound && s.cfg.Bin == bin && s.cfg.Protected && s.password == "" && !jsonOut {
		fmt.Fprintf(stderr, "sandbin: warning: bin %s has a password and SANDBIN_BIN_PASSWORD is not set\n", bin)
	}

	info, err := cl.inspectBin(bin)
	if err != nil {
		return err
	}

	if jsonOut {
		printJSONReport(stdout, clientReport{
			Status:  "ok",
			Bin:     bin,
			URL:     cl.binURL(bin),
			Actions: cl.actions,
		})
		return nil
	}

	fmt.Fprintf(stdout, "%s %s\n", st.bold("bin:"), info.Hash)
	fmt.Fprintf(stdout, "%s %s\n", st.bold("url:"), st.cyan(cl.binURL(info.Hash)))
	if info.Title != "" {
		fmt.Fprintf(stdout, "%s %s\n", st.bold("title:"), info.Title)
	}
	if info.Description != "" {
		fmt.Fprintf(stdout, "%s %s\n", st.bold("description:"), info.Description)
	}
	prot := "no"
	if info.HasPassword {
		prot = st.yellow("yes")
	}
	fmt.Fprintf(stdout, "%s %s\n", st.bold("protected:"), prot)
	if info.CreatedAt != "" {
		fmt.Fprintf(stdout, "%s %s\n", st.bold("created:"), info.CreatedAt)
	}
	if len(info.Files) == 0 {
		fmt.Fprintln(stdout, "(no files)")
		return nil
	}
	fmt.Fprintln(stdout, st.bold("files:"))
	for _, f := range info.Files {
		fmt.Fprintf(stdout, "  %s (%d bytes, updated %s)\n", f.Path, f.Size, f.UpdatedAt)
	}
	return nil
}

func binsEditCommand(stdout, stderr io.Writer, hook cli.OnUsageErrorFunc) *cli.Command {
	flags := append(settingFlags(),
		&cli.StringFlag{Name: "bin", Usage: "target bin hash (default: .sandbin.yaml)"},
		&cli.StringFlag{Name: "title", Usage: "new bin title"},
		&cli.StringFlag{Name: "desc", Usage: "new bin description"},
		&cli.StringFlag{Name: "password", Usage: "set or rotate bin password"},
		&cli.BoolFlag{Name: "no-password", Usage: "clear the bin password"},
	)
	flags = append(flags, commonFlags()...)
	cmd := &cli.Command{
		Name:      "edit",
		Usage:     "update a bin's title, description, or password",
		ArgsUsage: "(no arguments)",
		Flags:     flags,
		Action: func(c *cli.Context) error {
			return runBinsEdit(c, stdout, stderr)
		},
	}
	cmd.OnUsageError = hook
	return cmd
}

func runBinsEdit(c *cli.Context, stdout, stderr io.Writer) error {
	jsonOut := c.Bool("json")
	var cl *client
	var bin string
	var err error
	defer func() {
		_ = finishOutcome(err, cl, bin, jsonOut, stdout, stderr)
	}()

	st, err := newStyler(c.String("color"), jsonOut, stdout)
	if err != nil {
		return err
	}
	if extra := c.Args().Slice(); len(extra) > 0 {
		err = fmt.Errorf("bins edit takes no arguments, got %q", strings.Join(extra, " "))
		return err
	}

	titleSet := c.IsSet("title")
	descSet := c.IsSet("desc")
	passSet := c.IsSet("password")
	noPass := c.Bool("no-password")
	if passSet && noPass {
		err = errors.New("cannot use both --password and --no-password")
		return err
	}
	if !titleSet && !descSet && !passSet && !noPass {
		err = errors.New("nothing to update: pass --title, --desc, --password, or --no-password")
		return err
	}

	var titlePtr, descPtr, passPtr *string
	if titleSet {
		v := c.String("title")
		if err = cleanMetadata("title", v, maxTitleBytes); err != nil {
			return err
		}
		titlePtr = &v
	}
	if descSet {
		v := c.String("desc")
		if err = cleanMetadata("description", v, maxDescriptionBytes); err != nil {
			return err
		}
		descPtr = &v
	}
	if passSet {
		v := c.String("password")
		if len(v) > maxPasswordBytes {
			err = fmt.Errorf("password over %d bytes", maxPasswordBytes)
			return err
		}
		passPtr = &v
	} else if noPass {
		v := ""
		passPtr = &v
	}

	dir, err := os.Getwd()
	if err != nil {
		return err
	}
	s, err := readSettings(c, dir)
	if err != nil {
		return err
	}
	if s.apiKey == "" {
		err = errors.New("no API key: pass --api-key, set SANDBIN_API_KEY or run sandbin init")
		return err
	}
	bin, err = resolveExistingBin(s, c.String("bin"))
	if err != nil {
		return err
	}

	cl, err = newClient(s.base, s.apiKey, s.password)
	if err != nil {
		return err
	}
	updated, err := cl.patchBin(bin, titlePtr, descPtr, passPtr)
	if err != nil {
		return err
	}

	if passSet || noPass {
		localCfg, localFound, readErr := readConfig(dir)
		if readErr != nil {
			return readErr
		}
		if localFound && localCfg.Bin == bin {
			localCfg.Protected = updated.HasPassword
			if err = writeConfig(dir, localCfg); err != nil {
				return err
			}
		}
	}

	if jsonOut {
		printJSONReport(stdout, clientReport{
			Status:  "ok",
			Bin:     bin,
			URL:     cl.binURL(bin),
			Actions: cl.actions,
		})
		return nil
	}
	fmt.Fprintf(stdout, "%s %s (%s)\n", st.green("updated"), st.bold(bin), cl.binURL(bin))
	return nil
}

func binsDeleteCommand(stdout, stderr io.Writer, hook cli.OnUsageErrorFunc) *cli.Command {
	flags := append(settingFlags(),
		&cli.StringFlag{Name: "bin", Usage: "target bin hash (default: .sandbin.yaml)"},
	)
	flags = append(flags, commonFlags()...)
	cmd := &cli.Command{
		Name:      "delete",
		Usage:     "delete a bin and all its files",
		ArgsUsage: "(no arguments)",
		Flags:     flags,
		Action: func(c *cli.Context) error {
			return runBinsDelete(c, stdout, stderr)
		},
	}
	cmd.OnUsageError = hook
	return cmd
}

func runBinsDelete(c *cli.Context, stdout, stderr io.Writer) error {
	jsonOut := c.Bool("json")
	var cl *client
	var bin string
	var err error
	defer func() {
		_ = finishOutcome(err, cl, bin, jsonOut, stdout, stderr)
	}()

	st, err := newStyler(c.String("color"), jsonOut, stdout)
	if err != nil {
		return err
	}
	if extra := c.Args().Slice(); len(extra) > 0 {
		err = fmt.Errorf("bins delete takes no arguments, got %q", strings.Join(extra, " "))
		return err
	}

	dir, err := os.Getwd()
	if err != nil {
		return err
	}
	s, err := readSettings(c, dir)
	if err != nil {
		return err
	}
	if s.apiKey == "" {
		err = errors.New("no API key: pass --api-key, set SANDBIN_API_KEY or run sandbin init")
		return err
	}
	bin, err = resolveExistingBin(s, c.String("bin"))
	if err != nil {
		return err
	}

	cl, err = newClient(s.base, s.apiKey, s.password)
	if err != nil {
		return err
	}
	if err = cl.deleteBin(bin); err != nil {
		return err
	}

	localCfg, localFound, readErr := readConfig(dir)
	if readErr != nil {
		return readErr
	}
	if localFound && localCfg.Bin == bin {
		localCfg.Bin = ""
		localCfg.Protected = false
		if err = writeConfig(dir, localCfg); err != nil {
			return err
		}
	}

	if jsonOut {
		printJSONReport(stdout, clientReport{
			Status:  "ok",
			Bin:     bin,
			URL:     cl.binURL(bin),
			Actions: cl.actions,
		})
		return nil
	}
	fmt.Fprintf(stdout, "%s %s\n", st.green("deleted"), bin)
	return nil
}

// --- bin ---

func binCommand(stdin io.Reader, stdout, stderr io.Writer, hook cli.OnUsageErrorFunc) *cli.Command {
	cmd := &cli.Command{
		Name:  "bin",
		Usage: "manage files inside a bin (upload, list, info, delete)",
		Subcommands: []*cli.Command{
			binUploadCommand(stdin, stdout, stderr, hook),
			binListCommand(stdout, stderr, hook),
			binInfoCommand(stdout, stderr, hook),
			binDeleteCommand(stdout, stderr, hook),
		},
	}
	cmd.OnUsageError = hook
	return cmd
}

func binUploadCommand(stdin io.Reader, stdout, stderr io.Writer, hook cli.OnUsageErrorFunc) *cli.Command {
	flags := append(settingFlags(),
		&cli.StringFlag{Name: "bin", Usage: "target bin hash (default: .sandbin.yaml)"},
		&cli.StringFlag{Name: "path", Usage: "target directory prefix inside the bin"},
		&cli.StringFlag{Name: "rename", Usage: "target filename when uploading a single file or piped stdin"},
		&cli.StringFlag{Name: "name", Usage: "target filename when piping stdin"},
		&cli.BoolFlag{Name: "archive", Usage: "package a single folder into .tar.gz and extract on upload"},
		&cli.StringSliceFlag{Name: "exclude", Usage: "glob pattern to exclude under --archive (* vs **)"},
		&cli.BoolFlag{Name: "no-extract", Usage: "store archives as raw files instead of extracting"},
	)
	flags = append(flags, commonFlags()...)
	cmd := &cli.Command{
		Name:      "upload",
		Usage:     "upload files, stdin, or an archived folder into an existing bin",
		ArgsUsage: "[FILES...] or --archive FOLDER",
		Flags:     flags,
		Action: func(c *cli.Context) error {
			return runBinUpload(c, stdin, stdout, stderr)
		},
	}
	cmd.OnUsageError = hook
	return cmd
}

func runBinUpload(c *cli.Context, stdin io.Reader, stdout, stderr io.Writer) error {
	jsonOut := c.Bool("json")
	var cl *client
	var bin string
	var err error
	defer func() {
		_ = finishOutcome(err, cl, bin, jsonOut, stdout, stderr)
	}()

	st, err := newStyler(c.String("color"), jsonOut, stdout)
	if err != nil {
		return err
	}

	archiveMode := c.Bool("archive")
	excludes := c.StringSlice("exclude")
	pathFlag := strings.TrimSpace(c.String("path"))
	renameFlag := strings.TrimSpace(c.String("rename"))
	nameFlag := strings.TrimSpace(c.String("name"))
	noExtract := c.Bool("no-extract")
	args := c.Args().Slice()

	if !archiveMode && len(excludes) > 0 {
		err = errors.New("--exclude is only valid with --archive")
		return err
	}
	if archiveMode && noExtract {
		err = errors.New("--no-extract cannot be used with --archive")
		return err
	}

	var pathPrefix string
	if pathFlag != "" && pathFlag != "/" && pathFlag != "." {
		pathPrefix, err = cleanUploadName(strings.Trim(pathFlag, "/"))
		if err != nil {
			err = fmt.Errorf("--path %q: %v", pathFlag, err)
			return err
		}
	}

	dir, err := os.Getwd()
	if err != nil {
		return err
	}
	s, err := readSettings(c, dir)
	if err != nil {
		return err
	}
	if s.apiKey == "" {
		err = errors.New("no API key: pass --api-key, set SANDBIN_API_KEY or run sandbin init")
		return err
	}
	bin, err = resolveExistingBin(s, c.String("bin"))
	if err != nil {
		return err
	}

	cl, err = newClient(s.base, s.apiKey, s.password)
	if err != nil {
		return err
	}
	cl.noExtract = noExtract

	if archiveMode {
		if renameFlag != "" {
			err = errors.New("--rename cannot be used with --archive")
			return err
		}
		if nameFlag != "" {
			err = errors.New("--name cannot be used with --archive")
			return err
		}
		if len(args) != 1 {
			err = errors.New("--archive requires exactly one folder path")
			return err
		}
		folder, ferr := cleanArchiveFolder(args[0])
		if ferr != nil {
			err = ferr
			return err
		}
		archivePath, aerr := buildArchive(folder, excludes)
		if aerr != nil {
			err = aerr
			return err
		}
		defer os.Remove(archivePath)

		target := "archive.tar.gz"
		if pathPrefix != "" {
			target = pathPrefix + "/" + target
		}
		created, extracted, uerr := uploadFile(cl, bin, archivePath, target)
		if uerr != nil {
			err = uerr
			return err
		}
		if jsonOut {
			printJSONReport(stdout, clientReport{
				Status:  "ok",
				Bin:     bin,
				URL:     cl.binURL(bin),
				Actions: cl.actions,
			})
			return nil
		}
		destURL := cl.binURL(bin)
		if pathPrefix != "" {
			destURL = cl.fileURL(bin, pathPrefix) + "/"
		}
		fmt.Fprintln(stdout, resultLine(st, created, extracted, destURL))
		return nil
	}

	// Single-file or stdin mode.
	if len(args) == 0 {
		if !stdinCarriesUpload(stdin) {
			err = errors.New("no files to upload: pass file paths, --archive <folder>, or pipe stdin with --name")
			return err
		}
		targetName := renameFlag
		if targetName == "" {
			targetName = nameFlag
		} else if nameFlag != "" && nameFlag != renameFlag {
			err = errors.New("cannot use both --name and --rename with different values")
			return err
		}
		if targetName == "" {
			err = errors.New("piped stdin requires --name or --rename")
			return err
		}
		cleanedName, cerr := cleanBaseName(targetName)
		if cerr != nil {
			err = cerr
			return err
		}
		target := cleanedName
		if pathPrefix != "" {
			target = pathPrefix + "/" + cleanedName
		}
		body, rerr := readStdin(stdin)
		if rerr != nil {
			err = rerr
			return err
		}
		created, extracted, uerr := cl.putFile(bin, target, bytes.NewReader(body))
		if uerr != nil {
			err = uerr
			return err
		}
		if jsonOut {
			printJSONReport(stdout, clientReport{
				Status:  "ok",
				Bin:     bin,
				URL:     cl.binURL(bin),
				Actions: cl.actions,
			})
			return nil
		}
		fmt.Fprintln(stdout, resultLine(st, created, extracted, cl.fileURL(bin, target)))
		return nil
	}

	if nameFlag != "" {
		err = errors.New("--name is only for piped stdin; use --rename for a file")
		return err
	}
	if renameFlag != "" && len(args) > 1 {
		err = errors.New("--rename can only be used when uploading a single file")
		return err
	}

	type uploadPair struct {
		localPath  string
		targetPath string
	}
	pairs := make([]uploadPair, 0, len(args))
	seen := make(map[string]bool, len(args))
	for _, src := range args {
		info, serr := os.Stat(src)
		if serr != nil {
			err = serr
			return err
		}
		if info.IsDir() {
			err = fmt.Errorf("%s is a directory; pass --archive to upload a folder", src)
			return err
		}
		base := filepath.Base(src)
		if renameFlag != "" {
			base = renameFlag
		}
		cleanedBase, cerr := cleanBaseName(base)
		if cerr != nil {
			err = cerr
			return err
		}
		target := cleanedBase
		if pathPrefix != "" {
			target = pathPrefix + "/" + cleanedBase
		}
		if seen[target] {
			err = fmt.Errorf("duplicate target filename %q (single-file upload discards relative paths; use --path or --rename)", target)
			return err
		}
		seen[target] = true
		pairs = append(pairs, uploadPair{localPath: src, targetPath: target})
	}

	var lines []string
	for _, p := range pairs {
		created, extracted, uerr := uploadFile(cl, bin, p.localPath, p.targetPath)
		if uerr != nil {
			err = uerr
			return err
		}
		lines = append(lines, resultLine(st, created, extracted, cl.fileURL(bin, p.targetPath)))
	}

	if jsonOut {
		printJSONReport(stdout, clientReport{
			Status:  "ok",
			Bin:     bin,
			URL:     cl.binURL(bin),
			Actions: cl.actions,
		})
		return nil
	}
	for _, line := range lines {
		fmt.Fprintln(stdout, line)
	}
	return nil
}

func binListCommand(stdout, stderr io.Writer, hook cli.OnUsageErrorFunc) *cli.Command {
	flags := append(settingFlags(),
		&cli.StringFlag{Name: "bin", Usage: "target bin hash (default: .sandbin.yaml)"},
	)
	flags = append(flags, commonFlags()...)
	cmd := &cli.Command{
		Name:      "list",
		Usage:     "list files inside a bin",
		ArgsUsage: "(no arguments)",
		Flags:     flags,
		Action: func(c *cli.Context) error {
			return runBinList(c, stdout, stderr)
		},
	}
	cmd.OnUsageError = hook
	return cmd
}

func runBinList(c *cli.Context, stdout, stderr io.Writer) error {
	jsonOut := c.Bool("json")
	var cl *client
	var bin string
	var err error
	defer func() {
		_ = finishOutcome(err, cl, bin, jsonOut, stdout, stderr)
	}()

	st, err := newStyler(c.String("color"), jsonOut, stdout)
	if err != nil {
		return err
	}
	if extra := c.Args().Slice(); len(extra) > 0 {
		err = fmt.Errorf("bin list takes no arguments, got %q", strings.Join(extra, " "))
		return err
	}

	dir, err := os.Getwd()
	if err != nil {
		return err
	}
	s, err := readSettings(c, dir)
	if err != nil {
		return err
	}
	bin, err = resolveExistingBin(s, c.String("bin"))
	if err != nil {
		return err
	}

	cl, err = newClient(s.base, s.apiKey, s.password)
	if err != nil {
		return err
	}
	if s.cfgFound && s.cfg.Bin == bin && s.cfg.Protected && s.password == "" && !jsonOut {
		fmt.Fprintf(stderr, "sandbin: warning: bin %s has a password and SANDBIN_BIN_PASSWORD is not set\n", bin)
	}

	info, err := cl.inspectBin(bin)
	if err != nil {
		return err
	}

	if jsonOut {
		printJSONReport(stdout, clientReport{
			Status:  "ok",
			Bin:     bin,
			URL:     cl.binURL(bin),
			Actions: cl.actions,
		})
		return nil
	}
	if len(info.Files) == 0 {
		fmt.Fprintln(stdout, "(no files)")
		return nil
	}
	for _, f := range info.Files {
		line := fmt.Sprintf("%s  (%d bytes)", st.bold(f.Path), f.Size)
		if f.UpdatedAt != "" {
			line += "  " + st.dim(f.UpdatedAt)
		}
		fmt.Fprintln(stdout, line)
		fmt.Fprintf(stdout, "  %s\n", st.cyan(cl.fileURL(bin, f.Path)))
	}
	return nil
}

func binInfoCommand(stdout, stderr io.Writer, hook cli.OnUsageErrorFunc) *cli.Command {
	flags := append(settingFlags(),
		&cli.StringFlag{Name: "bin", Usage: "target bin hash (default: .sandbin.yaml)"},
	)
	flags = append(flags, commonFlags()...)
	cmd := &cli.Command{
		Name:      "info",
		Usage:     "show metadata for a single file in a bin",
		ArgsUsage: "PATH/TO/FILE.ext",
		Flags:     flags,
		Action: func(c *cli.Context) error {
			return runBinInfo(c, stdout, stderr)
		},
	}
	cmd.OnUsageError = hook
	return cmd
}

func runBinInfo(c *cli.Context, stdout, stderr io.Writer) error {
	jsonOut := c.Bool("json")
	var cl *client
	var bin string
	var err error
	defer func() {
		_ = finishOutcome(err, cl, bin, jsonOut, stdout, stderr)
	}()

	st, err := newStyler(c.String("color"), jsonOut, stdout)
	if err != nil {
		return err
	}
	args := c.Args().Slice()
	if len(args) != 1 {
		err = errors.New("bin info requires exactly one file path")
		return err
	}
	filePath, err := cleanUploadName(args[0])
	if err != nil {
		return err
	}

	dir, err := os.Getwd()
	if err != nil {
		return err
	}
	s, err := readSettings(c, dir)
	if err != nil {
		return err
	}
	bin, err = resolveExistingBin(s, c.String("bin"))
	if err != nil {
		return err
	}

	cl, err = newClient(s.base, s.apiKey, s.password)
	if err != nil {
		return err
	}

	info, err := cl.inspectBin(bin)
	if err != nil {
		return err
	}
	var matched *fileInfo
	for i := range info.Files {
		if info.Files[i].Path == filePath {
			matched = &info.Files[i]
			break
		}
	}
	if matched == nil {
		err = fmt.Errorf("file not found: %s", filePath)
		return err
	}

	contentType, err := cl.headFile(bin, filePath)
	if err != nil {
		return err
	}

	fileMeta := struct {
		Path        string `json:"path"`
		Size        int64  `json:"size"`
		ContentType string `json:"content_type"`
		UpdatedAt   string `json:"updated_at"`
	}{
		Path:        matched.Path,
		Size:        matched.Size,
		ContentType: contentType,
		UpdatedAt:   matched.UpdatedAt,
	}
	if raw, merr := json.Marshal(fileMeta); merr == nil {
		cl.note("head file "+filePath, raw)
	}

	if jsonOut {
		printJSONReport(stdout, clientReport{
			Status:  "ok",
			Bin:     bin,
			URL:     cl.fileURL(bin, filePath),
			Actions: cl.actions,
		})
		return nil
	}

	fmt.Fprintf(stdout, "%s %s\n", st.bold("path:"), matched.Path)
	fmt.Fprintf(stdout, "%s %s\n", st.bold("url:"), st.cyan(cl.fileURL(bin, filePath)))
	fmt.Fprintf(stdout, "%s %d\n", st.bold("size:"), matched.Size)
	fmt.Fprintf(stdout, "%s %s\n", st.bold("content_type:"), contentType)
	fmt.Fprintf(stdout, "%s %s\n", st.bold("updated_at:"), matched.UpdatedAt)
	return nil
}

func binDeleteCommand(stdout, stderr io.Writer, hook cli.OnUsageErrorFunc) *cli.Command {
	flags := append(settingFlags(),
		&cli.StringFlag{Name: "bin", Usage: "target bin hash (default: .sandbin.yaml)"},
		&cli.BoolFlag{Name: "recursive", Aliases: []string{"r"}, Usage: "recursively delete folders"},
	)
	flags = append(flags, commonFlags()...)
	cmd := &cli.Command{
		Name:      "delete",
		Usage:     "delete files or folders from a bin",
		ArgsUsage: "[-r|--recursive] PATH...",
		Flags:     flags,
		Action: func(c *cli.Context) error {
			return runBinDelete(c, stdout, stderr)
		},
	}
	cmd.OnUsageError = hook
	return cmd
}

func runBinDelete(c *cli.Context, stdout, stderr io.Writer) error {
	jsonOut := c.Bool("json")
	var cl *client
	var bin string
	var err error
	defer func() {
		_ = finishOutcome(err, cl, bin, jsonOut, stdout, stderr)
	}()

	st, err := newStyler(c.String("color"), jsonOut, stdout)
	if err != nil {
		return err
	}
	args := c.Args().Slice()
	if len(args) == 0 {
		err = errors.New("bin delete requires at least one path")
		return err
	}
	recursive := c.Bool("recursive")

	cleaned := make([]string, 0, len(args))
	for _, raw := range args {
		name, cerr := cleanDeletePath(raw)
		if cerr != nil {
			err = cerr
			return err
		}
		cleaned = append(cleaned, name)
	}

	dir, err := os.Getwd()
	if err != nil {
		return err
	}
	s, err := readSettings(c, dir)
	if err != nil {
		return err
	}
	if s.apiKey == "" {
		err = errors.New("no API key: pass --api-key, set SANDBIN_API_KEY or run sandbin init")
		return err
	}
	bin, err = resolveExistingBin(s, c.String("bin"))
	if err != nil {
		return err
	}

	cl, err = newClient(s.base, s.apiKey, s.password)
	if err != nil {
		return err
	}

	var removed []string
	for _, target := range cleaned {
		var paths []string
		if recursive {
			paths, err = cl.deletePaths(bin, target, true)
			if err != nil {
				var apiErr *apiError
				if errors.As(err, &apiErr) && apiErr.status == http.StatusNotFound {
					paths, err = cl.deletePaths(bin, target, false)
				}
			}
		} else {
			paths, err = cl.deletePaths(bin, target, false)
		}
		if err != nil {
			return err
		}
		removed = append(removed, paths...)
	}

	if jsonOut {
		printJSONReport(stdout, clientReport{
			Status:  "ok",
			Bin:     bin,
			URL:     cl.binURL(bin),
			Actions: cl.actions,
		})
		return nil
	}
	for _, p := range removed {
		fmt.Fprintf(stdout, "%s %s\n", st.green("deleted"), cl.fileURL(bin, p))
	}
	return nil
}

// --- helpers ---

func resolveExistingBin(s settings, binFlag string) (string, error) {
	if binFlag != "" {
		return cleanBinHash(binFlag)
	}
	if s.cfgFound && s.cfg.Bin != "" {
		return cleanBinHash(s.cfg.Bin)
	}
	return "", errors.New("no bin configured: pass --bin <hash> or run sandbin bins create")
}

func cleanBaseName(raw string) (string, error) {
	if raw == "" || strings.ContainsAny(raw, "/\\") {
		return "", fmt.Errorf("invalid filename %q", raw)
	}
	return cleanUploadName(raw)
}

func cleanUploadName(raw string) (string, error) {
	if raw == "" {
		return "", errors.New("upload name cannot be empty")
	}
	if strings.HasPrefix(raw, "/") {
		return "", fmt.Errorf("%q must be a relative path", raw)
	}
	if strings.ContainsRune(raw, 0) {
		return "", fmt.Errorf("%q contains a NUL byte", raw)
	}
	cleaned := path.Clean(strings.ReplaceAll(raw, "\\", "/"))
	if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") {
		return "", fmt.Errorf("%q escapes the bin", raw)
	}
	if len(cleaned) > maxPathLen {
		return "", fmt.Errorf("%q exceeds %d bytes", raw, maxPathLen)
	}
	if strings.Count(cleaned, "/")+1 > maxPathSegs {
		return "", fmt.Errorf("%q exceeds %d path segments", raw, maxPathSegs)
	}
	return cleaned, nil
}

func cleanDeletePath(raw string) (string, error) {
	trimmed := strings.TrimSuffix(raw, "/")
	if trimmed == "" || trimmed == "." {
		return "", fmt.Errorf("%q must name a file or folder", raw)
	}
	return cleanUploadName(trimmed)
}

func cleanMetadata(name, raw string, maxBytes int) error {
	if raw == "" {
		return nil
	}
	if !utf8.ValidString(raw) {
		return fmt.Errorf("%s is not valid UTF-8", name)
	}
	if len(raw) > maxBytes {
		return fmt.Errorf("%s over %d bytes", name, maxBytes)
	}
	for _, r := range raw {
		if r < 0x20 || r == 0x7f {
			return fmt.Errorf("%s contains control characters", name)
		}
	}
	return nil
}

func cleanBinHash(raw string) (string, error) {
	if len(raw) != 8 {
		return "", fmt.Errorf("bin %q must be 8 hex characters", raw)
	}
	for _, r := range raw {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') {
			return "", fmt.Errorf("bin %q must be 8 lowercase hex characters", raw)
		}
	}
	return raw, nil
}

func cleanArchiveFolder(raw string) (string, error) {
	if raw == "" {
		return "", errors.New("--archive requires a folder path")
	}
	info, err := os.Stat(raw)
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return "", fmt.Errorf("%s is not a directory", raw)
	}
	return raw, nil
}

func uploadFile(c *client, bin, localPath, targetName string) (bool, int, error) {
	f, err := os.Open(localPath)
	if err != nil {
		return false, 0, err
	}
	defer f.Close()
	return c.putFile(bin, targetName, f)
}

func readStdin(stdin io.Reader) ([]byte, error) {
	body, err := io.ReadAll(io.LimitReader(stdin, maxBodyBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read stdin: %v", err)
	}
	if int64(len(body)) > maxBodyBytes {
		return nil, errors.New("stdin over 100 MiB")
	}
	return body, nil
}

func resultLine(st styler, created bool, extracted int, url string) string {
	if extracted > 0 {
		return fmt.Sprintf("%s %d files into %s", st.green("extracted"), extracted, url)
	}
	if created {
		return st.green("created") + " " + url
	}
	return st.cyan("updated") + " " + url
}

func isTerminal(stream any) bool {
	f, ok := stream.(interface{ Stat() (os.FileInfo, error) })
	if !ok {
		return false
	}
	info, err := f.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}

func stdinCarriesUpload(stdin io.Reader) bool {
	return stdin != nil && !isTerminal(stdin)
}
