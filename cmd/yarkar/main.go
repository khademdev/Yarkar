// Command yarkar is the Yarkar entry point. In M1 it runs one-shot
// instructions in the terminal: yarkar "<instruction>".
package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/khademdev/yarkar/internal/agent"
	"github.com/khademdev/yarkar/internal/config"
	"github.com/khademdev/yarkar/internal/i18n"
	"github.com/khademdev/yarkar/internal/prompt"
	"github.com/khademdev/yarkar/internal/provider"
	"github.com/khademdev/yarkar/internal/server"
	"github.com/khademdev/yarkar/internal/session"
	"github.com/khademdev/yarkar/internal/tools"
)

// version is the user-visible version string. It starts at 0.1.0 per the
// release plan.
const version = "0.1.0"

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	os.Exit(run(ctx, os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}

// run executes the CLI and returns the process exit code.
func run(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	return runWithOpener(ctx, args, stdin, stdout, stderr, nil)
}

// runWithOpener is run with an optional browser opener for tests. A nil opener
// uses the platform default.
func runWithOpener(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer, opener func(string) error) int {
	cat := i18n.New(i18n.ParseLang(scanLangFlag(args)))

	fs := flag.NewFlagSet("yarkar", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	configPath := fs.String("config", "", "")
	projectPath := fs.String("project", "", "")
	langFlag := fs.String("lang", "", "")
	noOpen := fs.Bool("no-open", false, "")
	portFlag := fs.Int("port", 0, "")
	showVersion := fs.Bool("version", false, "")
	showHelp := fs.Bool("help", false, "")
	fs.BoolVar(showHelp, "h", false, "")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			printUsage(stdout, cat)
			return 0
		}
		fmt.Fprintln(stderr, cat.Tf("cli.error", err.Error()))
		printUsage(stderr, cat)
		return 2
	}
	if *showHelp {
		printUsage(stdout, cat)
		return 0
	}
	if *showVersion {
		fmt.Fprintln(stdout, "yarkar "+version)
		return 0
	}
	if *langFlag != "" {
		if *langFlag != string(i18n.LangFA) && *langFlag != string(i18n.LangEN) {
			fmt.Fprintln(stderr, cat.Tf("cli.error", fmt.Sprintf("unsupported lang %q (supported: fa, en)", *langFlag)))
			return 2
		}
		cat = i18n.New(i18n.Lang(*langFlag))
	}
	portSet := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "port" {
			portSet = true
		}
	})
	if portSet && (*portFlag < 0 || *portFlag > 65535) {
		fmt.Fprintln(stderr, cat.Tf("cli.error", fmt.Sprintf("invalid port %d: must be between 0 and 65535", *portFlag)))
		return 2
	}

	instruction := strings.TrimSpace(strings.Join(fs.Args(), " "))

	projectRoot := *projectPath
	if projectRoot == "" {
		wd, err := os.Getwd()
		if err != nil {
			fmt.Fprintln(stderr, cat.Tf("cli.error", fmt.Sprintf("resolve current directory: %v", err)))
			return 1
		}
		projectRoot = wd
	} else {
		abs, err := filepath.Abs(projectRoot)
		if err != nil {
			fmt.Fprintln(stderr, cat.Tf("cli.error", fmt.Sprintf("resolve project path: %v", err)))
			return 1
		}
		info, err := os.Stat(abs)
		if err != nil || !info.IsDir() {
			fmt.Fprintln(stderr, cat.Tf("cli.error", fmt.Sprintf("project path %q is not a directory", *projectPath)))
			return 1
		}
		projectRoot = abs
	}

	cfg, cfgErr := config.Load(config.LoadOptions{
		ProjectDir: projectRoot,
		ConfigPath: *configPath,
	})

	if instruction == "" {
		if cfgErr != nil {
			fmt.Fprintln(stderr, cat.Tf("cli.error", cfgErr.Error()))
			return 1
		}
		if *langFlag == "" {
			cat = i18n.New(i18n.ParseLang(string(cfg.Lang)))
		}
		if cfg.APIKey == "" {
			fmt.Fprintln(stderr, cat.T("cli.missing_api_key"))
			return 1
		}
		port := cfg.Port
		if portSet {
			port = *portFlag
		}
		return runServer(ctx, serverConfig{
			projectRoot: projectRoot,
			cfg:         cfg,
			port:        port,
			cat:         cat,
			stdout:      stdout,
			stderr:      stderr,
			noOpen:      *noOpen,
			opener:      opener,
		})
	}

	if cfgErr != nil {
		fmt.Fprintln(stderr, cat.Tf("cli.error", cfgErr.Error()))
		return 1
	}
	if *langFlag == "" {
		cat = i18n.New(i18n.ParseLang(string(cfg.Lang)))
	}
	if cfg.APIKey == "" {
		fmt.Fprintln(stderr, cat.T("cli.missing_api_key"))
		return 1
	}
	if cat.Lang() == i18n.LangFA {
		fmt.Fprintln(stderr, cat.T("cli.tip_terminal_rtl"))
	}

	prov, err := provider.NewOpenAI(provider.OpenAIOptions{
		BaseURL: cfg.BaseURL,
		APIKey:  cfg.APIKey,
	})
	if err != nil {
		fmt.Fprintln(stderr, cat.Tf("cli.error", err.Error()))
		return 1
	}

	lines := readLines(ctx, stdin)
	approve := func(ctx context.Context, req agent.ApprovalRequest) (bool, error) {
		fmt.Fprintln(stdout)
		fmt.Fprintln(stdout, cat.T("cli.approval_header"))
		fmt.Fprintln(stdout, req.Summary)
		if req.Preview != "" {
			if strings.HasSuffix(req.Preview, "\n") {
				fmt.Fprint(stdout, req.Preview)
			} else {
				fmt.Fprintln(stdout, req.Preview)
			}
		}
		fmt.Fprint(stdout, cat.T("cli.approval_prompt"))
		select {
		case line, ok := <-lines:
			if !ok {
				return false, nil
			}
			answer := strings.ToLower(strings.TrimSpace(line))
			return answer == "y" || answer == "yes", nil
		case <-ctx.Done():
			return false, ctx.Err()
		}
	}

	a := &agent.Agent{
		Provider:       prov,
		Model:          cfg.Model,
		Registry:       tools.NewDefaultRegistry(),
		ProjectRoot:    projectRoot,
		SystemPrompt:   prompt.System(),
		Approve:        approve,
		CommandTimeout: time.Duration(cfg.CommandTimeoutSeconds) * time.Second,
		ContextWindow:  cfg.ContextWindowTokens,
		Callbacks: agent.Callbacks{
			OnTextDelta: func(delta string) {
				fmt.Fprint(stdout, delta)
			},
			OnMessageCompleted: func(text, finishReason string) {
				if text != "" && !strings.HasSuffix(text, "\n") {
					fmt.Fprintln(stdout)
				}
			},
		},
	}

	if _, err := a.Run(ctx, i18n.Normalize(instruction)); err != nil {
		if errors.Is(err, context.Canceled) {
			fmt.Fprintln(stderr, cat.T("cli.cancelled"))
			return 130
		}
		fmt.Fprintln(stderr, cat.Tf("cli.error", err.Error()))
		return 1
	}
	return 0
}

