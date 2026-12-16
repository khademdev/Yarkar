package tools

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// resolvePath resolves p (relative to the project root, or absolute) and
// follows symlinks. The resolved path must stay inside the resolved project
// root. It returns the absolute real path and the slash-separated path
// relative to the root.
func resolvePath(projectRoot, p string) (abs, rel string, err error) {
	if strings.TrimSpace(p) == "" {
		return "", "", errors.New("path is required")
	}
	if strings.ContainsRune(p, 0) {
		return "", "", errors.New("path contains a null byte")
	}
	if strings.TrimSpace(projectRoot) == "" {
		return "", "", errors.New("project root is not set")
	}
	rootAbs, err := filepath.Abs(projectRoot)
	if err != nil {
		return "", "", fmt.Errorf("resolve project root: %w", err)
	}
	rootReal, err := filepath.EvalSymlinks(rootAbs)
	if err != nil {
		return "", "", fmt.Errorf("resolve project root: %w", err)
	}

	candidate := p
	if !filepath.IsAbs(candidate) {
		candidate = filepath.Join(rootReal, candidate)
	}
	candidate = filepath.Clean(candidate)
	real, err := filepath.EvalSymlinks(candidate)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", "", fmt.Errorf("file not found: %s", p)
		}
		return "", "", fmt.Errorf("resolve path %q: %w", p, err)
	}

	relPath, err := filepath.Rel(rootReal, real)
	if err != nil || filepath.IsAbs(relPath) || relPath == ".." ||
		strings.HasPrefix(relPath, ".."+string(filepath.Separator)) {
		return "", "", fmt.Errorf("path %q is outside the project root", p)
	}
	return real, filepath.ToSlash(relPath), nil
}

// isTextSample reports whether a byte sample looks like text. A NUL byte is
// the same heuristic git uses to detect binary files.
func isTextSample(sample []byte) bool {
	for _, b := range sample {
		if b == 0 {
			return false
		}
	}
	return true
}
