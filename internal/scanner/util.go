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

// resolvePath returns the absolute form of p with symlinks evaluated. When p
// does not exist, its closest existing parent is evaluated and the rest is
// appended: EvalSymlinks also rewrites the parent (a symlink, /var to
// /private/var on macOS, a Windows short name such as RUNNER~1), and the
// result must compare with an evaluated root.
func resolvePath(p string) (string, error) {
	abs, err := filepath.Abs(p)
	if err != nil {
		return "", err
	}
	rest := ""
	for dir := abs; ; {
		if resolved, err := filepath.EvalSymlinks(dir); err == nil {
			return filepath.Join(resolved, rest), nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return abs, nil
		}
		rest = filepath.Join(filepath.Base(dir), rest)
		dir = parent
	}
}
