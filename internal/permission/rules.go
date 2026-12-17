// Package permission loads the dangerous-pattern rules and stores
// session-scoped approvals. Rules are data in rules.toml; nothing here
// executes commands or touches the file system other than reading the home
// directory path for "~" expansion.
package permission

import (
	_ "embed"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"sync"

	"github.com/BurntSushi/toml"
)

// SchemaVersion is the only supported rules file schema version.
const SchemaVersion = 1

//go:embed rules.toml
var embeddedRules []byte

// Class is the result of classifying a command or path.
type Class string

// Classification results.
const (
	Safe      Class = "safe"
	Dangerous Class = "dangerous"
)

type rawRule struct {
	Name    string `toml:"name"`
	Pattern string `toml:"pattern"`
	Reason  string `toml:"reason"`
}

type rawRules struct {
	SchemaVersion int       `toml:"schema_version"`
	CommandRules  []rawRule `toml:"command_rules"`
	PathRules     []rawRule `toml:"path_rules"`
}

type compiledRule struct {
	name   string
	re     *regexp.Regexp
	reason string
}

// Rules is a validated, compiled set of dangerous-pattern rules. It is
// immutable after Load.
type Rules struct {
	commandRules []compiledRule
	pathRules    []compiledRule
}

// Load parses and validates a rules TOML document.
func Load(data []byte) (*Rules, error) {
	var raw rawRules
	if _, err := toml.Decode(string(data), &raw); err != nil {
		return nil, fmt.Errorf("parse rules: %w", err)
	}
	if raw.SchemaVersion != SchemaVersion {
		return nil, fmt.Errorf("unsupported rules schema_version %d (want %d)", raw.SchemaVersion, SchemaVersion)
	}
	if len(raw.CommandRules) == 0 {
		return nil, fmt.Errorf("rules: command_rules must not be empty")
	}
	if len(raw.PathRules) == 0 {
		return nil, fmt.Errorf("rules: path_rules must not be empty")
	}
	seen := make(map[string]bool)
	compile := func(kind string, list []rawRule) ([]compiledRule, error) {
		out := make([]compiledRule, 0, len(list))
		for i, rr := range list {
			name := strings.TrimSpace(rr.Name)
			pattern := strings.TrimSpace(rr.Pattern)
			reason := strings.TrimSpace(rr.Reason)
			if name == "" {
				return nil, fmt.Errorf("rules: %s rule %d has an empty name", kind, i)
			}
			if seen[name] {
				return nil, fmt.Errorf("rules: duplicate rule name %q", name)
			}
			seen[name] = true
			if pattern == "" {
				return nil, fmt.Errorf("rules: %s rule %q has an empty pattern", kind, name)
			}
			if reason == "" {
				return nil, fmt.Errorf("rules: %s rule %q has an empty reason", kind, name)
			}
			re, err := regexp.Compile("(?i)" + pattern)
			if err != nil {
				return nil, fmt.Errorf("rules: %s rule %q has an invalid pattern: %w", kind, name, err)
			}
			out = append(out, compiledRule{name: name, re: re, reason: reason})
		}
		return out, nil
	}
	commands, err := compile("command", raw.CommandRules)
	if err != nil {
		return nil, err
	}
	paths, err := compile("path", raw.PathRules)
	if err != nil {
		return nil, err
	}
	return &Rules{commandRules: commands, pathRules: paths}, nil
}

var (
	defaultOnce  sync.Once
	defaultValue *Rules
	defaultErr   error
)

// Default returns the rules compiled from the embedded rules.toml. The result
// is cached and must not be modified.
func Default() (*Rules, error) {
	defaultOnce.Do(func() {
		defaultValue, defaultErr = Load(embeddedRules)
	})
	return defaultValue, defaultErr
}

// ClassifyCommand classifies command with the embedded default rules.
func ClassifyCommand(command, projectRoot string) (Class, string) {
	r, err := Default()
	if err != nil {
		return Safe, ""
	}
	return r.ClassifyCommand(command, projectRoot)
}

// ClassifyPath classifies p with the embedded default rules.
func ClassifyPath(p, projectRoot string) (Class, string) {
	r, err := Default()
	if err != nil {
		return Safe, ""
	}
	return r.ClassifyPath(p, projectRoot)
}

var (
	whitespaceRe   = regexp.MustCompile(`[ \t\r\f\v]+`)
	redirectRe     = regexp.MustCompile(`>>?\s*([^\s;&|<>]+)`)
	tokenSplitRe   = regexp.MustCompile(`[;&|()<>]+|\s+`)
	windowsDriveRe = regexp.MustCompile(`(?i)^[a-z]:[\\/]`)
)

// NormalizeCommand trims a command, unifies line endings, and collapses runs
// of whitespace to single spaces. It is used to match rules and to key
// session-scoped grants.
func NormalizeCommand(command string) string {
	cmd := strings.TrimSpace(strings.ReplaceAll(command, "\r\n", "\n"))
	return whitespaceRe.ReplaceAllString(cmd, " ")
}