// scanLangFlag finds a --lang value before flag parsing so help and parse
// errors can use the requested language.
func scanLangFlag(args []string) string {
	lang := ""
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--lang" || arg == "-lang":
			if i+1 < len(args) {
				lang = args[i+1]
				i++
			}
		case strings.HasPrefix(arg, "--lang="):
			lang = strings.TrimPrefix(arg, "--lang=")
		case strings.HasPrefix(arg, "-lang="):
			lang = strings.TrimPrefix(arg, "-lang=")
		}
	}
	return lang
}

func printUsage(w io.Writer, cat *i18n.Catalog) {
	fmt.Fprintln(w, cat.T("app.tagline"))
	fmt.Fprintln(w)
	fmt.Fprintln(w, cat.T("cli.usage"))
	fmt.Fprintf(w, "  --config string    %s\n", cat.T("cli.flag.config"))
	fmt.Fprintf(w, "  --project string   %s\n", cat.T("cli.flag.project"))
	fmt.Fprintf(w, "  --lang string      %s\n", cat.T("cli.flag.lang"))
	fmt.Fprintf(w, "  --no-open          %s\n", cat.T("cli.flag.no_open"))
	fmt.Fprintf(w, "  --port int         %s\n", cat.T("cli.flag.port"))
	fmt.Fprintf(w, "  --version          %s\n", cat.T("cli.flag.version"))
	fmt.Fprintf(w, "  -h, --help         %s\n", cat.T("cli.flag.help"))
}

