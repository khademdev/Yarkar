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

// resolveNewPath resolves a path that must not exist yet. It follows symlinks
// in the nearest existing ancestor and requires the final path to stay inside
// the resolved project root. It never creates directories or files.
func resolveNewPath(projectRoot, p string) (abs, rel string, err error) {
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
	if info, lerr := os.Lstat(candidate); lerr == nil {
		if info.IsDir() {
			return "", "", fmt.Errorf("%s already exists and is a directory; write_file creates new files only", p)
		}
		return "", "", fmt.Errorf("%s already exists; write_file creates new files only; use edit_file to change an existing file", p)
	} else if !errors.Is(lerr, os.ErrNotExist) {
		if info, serr := os.Stat(filepath.Dir(candidate)); serr == nil && !info.IsDir() {
			return "", "", fmt.Errorf("cannot create %s: %s is not a directory", p, filepath.Base(filepath.Dir(candidate)))
		}
		return "", "", fmt.Errorf("check path %q: %w", p, lerr)
	}

	ancestor := filepath.Dir(candidate)
	missing := []string{filepath.Base(candidate)}
	for {
		info, serr := os.Stat(ancestor)
		if serr == nil {
			if !info.IsDir() {
				return "", "", fmt.Errorf("cannot create %s: %s is not a directory", p, filepath.Base(ancestor))
			}
			realAnc, eerr := filepath.EvalSymlinks(ancestor)
			if eerr != nil {
				return "", "", fmt.Errorf("resolve parent of %q: %w", p, eerr)
			}
			if !withinRoot(rootReal, realAnc) {
				return "", "", fmt.Errorf("path %q is outside the project root", p)
			}
			full := realAnc
			for i := len(missing) - 1; i >= 0; i-- {
				full = filepath.Join(full, missing[i])
			}
			full = filepath.Clean(full)
			if !withinRoot(rootReal, full) {
				return "", "", fmt.Errorf("path %q is outside the project root", p)
			}
			if _, lerr := os.Lstat(full); lerr == nil {
				return "", "", fmt.Errorf("%s already exists; write_file creates new files only; use edit_file to change an existing file", p)
			} else if !errors.Is(lerr, os.ErrNotExist) {
				return "", "", fmt.Errorf("check path %q: %w", p, lerr)
			}
			relPath, rerr := filepath.Rel(rootReal, full)
			if rerr != nil || !withinRoot(rootReal, full) {
				return "", "", fmt.Errorf("path %q is outside the project root", p)
			}
			return full, filepath.ToSlash(relPath), nil
		}
		if !errors.Is(serr, os.ErrNotExist) {
			return "", "", fmt.Errorf("resolve parent of %q: %w", p, serr)
		}
		// A broken symlink reports ErrNotExist from Stat but exists in Lstat.
		if _, lerr := os.Lstat(ancestor); lerr == nil {
			return "", "", fmt.Errorf("cannot create %s: %s is a broken symlink", p, filepath.Base(ancestor))
		}
		parent := filepath.Dir(ancestor)
		if parent == ancestor {
			return "", "", fmt.Errorf("cannot resolve parent of %q", p)
		}
		missing = append(missing, filepath.Base(ancestor))
		ancestor = parent
	}
}

// withinRoot reports whether p is inside root (or equal to it).
func withinRoot(root, p string) bool {
	rel, err := filepath.Rel(root, p)
	if err != nil || filepath.IsAbs(rel) {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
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
