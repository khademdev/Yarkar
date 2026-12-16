package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/khademdev/yarkar/internal/i18n"
)

// fakeOpenAI is a scripted OpenAI-compatible SSE server. Each request pops the
// next scripted response body.
type fakeOpenAI struct {
	mu        sync.Mutex
	bodies    []string
	requests  []map[string]any
	authHdrs  []string
	status    int
	errorBody string
	srv       *httptest.Server
}

func newFakeOpenAI(t *testing.T, bodies ...string) *fakeOpenAI {
	t.Helper()
	f := &fakeOpenAI{bodies: bodies, status: http.StatusOK}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		var req map[string]any
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("decode request: %v", err)
		}
		f.requests = append(f.requests, req)
		f.authHdrs = append(f.authHdrs, r.Header.Get("Authorization"))
		if f.status != http.StatusOK {
			w.WriteHeader(f.status)
			fmt.Fprint(w, f.errorBody)
			return
		}
		if len(f.bodies) == 0 {
			t.Errorf("unexpected provider request: no scripted response left")
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		body := f.bodies[0]
		f.bodies = f.bodies[1:]
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, body)
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeOpenAI) requestsCopy() []map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]map[string]any(nil), f.requests...)
}

func (f *fakeOpenAI) authCopy() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.authHdrs...)
}

func sseJSON(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return string(b)
}

func sseText(delta string) string {
	return "data: " + sseJSON(map[string]any{
		"choices": []any{map[string]any{"delta": map[string]any{"content": delta}}},
	}) + "\n\n"
}

func sseToolCall(index int, id, name, args string) string {
	return "data: " + sseJSON(map[string]any{
		"choices": []any{map[string]any{"delta": map[string]any{
			"tool_calls": []any{map[string]any{
				"index": index,
				"id":    id,
				"type":  "function",
				"function": map[string]any{
					"name":      name,
					"arguments": args,
				},
			}},
		}}},
	}) + "\n\n"
}

func sseFinish(reason string) string {
	return "data: " + sseJSON(map[string]any{
		"choices": []any{map[string]any{"delta": map[string]any{}, "finish_reason": reason}},
	}) + "\n\n"
}

func sseUsage(in, out int) string {
	return "data: " + sseJSON(map[string]any{
		"choices": []any{},
		"usage":   map[string]any{"prompt_tokens": in, "completion_tokens": out},
	}) + "\n\n"
}

const sseDone = "data: [DONE]\n\n"

// setupHome points HOME and USERPROFILE at an empty temp dir so tests never
// read the real user config.
func setupHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("YARKAR_BASE_URL", "")
	t.Setenv("YARKAR_API_KEY", "")
	t.Setenv("YARKAR_MODEL", "")
	t.Setenv("YARKAR_LANG", "")
	t.Setenv("YARKAR_PORT", "")
	return home
}

func runCLI(t *testing.T, ctx context.Context, stdin string, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	var out, errBuf bytes.Buffer
	code = run(ctx, args, strings.NewReader(stdin), &out, &errBuf)
	return code, out.String(), errBuf.String()
}

func TestHelp(t *testing.T) {
	setupHome(t)
	fa := i18n.New(i18n.LangFA)
	code, out, errOut := runCLI(t, context.Background(), "", "-h")
	if code != 0 {
		t.Fatalf("exit = %d, want 0 (stderr: %s)", code, errOut)
	}
	for _, want := range []string{fa.T("app.tagline"), fa.T("cli.usage"), "--config", "--project", "--lang", "--version"} {
		if !strings.Contains(out, want) {
			t.Errorf("help missing %q:\n%s", want, out)
		}
	}

	en := i18n.New(i18n.LangEN)
	code, out, _ = runCLI(t, context.Background(), "", "--lang", "en", "--help")
	if code != 0 {
		t.Fatalf("exit = %d, want 0", code)
	}
	if !strings.Contains(out, en.T("cli.usage")) {
		t.Errorf("english help missing usage:\n%s", out)
	}
}

func TestVersion(t *testing.T) {
	setupHome(t)
	code, out, _ := runCLI(t, context.Background(), "", "--version")
	if code != 0 || out != "yarkar "+version+"\n" {
		t.Errorf("code=%d out=%q", code, out)
	}
}

