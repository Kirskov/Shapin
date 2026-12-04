package scanner

import (
	"fmt"
	"path/filepath"
	"strings"
)

// assertWithinRoot returns an error if path is not contained within root,
// preventing directory traversal attacks. Symlinks are resolved (when the
// path exists) so that a symlinked file pointing outside the scanned tree is
// rejected rather than read and rewritten.
func assertWithinRoot(path, root string) error {
	absRoot, err := resolvePath(root)
	if err != nil {
		return fmt.Errorf("resolving root: %w", err)
	}
	absPath, err := resolvePath(path)
	if err != nil {
		return fmt.Errorf("resolving path: %w", err)
	}
	rel, err := filepath.Rel(absRoot, absPath)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return fmt.Errorf("path %q escapes root %q", path, root)
	}
	return nil
}

// resolvePath returns the absolute form of p with symlinks evaluated. If the
// path does not exist (EvalSymlinks fails), the cleaned absolute path is used.
func resolvePath(p string) (string, error) {
	abs, err := filepath.Abs(p)
	if err != nil {
		return "", err
	}
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		return resolved, nil
	}
	return abs, nil
}
