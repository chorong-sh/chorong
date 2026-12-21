// Package pathmatch canonicalizes filesystem paths and checks component-level
// directory containment.
package pathmatch

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Canonical converts path to a clean absolute path with symlinks resolved
// along the longest existing prefix. Empty paths and non-ENOENT resolution
// errors (such as permission denied or symlink loops) return an error.
func Canonical(path string) (string, error) {
	if path == "" {
		return "", errors.New("empty path")
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", fmt.Errorf("resolve path: %w", err)
	}
	existing := abs
	var rest []string
	for {
		resolved, err := filepath.EvalSymlinks(existing)
		if err == nil {
			parts := make([]string, 0, 1+len(rest))
			parts = append(parts, resolved)
			parts = append(parts, rest...)
			return filepath.Clean(filepath.Join(parts...)), nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return "", fmt.Errorf("resolve symlinks: %w", err)
		}
		parent := filepath.Dir(existing)
		if parent == existing {
			return abs, nil
		}
		rest = append([]string{filepath.Base(existing)}, rest...)
		existing = parent
	}
}

// Covers reports whether root equals target or contains target on whole path
// components (for example, /a/b covers /a/b and /a/b/c, not /a/bc). Both
// arguments should be canonical paths.
func Covers(root, target string) bool {
	if root == "" || target == "" {
		return false
	}
	rel, err := filepath.Rel(filepath.Clean(root), filepath.Clean(target))
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}