func TestNoArgsPrintsServerSoon(t *testing.T) {
	setupHome(t)
	fa := i18n.New(i18n.LangFA)
	code, out, errOut := runCLI(t, context.Background(), "")
	if code != 0 {
		t.Fatalf("exit = %d, want 0 (stderr: %s)", code, errOut)
	}
	if !strings.Contains(out, fa.T("cli.server_soon")) {
		t.Errorf("output = %q, want server-soon message", out)
	}
	if errOut != "" {
		t.Errorf("stderr = %q, want empty", errOut)
	}

	en := i18n.New(i18n.LangEN)
	code, out, _ = runCLI(t, context.Background(), "", "--lang", "en")
	if code != 0 || !strings.Contains(out, en.T("cli.server_soon")) {
		t.Errorf("code=%d out=%q", code, out)
	}
}

func TestInvalidLang(t *testing.T) {
	setupHome(t)
	code, _, errOut := runCLI(t, context.Background(), "", "--lang", "de", "hello")
	if code != 2 {
		t.Errorf("exit = %d, want 2", code)
	}
	if !strings.Contains(errOut, "unsupported lang") {
		t.Errorf("stderr = %q", errOut)
	}
}

func TestMissingAPIKey(t *testing.T) {
	setupHome(t)
	t.Setenv("YARKAR_MODEL", "m")
	t.Setenv("YARKAR_BASE_URL", "http://127.0.0.1:1")
	dir := t.TempDir()
	fa := i18n.New(i18n.LangFA)
	code, out, errOut := runCLI(t, context.Background(), "", "--project", dir, "hello")
	if code != 1 {
		t.Errorf("exit = %d, want 1", code)
	}
	if out != "" {
		t.Errorf("stdout = %q, want empty", out)
	}
	if !strings.Contains(errOut, fa.T("cli.missing_api_key")) {
		t.Errorf("stderr = %q, want missing API key message", errOut)
	}
}

func TestMissingModel(t *testing.T) {
	setupHome(t)
	t.Setenv("YARKAR_API_KEY", "sk-test")
	t.Setenv("YARKAR_BASE_URL", "http://127.0.0.1:1")
	dir := t.TempDir()
	code, _, errOut := runCLI(t, context.Background(), "", "--project", dir, "hello")
	if code != 1 {
		t.Errorf("exit = %d, want 1", code)
	}
	if !strings.Contains(errOut, "model is not set") {
		t.Errorf("stderr = %q, want model error", errOut)
	}
}