// ClassifyCommand returns Dangerous with a reason when command matches a
// dangerous command rule, redirects to a dangerous path, or mentions a
// dangerous path token. It never executes anything.
func (r *Rules) ClassifyCommand(command, projectRoot string) (Class, string) {
	normalized := NormalizeCommand(command)
	if normalized == "" {
		return Safe, ""
	}
	for _, rule := range r.commandRules {
		if rule.re.MatchString(normalized) {
			return Dangerous, rule.reason
		}
	}

	// Redirect targets such as "> /etc/x" or ">> ../outside".
	for _, m := range redirectRe.FindAllStringSubmatch(normalized, -1) {
		target := strings.Trim(m[1], `"'`)
		if target == "" || isNullDevice(target) {
			continue
		}
		if class, reason := r.ClassifyPath(target, projectRoot); class == Dangerous {
			return Dangerous, "redirect: " + reason
		}
	}

	// Path-like tokens touching protected paths (for example ~/.ssh or /etc).
	for _, token := range tokenSplitRe.Split(normalized, -1) {
		token = strings.Trim(token, `"'`)
		if token == "" || isNullDevice(token) {
			continue
		}
		candidates := []string{token}
		if i := strings.IndexByte(token, '='); i >= 0 && i+1 < len(token) {
			candidates = append(candidates, token[i+1:])
		}
		for _, c := range candidates {
			c = strings.Trim(c, `"'`)
			if !strings.ContainsAny(c, `/\~`) && !windowsDriveRe.MatchString(c) {
				continue
			}
			if ok, reason := r.matchPathRules(strings.ToLower(cleanSlash(c))); ok {
				return Dangerous, reason
			}
		}
	}
	return Safe, ""
}

// ClassifyPath returns Dangerous with a reason when p matches a dangerous
// path rule or resolves outside projectRoot. Relative paths resolve against
// projectRoot. It never touches the file system.
func (r *Rules) ClassifyPath(p, projectRoot string) (Class, string) {
	raw := normalizePathString(p)
	if raw == "" {
		return Safe, ""
	}
	slash := cleanSlash(raw)
	if ok, reason := r.matchPathRules(strings.ToLower(slash)); ok {
		return Dangerous, reason
	}
	root := userSlashPath(projectRoot)
	if root == "" {
		return Safe, ""
	}
	var target string
	if isAbsPath(raw) {
		target = slash
	} else {
		target = path.Clean(strings.TrimRight(root, "/") + "/" + slash)
	}
	if !withinSlashDir(foldDrive(root), foldDrive(target)) {
		return Dangerous, "path is outside the project root"
	}
	return Safe, ""
}

func (r *Rules) matchPathRules(lowerSlash string) (bool, string) {
	for _, rule := range r.pathRules {
		if rule.re.MatchString(lowerSlash) {
			return true, rule.reason
		}
	}
	return false, ""
}

func isNullDevice(p string) bool {
	return p == "/dev/null" || strings.EqualFold(p, "nul") || strings.EqualFold(p, `\\.\nul`)
}

// normalizePathString trims whitespace and quotes and expands a leading "~",
// "$HOME", or "${HOME}" to the user's home directory.
func normalizePathString(p string) string {
	p = strings.TrimSpace(p)
	p = strings.Trim(p, `"'`)
	if p == "" {
		return ""
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		switch {
		case p == "~":
			p = home
		case strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`):
			p = filepath.Join(home, p[2:])
		}
		for _, prefix := range []string{"${HOME}/", "${HOME}\\", "$HOME/", "$HOME\\"} {
			if strings.HasPrefix(p, prefix) {
				p = filepath.Join(home, p[len(prefix):])
				break
			}
		}
	}
	return p
}

// cleanSlash converts separators to "/" and cleans the result without
// touching the file system.
func cleanSlash(p string) string {
	return path.Clean(strings.ReplaceAll(p, `\`, "/"))
}

// isAbsPath reports whether p looks absolute on POSIX or Windows, even when
// the current OS treats the other form as relative.
func isAbsPath(p string) bool {
	return filepath.IsAbs(p) || strings.HasPrefix(p, "/") || strings.HasPrefix(p, `\`) || windowsDriveRe.MatchString(p)
}

// userSlashPath returns projectRoot as an absolute, cleaned, slash path.
func userSlashPath(projectRoot string) string {
	p := strings.TrimSpace(projectRoot)
	if p == "" {
		return ""
	}
	if !isAbsPath(p) {
		if abs, err := filepath.Abs(p); err == nil {
			p = abs
		}
	}
	return cleanSlash(p)
}

func foldDrive(p string) string {
	if windowsDriveRe.MatchString(p) {
		return strings.ToLower(p)
	}
	return p
}

func withinSlashDir(root, target string) bool {
	root = cleanSlash(root)
	if root == "/" {
		return strings.HasPrefix(target, "/")
	}
	root = strings.TrimRight(root, "/")
	return target == root || strings.HasPrefix(target, root+"/")
}
