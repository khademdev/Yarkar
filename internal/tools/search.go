package tools

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

const (
	// DefaultSearchMaxResults is used when max_results is omitted.
	DefaultSearchMaxResults = 50
	// MaxSearchResults caps max_results.
	MaxSearchResults = 200
	// maxSearchFileBytes is the largest file the Go fallback scans.
	maxSearchFileBytes = 1 << 20
	// maxSearchLineBytes caps the text part of one match line.
	maxSearchLineBytes = 300
)

var searchSchema = json.RawMessage(`{
  "type": "object",
  "properties": {
    "query": {"type": "string", "description": "Literal, case-sensitive text to find."},
    "path": {"type": "string", "description": "Directory or file to search, relative to the project root. Defaults to the project root."},
    "glob": {"type": "string", "description": "Optional glob filter, for example *.go, *.ts, or src/**/*.go."},
    "max_results": {"type": "integer", "description": "Maximum number of matches to return (default 50, max 200)."}
  },
  "required": ["query"]
}`)

type searchArgs struct {
	Query      string `json:"query"`
	Path       string `json:"path"`
	Glob       string `json:"glob"`
	MaxResults int    `json:"max_results"`
}

// Search implements the search tool: a literal, case-sensitive substring
// search that uses ripgrep when installed and otherwise a built-in Go walker.
type Search struct{}

// NewSearch returns a search tool.
func NewSearch() Search { return Search{} }

// Name implements Tool.
func (Search) Name() string { return "search" }

// Description implements Tool.
func (Search) Description() string {
	return "Search text files for a literal, case-sensitive substring (not a regex). Uses ripgrep when installed, otherwise a built-in walker that respects .gitignore (names, *, **, leading /, trailing /, ! negation), skips .git, node_modules, vendor, dist, build and binary files, and skips files over 1 MiB. Optional glob filters paths. Returns path:line: text lines capped at max_results (default 50, max 200)."
}

// Schema implements Tool.
func (Search) Schema() json.RawMessage { return searchSchema }

// Permission implements Tool.
func (Search) Permission() PermissionClass { return PermRead }

func parseSearchArgs(args json.RawMessage) (searchArgs, error) {
	var a searchArgs
	if err := decodeArgs(args, &a); err != nil {
		return a, err
	}
	if strings.TrimSpace(a.Query) == "" {
		return a, errors.New("query is required")
	}
	if a.MaxResults < 0 {
		return a, fmt.Errorf("max_results must be positive, got %d", a.MaxResults)
	}
	if a.MaxResults == 0 {
		a.MaxResults = DefaultSearchMaxResults
	}
	if a.MaxResults > MaxSearchResults {
		a.MaxResults = MaxSearchResults
	}
	if strings.TrimSpace(a.Path) == "" {
		a.Path = "."
	}
	return a, nil
}

// Execute implements Tool.
func (Search) Execute(ctx context.Context, args json.RawMessage, env ToolEnv) (Result, error) {
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	a, err := parseSearchArgs(args)
	if err != nil {
		return Result{}, err
	}
	baseAbs, baseRel, err := resolvePath(env.ProjectRoot, a.Path)
	if err != nil {
		return Result{}, err
	}
	rootAbs, err := filepath.Abs(env.ProjectRoot)
	if err != nil {
		return Result{}, fmt.Errorf("resolve project root: %w", err)
	}
	rootReal, err := filepath.EvalSymlinks(rootAbs)
	if err != nil {
		return Result{}, fmt.Errorf("resolve project root: %w", err)
	}
	if baseRel == "." {
		baseRel = ""
	}

	if rgBin, lerr := exec.LookPath("rg"); lerr == nil {
		res, used, rerr := searchRipgrep(ctx, rgBin, a, rootReal, baseRel)
		if rerr != nil {
			return Result{}, rerr
		}
		if used {
			return res, nil
		}
	}
	return searchWalk(ctx, a, rootReal, baseAbs, baseRel)
}