func TestConfigFileAndEnglishOutput(t *testing.T) {
	setupHome(t)
	dir := t.TempDir()
	cfgDir := filepath.Join(dir, ".yarkar")
	if err := os.MkdirAll(cfgDir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	fake := newFakeOpenAI(t, sseText("hello")+sseFinish("stop")+sseDone)
	cfgBody := fmt.Sprintf("schema_version = 1\nbase_url = %q\nmodel = \"file-model\"\nlang = \"en\"\n", fake.srv.URL)
	if err := os.WriteFile(filepath.Join(cfgDir, "config.toml"), []byte(cfgBody), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	t.Setenv("YARKAR_API_KEY", "sk-file-test")

	code, out, errOut := runCLI(t, context.Background(), "", "--project", dir, "say hello")
	if code != 0 {
		t.Fatalf("exit = %d, want 0 (stderr: %s)", code, errOut)
	}
	if out != "hello\n" {
		t.Errorf("stdout = %q, want %q", out, "hello\n")
	}
	if errOut != "" {
		t.Errorf("stderr = %q, want no Persian tip for English", errOut)
	}
	reqs := fake.requestsCopy()
	if len(reqs) != 1 || reqs[0]["model"] != "file-model" {
		t.Errorf("requests = %+v", reqs)
	}
	if auth := fake.authCopy(); len(auth) != 1 || auth[0] != "Bearer sk-file-test" {
		t.Errorf("auth headers = %v", auth)
	}
}

func TestOneShotStreamsTextAndNormalizesInput(t *testing.T) {
	setupHome(t)
	fake := newFakeOpenAI(t,
		sseText("سلام ")+sseText("دنیا")+sseFinish("stop")+sseUsage(10, 4)+sseDone,
	)
	t.Setenv("YARKAR_API_KEY", "sk-test-secret")
	t.Setenv("YARKAR_MODEL", "test-model")
	t.Setenv("YARKAR_BASE_URL", fake.srv.URL)
	t.Setenv("YARKAR_LANG", "fa")
	dir := t.TempDir()
	fa := i18n.New(i18n.LangFA)

	code, out, errOut := runCLI(t, context.Background(), "", "--project", dir, "ساعت ۱۲ را بگو")
	if code != 0 {
		t.Fatalf("exit = %d, want 0 (stderr: %s)", code, errOut)
	}
	if out != "سلام دنیا\n" {
		t.Errorf("stdout = %q, want streamed text with trailing newline", out)
	}
	if !strings.Contains(errOut, fa.T("cli.tip_terminal_rtl")) {
		t.Errorf("stderr = %q, want Persian terminal tip", errOut)
	}
	if strings.Contains(out+errOut, "sk-test-secret") {
		t.Error("API key leaked in output")
	}

	reqs := fake.requestsCopy()
	if len(reqs) != 1 {
		t.Fatalf("provider requests = %d, want 1", len(reqs))
	}
	req := reqs[0]
	if req["stream"] != true {
		t.Errorf("stream = %v, want true", req["stream"])
	}
	msgs := req["messages"].([]any)
	if len(msgs) != 2 {
		t.Fatalf("messages = %d, want 2", len(msgs))
	}
	system := msgs[0].(map[string]any)
	if system["role"] != "system" || !strings.Contains(fmt.Sprint(system["content"]), "Yarkar") {
		t.Errorf("system message = %v", system)
	}
	user := msgs[1].(map[string]any)
	if user["role"] != "user" {
		t.Errorf("user role = %v", user["role"])
	}
	if got := user["content"]; got != "ساعت 12 را بگو" {
		t.Errorf("user content = %q, want normalized digits", got)
	}
	tools, _ := req["tools"].([]any)
	if len(tools) != 3 {
		t.Errorf("tools = %d, want 3", len(tools))
	}
}

func TestOneShotApprovalAllow(t *testing.T) {
	setupHome(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "a.txt")
	if err := os.WriteFile(path, []byte("old value\n"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	fake := newFakeOpenAI(t,
		sseToolCall(0, "call_1", "edit_file", `{"path":"a.txt","old":"old value","new":"new value"}`)+sseFinish("tool_calls")+sseDone,
		sseText("انجام شد.")+sseFinish("stop")+sseDone,
	)
	t.Setenv("YARKAR_API_KEY", "sk-test")
	t.Setenv("YARKAR_MODEL", "test-model")
	t.Setenv("YARKAR_BASE_URL", fake.srv.URL)
	t.Setenv("YARKAR_LANG", "en")
	en := i18n.New(i18n.LangEN)

	code, out, errOut := runCLI(t, context.Background(), "y\n", "--project", dir, "change it")
	if code != 0 {
		t.Fatalf("exit = %d, want 0 (stderr: %s)", code, errOut)
	}
	for _, want := range []string{en.T("cli.approval_header"), "Edit a.txt", "-old value", "+new value", en.T("cli.approval_prompt"), "انجام شد."} {
		if !strings.Contains(out, want) {
			t.Errorf("stdout missing %q:\n%s", want, out)
		}
	}
	if errOut != "" {
		t.Errorf("stderr = %q, want empty", errOut)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if string(got) != "new value\n" {
		t.Errorf("file content = %q, want edited file", got)
	}

	reqs := fake.requestsCopy()
	if len(reqs) != 2 {
		t.Fatalf("provider requests = %d, want 2", len(reqs))
	}
	msgs := reqs[1]["messages"].([]any)
	if len(msgs) != 4 {
		t.Fatalf("second request messages = %d, want 4", len(msgs))
	}
	toolMsg := msgs[3].(map[string]any)
	if toolMsg["role"] != "tool" || !strings.Contains(fmt.Sprint(toolMsg["content"]), "edited a.txt") {
		t.Errorf("tool message = %v", toolMsg)
	}
}

func TestOneShotApprovalDeny(t *testing.T) {
	setupHome(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "a.txt")
	if err := os.WriteFile(path, []byte("old value\n"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	fake := newFakeOpenAI(t,
		sseToolCall(0, "call_1", "edit_file", `{"path":"a.txt","old":"old value","new":"new value"}`)+sseFinish("tool_calls")+sseDone,
		sseText("cancelled by user")+sseFinish("stop")+sseDone,
	)
	t.Setenv("YARKAR_API_KEY", "sk-test")
	t.Setenv("YARKAR_MODEL", "test-model")
	t.Setenv("YARKAR_BASE_URL", fake.srv.URL)
	t.Setenv("YARKAR_LANG", "en")

	code, out, errOut := runCLI(t, context.Background(), "n\n", "--project", dir, "change it")
	if code != 0 {
		t.Fatalf("exit = %d, want 0 (stderr: %s)", code, errOut)
	}
	if !strings.Contains(out, "cancelled by user") {
		t.Errorf("stdout = %q, want final model text", out)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if string(got) != "old value\n" {
		t.Errorf("file content = %q, want unchanged", got)
	}
	reqs := fake.requestsCopy()
	msgs := reqs[1]["messages"].([]any)
	toolMsg := msgs[len(msgs)-1].(map[string]any)
	if toolMsg["role"] != "tool" || !strings.Contains(fmt.Sprint(toolMsg["content"]), "permission denied") {
		t.Errorf("tool message = %v", toolMsg)
	}
}

func TestOneShotProviderAuthErrorDoesNotLeakKey(t *testing.T) {
	setupHome(t)
	fake := newFakeOpenAI(t)
	fake.status = http.StatusUnauthorized
	fake.errorBody = `{"error":{"message":"incorrect api key provided"}}`
	t.Setenv("YARKAR_API_KEY", "sk-super-secret-value")
	t.Setenv("YARKAR_MODEL", "test-model")
	t.Setenv("YARKAR_BASE_URL", fake.srv.URL)
	t.Setenv("YARKAR_LANG", "en")
	dir := t.TempDir()

	code, _, errOut := runCLI(t, context.Background(), "", "--project", dir, "hello")
	if code != 1 {
		t.Errorf("exit = %d, want 1", code)
	}
	if !strings.Contains(errOut, "provider error (auth, HTTP 401)") {
		t.Errorf("stderr = %q, want auth error", errOut)
	}
	if strings.Contains(errOut, "sk-super-secret-value") {
		t.Errorf("stderr leaked API key: %q", errOut)
	}
}

func TestOneShotCanceledContext(t *testing.T) {
	setupHome(t)
	fake := newFakeOpenAI(t)
	t.Setenv("YARKAR_API_KEY", "sk-test")
	t.Setenv("YARKAR_MODEL", "test-model")
	t.Setenv("YARKAR_BASE_URL", fake.srv.URL)
	t.Setenv("YARKAR_LANG", "en")
	dir := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	code, out, errOut := runCLI(t, ctx, "", "--project", dir, "hello")
	if code != 130 {
		t.Errorf("exit = %d, want 130", code)
	}
	if out != "" {
		t.Errorf("stdout = %q, want empty", out)
	}
	if !strings.Contains(errOut, "Cancelled.") {
		t.Errorf("stderr = %q, want cancelled message", errOut)
	}
	if len(fake.requestsCopy()) != 0 {
		t.Error("provider was called with a canceled context")
	}
}

func TestBadProjectPath(t *testing.T) {
	setupHome(t)
	code, _, errOut := runCLI(t, context.Background(), "", "--project", filepath.Join(t.TempDir(), "missing"), "hello")
	if code != 1 || !strings.Contains(errOut, "is not a directory") {
		t.Errorf("code=%d stderr=%q", code, errOut)
	}
}

func TestUnknownFlag(t *testing.T) {
	setupHome(t)
	code, _, errOut := runCLI(t, context.Background(), "", "--nope")
	if code != 2 || !strings.Contains(errOut, "flag provided but not defined") {
		t.Errorf("code=%d stderr=%q", code, errOut)
	}
}
