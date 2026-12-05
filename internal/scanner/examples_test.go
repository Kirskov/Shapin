package scanner

import (
	"io/fs"
	"path/filepath"
	"testing"
)

// The examples/ files are unpinned on purpose. The repository's own
// `shapin --check` (CI job "pinning") must skip them: every file must match
// an exclude pattern of the root .shapin.json, which has one pattern per
// directory depth (exclude globs do not cross "/").
func TestExamplesExcludedFromSelfCheck(t *testing.T) {
	const repoRoot = "../.."
	cfg, err := LoadConfigFile(filepath.Join(repoRoot, defaultConfigFile))
	if err != nil || cfg == nil {
		t.Fatalf("loading the root %s: %v", defaultConfigFile, err)
	}
	n := 0
	err = filepath.WalkDir(filepath.Join(repoRoot, "examples"), func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		n++
		rel, _ := filepath.Rel(repoRoot, path)
		if !isExcluded(filepath.ToSlash(rel), cfg.Exclude) {
			t.Errorf("%s is not excluded by the root %s: add a deeper examples/ pattern", rel, defaultConfigFile)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if n == 0 {
		t.Fatal("no example files found")
	}
}