// searchRipgrep runs ripgrep with safe argument passing (no shell). The bool
// result reports whether ripgrep produced a usable result; false means the
// caller should fall back to the Go walker.
func searchRipgrep(ctx context.Context, rgBin string, a searchArgs, root, baseRel string) (Result, bool, error) {
	rgArgs := []string{"--line-number", "--no-heading", "--color", "never", "--fixed-strings"}
	if a.Glob != "" {
		rgArgs = append(rgArgs, "--glob", a.Glob)
	}
	baseArg := "."
	if baseRel != "" {
		baseArg = baseRel
	}
	rgArgs = append(rgArgs, "--", a.Query, baseArg)

	cmd := exec.CommandContext(ctx, rgBin, rgArgs...)
	cmd.Dir = root
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return Result{}, false, nil
	}
	var stderr strings.Builder
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		return Result{}, false, nil
	}

	out := newSearchOutput(a)
	br := bufio.NewReaderSize(stdout, 64<<10)
	capHit := false
	for {
		line, rerr := br.ReadString('\n')
		if len(line) > 0 {
			text := strings.TrimRight(line, "\r\n")
			if p, ln, txt, ok := parseRGLine(text); ok {
				if !out.add(p, ln, txt) {
					capHit = true
					break
				}
			}
		}
		if rerr != nil {
			break
		}
	}
	if capHit {
		_ = cmd.Process.Kill()
	}
	waitErr := cmd.Wait()
	if cerr := ctx.Err(); cerr != nil {
		return Result{}, false, cerr
	}
	if capHit {
		return out.result(), true, nil
	}
	if waitErr != nil {
		var exitErr *exec.ExitError
		if !errors.As(waitErr, &exitErr) || exitErr.ExitCode() != 1 {
			// Exit code 2 or a signal means ripgrep could not finish; fall
			// back to the built-in walker.
			return Result{}, false, nil
		}
	}
	return out.result(), true, nil
}

