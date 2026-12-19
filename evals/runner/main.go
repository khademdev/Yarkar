// Command runner runs the Yarkar eval suite against an OpenAI-compatible
// provider. It reads YARKAR_API_KEY, YARKAR_MODEL, and YARKAR_BASE_URL.
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/khademdev/yarkar/evals"
	"github.com/khademdev/yarkar/internal/config"
	"github.com/khademdev/yarkar/internal/provider"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	os.Exit(run(ctx, os.Args[1:], os.Stdout, os.Stderr, os.Getenv, newProvider))
}

func newProvider(baseURL, apiKey string) (provider.Provider, error) {
	return provider.NewOpenAI(provider.OpenAIOptions{BaseURL: baseURL, APIKey: apiKey})
}

func run(
	ctx context.Context,
	args []string,
	stdout, stderr io.Writer,
	getenv func(string) string,
	newProv func(baseURL, apiKey string) (provider.Provider, error),
) int {
	fs := flag.NewFlagSet("eval-runner", flag.ContinueOnError)
	fs.SetOutput(stderr)
	tasksDir := fs.String("tasks", "", "directory of tasks (default: embedded tasks)")
	filter := fs.String("filter", "", "comma-separated task ids to run")
	timeout := fs.Int("timeout", 0, "per-task timeout in seconds (default: task setting or 180)")
	asJSON := fs.Bool("json", false, "write the report as JSON")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *timeout < 0 {
		fmt.Fprintln(stderr, "eval-runner: --timeout must not be negative")
		return 2
	}

	tasks, err := loadTasks(*tasksDir)
	if err != nil {
		fmt.Fprintln(stderr, "eval-runner:", err)
		return 1
	}
	selected, err := selectTasks(tasks, *filter)
	if err != nil {
		fmt.Fprintln(stderr, "eval-runner:", err)
		return 1
	}

	apiKey := strings.TrimSpace(getenv("YARKAR_API_KEY"))
	if apiKey == "" {
		fmt.Fprintln(stderr, "eval-runner: YARKAR_API_KEY is not set")
		return 1
	}
	model := strings.TrimSpace(getenv("YARKAR_MODEL"))
	if model == "" {
		fmt.Fprintln(stderr, "eval-runner: YARKAR_MODEL is not set")
		return 1
	}
	baseURL := strings.TrimSpace(getenv("YARKAR_BASE_URL"))
	if baseURL == "" {
		baseURL = config.DefaultBaseURL
	}
	prov, err := newProv(baseURL, apiKey)
	if err != nil {
		fmt.Fprintln(stderr, "eval-runner:", err)
		return 1
	}

	rep := evals.RunTasks(ctx, selected, evals.Options{
		Provider: prov,
		Model:    model,
		Timeout:  time.Duration(*timeout) * time.Second,
	})
	if *asJSON {
		err = rep.WriteJSON(stdout)
	} else {
		rep.WriteText(stdout)
	}
	if err != nil {
		fmt.Fprintln(stderr, "eval-runner:", err)
		return 1
	}
	if rep.Failed > 0 {
		return 1
	}
	return 0
}

func loadTasks(dir string) ([]evals.Task, error) {
	if dir == "" {
		return evals.DefaultTasks()
	}
	return evals.LoadTasks(os.DirFS(dir), ".")
}

func selectTasks(tasks []evals.Task, filter string) ([]evals.Task, error) {
	if strings.TrimSpace(filter) == "" {
		return tasks, nil
	}
	want := make(map[string]bool)
	for _, id := range strings.Split(filter, ",") {
		id = strings.TrimSpace(id)
		if id != "" {
			want[id] = true
		}
	}
	known := make(map[string]bool, len(tasks))
	var selected []evals.Task
	for _, t := range tasks {
		known[t.ID] = true
		if want[t.ID] {
			selected = append(selected, t)
		}
	}
	for id := range want {
		if !known[id] {
			return nil, fmt.Errorf("unknown task id %q", id)
		}
	}
	if len(selected) == 0 {
		return nil, fmt.Errorf("no tasks selected by --filter %q", filter)
	}
	return selected, nil
}