// serverConfig groups the inputs of server mode.
type serverConfig struct {
	projectRoot string
	cfg         config.Config
	port        int
	cat         *i18n.Catalog
	stdout      io.Writer
	stderr      io.Writer
	noOpen      bool
	opener      func(string) error
}

// runServer starts the local server, prints its token URL, opens the browser
// unless --no-open is set, and blocks until ctx is cancelled (Ctrl+C) or the
// server stops. Shutdown waits for active runs to store their terminal events.
func runServer(ctx context.Context, sc serverConfig) int {
	storeDir, err := session.DefaultDir()
	if err != nil {
		fmt.Fprintln(sc.stderr, sc.cat.Tf("cli.error", err.Error()))
		return 1
	}
	store, err := session.NewStore(storeDir)
	if err != nil {
		fmt.Fprintln(sc.stderr, sc.cat.Tf("cli.error", err.Error()))
		return 1
	}
	prov, err := provider.NewOpenAI(provider.OpenAIOptions{
		BaseURL: sc.cfg.BaseURL,
		APIKey:  sc.cfg.APIKey,
	})
	if err != nil {
		fmt.Fprintln(sc.stderr, sc.cat.Tf("cli.error", err.Error()))
		return 1
	}
	srv, err := server.New(server.Options{
		Version:        version,
		Port:           sc.port,
		Store:          store,
		ProjectRoot:    sc.projectRoot,
		Provider:       prov,
		Model:          sc.cfg.Model,
		CommandTimeout: time.Duration(sc.cfg.CommandTimeoutSeconds) * time.Second,
		ContextWindow:  sc.cfg.ContextWindowTokens,
	})
	if err != nil {
		fmt.Fprintln(sc.stderr, sc.cat.Tf("cli.error", err.Error()))
		return 1
	}

	serveDone := make(chan error, 1)
	go func() { serveDone <- srv.Serve() }()
	fmt.Fprintln(sc.stdout, srv.TokenURL())

	if !sc.noOpen {
		open := sc.opener
		if open == nil {
			open = openBrowser
		}
		if err := open(srv.TokenURL()); err != nil {
			fmt.Fprintln(sc.stderr, sc.cat.T("cli.browser_failed"))
		}
	}

	select {
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := srv.Shutdown(shutdownCtx); err != nil {
			fmt.Fprintln(sc.stderr, sc.cat.Tf("cli.error", err.Error()))
			return 1
		}
		if err := <-serveDone; err != nil {
			fmt.Fprintln(sc.stderr, sc.cat.Tf("cli.error", err.Error()))
			return 1
		}
		return 0
	case err := <-serveDone:
		if err != nil {
			fmt.Fprintln(sc.stderr, sc.cat.Tf("cli.error", err.Error()))
			return 1
		}
		return 0
	}
}

// readLines starts one goroutine that reads stdin lines for approval prompts.
// The goroutine exits when stdin closes, ctx is done, or the process ends.
func readLines(ctx context.Context, r io.Reader) <-chan string {
	ch := make(chan string)
	go func() {
		defer close(ch)
		sc := bufio.NewScanner(r)
		for sc.Scan() {
			select {
			case ch <- sc.Text():
			case <-ctx.Done():
				return
			}
		}
		// A read error (for example a closed pipe) ends the prompt loop; the
		// approver then treats the missing answer as deny.
		_ = sc.Err()
	}()
	return ch
}