// parseRGLine splits "path:line:text" and normalizes the path.
func parseRGLine(s string) (string, int, string, bool) {
	first := strings.IndexByte(s, ':')
	if first <= 0 {
		return "", 0, "", false
	}
	rest := s[first+1:]
	second := strings.IndexByte(rest, ':')
	if second <= 0 {
		return "", 0, "", false
	}
	lineNum, err := strconv.Atoi(rest[:second])
	if err != nil || lineNum <= 0 {
		return "", 0, "", false
	}
	p := strings.ReplaceAll(s[:first], `\`, "/")
	p = strings.TrimPrefix(p, "./")
	return p, lineNum, rest[second+1:], true
}

// searchSkipDirs are directory names never searched by the Go fallback.
var searchSkipDirs = map[string]bool{
	".git":         true,
	".hg":          true,
	".svn":         true,
	"node_modules": true,
	"vendor":       true,
	"dist":         true,
	"build":        true,
	"__pycache__":  true,
	".venv":        true,
	"venv":         true,
	".next":        true,
	".nuxt":        true,
	".cache":       true,
	"target":       true,
}

// searchWalk is the built-in fallback. It walks baseAbs in lexical order so
// output is deterministic, applies skip directories, .gitignore rules, the
// optional glob, and caps the result.
func searchWalk(ctx context.Context, a searchArgs, rootAbs, baseAbs, baseRel string) (Result, error) {
	out := newSearchOutput(a)
	var globMatch func(rel string) bool
	if a.Glob != "" {
		globMatch = globFilter(a.Glob)
	}
	ign := &ignoreCache{root: rootAbs, rules: make(map[string][]ignoreRule)}
	stopErr := errors.New("search result full")

	err := filepath.WalkDir(baseAbs, func(p string, d fs.DirEntry, werr error) error {
		if cerr := ctx.Err(); cerr != nil {
			return cerr
		}
		if werr != nil {
			if d != nil && d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		projRel, rerr := filepath.Rel(rootAbs, p)
		if rerr != nil {
			return nil
		}
		projRel = filepath.ToSlash(projRel)
		if projRel == "." {
			projRel = ""
		}
		isDir := d.IsDir()
		if p != baseAbs {
			if isDir && searchSkipDirs[d.Name()] {
				return fs.SkipDir
			}
			if ign.ignored(projRel, isDir) {
				if isDir {
					return fs.SkipDir
				}
				return nil
			}
		}
		if isDir || !d.Type().IsRegular() {
			return nil
		}
		relToBase := projRel
		if baseRel != "" {
			relToBase = strings.TrimPrefix(projRel, baseRel+"/")
		}
		if globMatch != nil && !globMatch(relToBase) {
			return nil
		}
		info, ierr := d.Info()
		if ierr != nil || info.Size() > maxSearchFileBytes {
			return nil
		}
		_, full, ferr := searchFile(ctx, p, projRel, a.Query, out)
		if ferr != nil {
			if cerr := ctx.Err(); cerr != nil {
				return cerr
			}
			return nil
		}
		if full {
			return stopErr
		}
		return nil
	})
	if errors.Is(err, stopErr) {
		err = nil
	}
	if err != nil {
		return Result{}, err
	}
	return out.result(), nil
}

// searchFile scans one file for query and adds matches to out. The second
// return value reports that the output cap was reached.
func searchFile(ctx context.Context, filePath, projRel, query string, out *searchOutput) (bool, bool, error) {
	f, err := os.Open(filePath)
	if err != nil {
		return false, false, err
	}
	defer f.Close()
	br := bufio.NewReaderSize(f, 32<<10)
	if sample, _ := br.Peek(8000); len(sample) > 0 && !isTextSample(sample) {
		return false, false, nil
	}
	found := false
	lineNo := 0
	for {
		if lineNo%1024 == 0 {
			if cerr := ctx.Err(); cerr != nil {
				return found, false, cerr
			}
		}
		line, rerr := br.ReadString('\n')
		if len(line) > 0 {
			lineNo++
			if strings.Contains(line, query) {
				found = true
				if !out.add(projRel, lineNo, line) {
					return found, true, nil
				}
			}
		}
		if rerr != nil {
			if errors.Is(rerr, io.EOF) {
				break
			}
			return found, false, rerr
		}
	}
	return found, false, nil
}

// searchOutput accumulates formatted match lines under the result and byte
// caps.
type searchOutput struct {
	query      string
	maxResults int
	lines      []string
	bytes      int
	truncated  bool
}

func newSearchOutput(a searchArgs) *searchOutput {
	max := a.MaxResults
	if max <= 0 {
		max = DefaultSearchMaxResults
	}
	if max > MaxSearchResults {
		max = MaxSearchResults
	}
	return &searchOutput{query: a.Query, maxResults: max}
}

// add adds one match. It returns false when a cap is reached, which also sets
// truncated.
func (o *searchOutput) add(p string, line int, text string) bool {
	if len(o.lines) >= o.maxResults {
		o.truncated = true
		return false
	}
	text = strings.TrimRight(text, "\r\n")
	if len(text) > maxSearchLineBytes {
		text = trimUTF8(text, maxSearchLineBytes) + "..."
	}
	entry := fmt.Sprintf("%s:%d: %s", p, line, text)
	if o.bytes+len(entry)+1 > MaxOutputBytes {
		o.truncated = true
		return false
	}
	o.lines = append(o.lines, entry)
	o.bytes += len(entry) + 1
	return true
}

func (o *searchOutput) result() Result {
	if len(o.lines) == 0 {
		return Result{Output: fmt.Sprintf("no matches for %q", o.query)}
	}
	var b strings.Builder
	for _, l := range o.lines {
		b.WriteString(l)
		b.WriteByte('\n')
	}
	if o.truncated {
		fmt.Fprintf(&b, "[truncated: showing %d matches; narrow the query, path, or glob]\n", len(o.lines))
	}
	return Result{Output: b.String(), Truncated: o.truncated}
}

// globFilter returns a matcher for rel paths. A glob without a slash matches
// the base name; a glob with a slash matches the whole relative path.
func globFilter(pattern string) func(rel string) bool {
	p := strings.ReplaceAll(pattern, `\`, "/")
	re := globRegexp(p)
	if strings.Contains(strings.TrimPrefix(p, "./"), "/") {
		return func(rel string) bool { return re.MatchString(rel) }
	}
	return func(rel string) bool { return re.MatchString(path.Base(rel)) }
}

// globRegexp translates a glob with *, ?, and ** into an anchored regexp.
func globRegexp(pattern string) *regexp.Regexp {
	p := strings.ReplaceAll(pattern, `\`, "/")
	p = strings.TrimPrefix(p, "./")
	var b strings.Builder
	b.WriteString("^")
	for i := 0; i < len(p); {
		switch p[i] {
		case '*':
			if i+1 < len(p) && p[i+1] == '*' {
				if i+2 < len(p) && p[i+2] == '/' {
					b.WriteString("(?:.*/)?")
					i += 3
				} else {
					b.WriteString(".*")
					i += 2
				}
			} else {
				b.WriteString("[^/]*")
				i++
			}
		case '?':
			b.WriteString("[^/]")
			i++
		default:
			r, size := utf8.DecodeRuneInString(p[i:])
			b.WriteString(regexp.QuoteMeta(string(r)))
			i += size
		}
	}
	b.WriteString("$")
	re, err := regexp.Compile(b.String())
	if err != nil {
		return regexp.MustCompile("^" + regexp.QuoteMeta(p) + "$")
	}
	return re
}

// ignoreRule is one parsed .gitignore line.
type ignoreRule struct {
	pattern  string
	re       *regexp.Regexp
	hasSlash bool
	dirOnly  bool
	negate   bool
}

func parseGitignore(content string) []ignoreRule {
	content = strings.ReplaceAll(content, "\r\n", "\n")
	var rules []ignoreRule
	for _, raw := range strings.Split(content, "\n") {
		line := strings.TrimRight(raw, " \t")
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		var r ignoreRule
		if strings.HasPrefix(line, "!") {
			r.negate = true
			line = line[1:]
		}
		if strings.HasSuffix(line, "/") {
			r.dirOnly = true
			line = strings.TrimSuffix(line, "/")
		}
		anchored := strings.HasPrefix(line, "/")
		line = strings.TrimPrefix(line, "/")
		if line == "" {
			continue
		}
		r.pattern = line
		r.hasSlash = anchored || strings.Contains(line, "/")
		if r.hasSlash {
			r.re = globRegexp(line)
		}
		rules = append(rules, r)
	}
	return rules
}

// match reports whether rel (relative to the .gitignore directory) matches
// the rule.
func (r ignoreRule) match(rel string, isDir bool) bool {
	if r.dirOnly && !isDir {
		return false
	}
	if r.hasSlash {
		return r.re != nil && r.re.MatchString(rel)
	}
	ok, err := path.Match(r.pattern, path.Base(rel))
	return err == nil && ok
}

// ignoreCache loads and caches .gitignore files by project-relative directory.
type ignoreCache struct {
	root  string
	rules map[string][]ignoreRule
}

func (c *ignoreCache) rulesFor(dirRel string) []ignoreRule {
	if r, ok := c.rules[dirRel]; ok {
		return r
	}
	abs := c.root
	if dirRel != "" {
		abs = filepath.Join(c.root, filepath.FromSlash(dirRel))
	}
	var rules []ignoreRule
	if data, err := os.ReadFile(filepath.Join(abs, ".gitignore")); err == nil {
		rules = parseGitignore(string(data))
	}
	c.rules[dirRel] = rules
	return rules
}

// ignored applies the .gitignore rules from the project root down to the
// entry's parent directory. The last matching rule wins, so "!pattern"
// re-includes a path.
func (c *ignoreCache) ignored(projectRel string, isDir bool) bool {
	dir := path.Dir(projectRel)
	if dir == "." {
		dir = ""
	}
	chain := []string{""}
	if dir != "" {
		cur := ""
		for _, part := range strings.Split(dir, "/") {
			if cur == "" {
				cur = part
			} else {
				cur += "/" + part
			}
			chain = append(chain, cur)
		}
	}
	ignored := false
	for _, base := range chain {
		rel := projectRel
		if base != "" {
			prefix := base + "/"
			if !strings.HasPrefix(projectRel, prefix) {
				continue
			}
			rel = strings.TrimPrefix(projectRel, prefix)
		}
		for _, rule := range c.rulesFor(base) {
			if rule.match(rel, isDir) {
				ignored = !rule.negate
			}
		}
	}
	return ignored
}
