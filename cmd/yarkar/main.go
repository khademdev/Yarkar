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

	"github.com/khademdev/yarkar/internal/agent"
	"github.com/khademdev/yarkar/internal/config"
	"github.com/khademdev/yarkar/internal/i18n"
	"github.com/khademdev/yarkar/internal/prompt"
	"github.com/khademdev/yarkar/internal/provider"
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
	cat := i18n.New(i18n.ParseLang(scanLangFlag(args)))

	fs := flag.NewFlagSet("yarkar", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	configPath := fs.String("config", "", "")
	projectPath := fs.String("project", "", "")
	langFlag := fs.String("lang", "", "")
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
		if *langFlag == "" && cfgErr == nil {
			cat = i18n.New(i18n.ParseLang(string(cfg.Lang)))
		}
		fmt.Fprintln(stdout, cat.T("cli.server_soon"))
		return 0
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
		Provider:     prov,
		Model:        cfg.Model,
		Registry:     tools.NewDefaultRegistry(),
		ProjectRoot:  projectRoot,
		SystemPrompt: prompt.System(),
		Approve:      approve,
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
	fmt.Fprintf(w, "  --version          %s\n", cat.T("cli.flag.version"))
	fmt.Fprintf(w, "  -h, --help         %s\n", cat.T("cli.flag.help"))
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
