package scanner

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A symlinked workflow file pointing outside the scanned tree must be
// rejected, otherwise a non dry-run would rewrite a file outside the root.
func TestAssertWithinRootRejectsSymlinkEscape(t *testing.T) {
	outside := filepath.Join(t.TempDir(), "target.yml")
	if err := os.WriteFile(outside, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	link := filepath.Join(root, "ci.yml")
	if err := os.Symlink(outside, link); err != nil {
		t.Skipf("symlinks unsupported: %v", err)
	}
	if err := assertWithinRoot(link, root); err == nil {
		t.Error("expected symlink escaping root to be rejected")
	}
}

func TestAssertWithinRootFilesystemRoot(t *testing.T) {
	if filepath.Separator != '/' {
		t.Skip("unix only")
	}
	if err := assertWithinRoot("/some/dir/file.yml", "/"); err != nil {
		t.Errorf("path under / should be accepted with --path /: %v", err)
	}
}

// With --format json/sarif and no matching files, the output must still be a
// valid document rather than the plain-text "No workflow files found." line.
func TestRunNoFilesMachineReadable(t *testing.T) {
	for _, format := range []string{FormatJSON, FormatSARIF} {
		out := filepath.Join(t.TempDir(), "out")
		err := Run(Config{Path: t.TempDir(), DryRun: true, Format: format, Output: out})
		if err != nil {
			t.Fatalf("%s: Run: %v", format, err)
		}
		data, _ := os.ReadFile(out)
		var v any
		if err := json.Unmarshal(data, &v); err != nil {
			t.Errorf("%s: output is not valid JSON: %v\n%s", format, err, data)
		}
		if format == FormatSARIF && strings.Contains(string(data), `"results": null`) {
			t.Errorf("SARIF results must be an array, got:\n%s", data)
		}
	}
}
