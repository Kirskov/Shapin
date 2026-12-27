package scanner

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/Kirskov/Shapin/internal/contract"
	"github.com/Kirskov/Shapin/internal/providers"
)

const (
	ghWorkflowCI    = ".github/workflows/ci.yml"
	ghWorkflowSkip  = ".github/workflows/skip.yml"
	ghWorkflowDir   = "/.github/workflows"
	ciYML           = "/ci.yml"
	checkoutV4Line  = "      - uses: actions/checkout@v4\n"
	testFakeSHA     = "aabbccdd11223344556677889900aabbccdd1100"
	gitlabCom       = "https://gitlab.com"
	gitlabCIYML     = ".gitlab-ci.yml"
	gitRefsTagsPath = "/git/refs/tags/"
	commitsPath     = "/commits/"
)

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
}

type rewriteHostTransport struct{ base string }

func (tr rewriteHostTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	req = req.Clone(req.Context())
	req.URL.Scheme = "http"
	req.URL.Host = strings.TrimPrefix(tr.base, "http://")
	return http.DefaultTransport.RoundTrip(req)
}

func rewriteHost(base string) http.RoundTripper { return rewriteHostTransport{base: base} }

func newFakeGitHubServer(tagSHAs map[string]string) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, gitRefsTagsPath) {
			tag := strings.Split(r.URL.Path, gitRefsTagsPath)[1]
			sha, ok := tagSHAs[tag]
			if !ok {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			json.NewEncoder(w).Encode(map[string]any{"object": map[string]string{"sha": sha, "type": "commit"}})
			return
		}
		if strings.Contains(r.URL.Path, commitsPath) {
			ref := strings.Split(r.URL.Path, commitsPath)[1]
			sha, ok := tagSHAs[ref]
			if !ok {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			json.NewEncoder(w).Encode(map[string]string{"sha": sha})
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
}

// ── diffLines ─────────────────────────────────────────────────────────────────

func TestDiffLinesSubstitution(t *testing.T) {
	// Normal case: same line count, values replaced inline.
	original := "FROM golang:1.24\nRUN echo hi\n"
	updated := "FROM golang@sha256:abc\nRUN echo hi\n"
	var hunks []Hunk
	diffLines(original, updated, func(line int, o, u string) {
		hunks = append(hunks, Hunk{Line: line, Old: o, New: u})
	})
	if len(hunks) != 1 {
		t.Fatalf("expected 1 hunk, got %d: %v", len(hunks), hunks)
	}
	if hunks[0].Line != 1 {
		t.Errorf("expected change on line 1, got line %d", hunks[0].Line)
	}
	if hunks[0].Old != "FROM golang:1.24" {
		t.Errorf("unexpected old: %q", hunks[0].Old)
	}
	if hunks[0].New != "FROM golang@sha256:abc" {
		t.Errorf("unexpected new: %q", hunks[0].New)
	}
}

func TestDiffLinesInsertion(t *testing.T) {
	// Dockerfile FROM pinning inserts a comment line above FROM.
	// Subsequent lines (COPY, RUN) must NOT appear as changed.
	original := "FROM alpine:3.23\nCOPY foo /foo\nRUN echo done\n"
	updated := "# alpine:3.23\nFROM alpine@sha256:abc\nCOPY foo /foo\nRUN echo done\n"
	type change struct{ old, new string }
	var changes []change
	diffLines(original, updated, func(_ int, o, u string) {
		changes = append(changes, change{o, u})
	})
	// Must be exactly 2 hunks — the two changed lines — with COPY and RUN untouched.
	if len(changes) != 2 {
		t.Fatalf("expected 2 hunks, got %d: %v", len(changes), changes)
	}
	// Together the two hunks must account for the comment insertion and FROM replacement.
	allOld := changes[0].old + changes[1].old
	allNew := changes[0].new + changes[1].new
	if !strings.Contains(allOld+allNew, "FROM alpine:3.23") {
		t.Errorf("expected FROM alpine:3.23 in hunks, got: %v", changes)
	}
	if !strings.Contains(allOld+allNew, "# alpine:3.23") {
		t.Errorf("expected # alpine:3.23 in hunks, got: %v", changes)
	}
	if !strings.Contains(allOld+allNew, "FROM alpine@sha256:abc") {
		t.Errorf("expected FROM alpine@sha256:abc in hunks, got: %v", changes)
	}
}

func TestDiffLinesUnchanged(t *testing.T) {
	content := "line1\nline2\nline3\n"
	var hunks []Hunk
	diffLines(content, content, func(line int, o, u string) {
		hunks = append(hunks, Hunk{Line: line, Old: o, New: u})
	})
	if len(hunks) != 0 {
		t.Errorf("expected no hunks for identical content, got %d", len(hunks))
	}
}

// ── findWorkflowFiles ─────────────────────────────────────────────────────────

func TestFindWorkflowFiles(t *testing.T) {
	dir := t.TempDir()
	ghDir := dir + ghWorkflowDir
	if err := os.MkdirAll(ghDir, 0755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, ghDir+ciYML, "name: CI\n")
	writeFile(t, ghDir+"/release.yaml", "name: Release\n")
	glDir := dir + "/.gitlab"
	if err := os.MkdirAll(glDir, 0755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, glDir+"/pipeline.yml", "stage: build\n")
	writeFile(t, dir+"/.gitlab-ci.yml", "include:\n")
	writeFile(t, dir+"/README.md", "# readme\n")
	if err := os.MkdirAll(dir+"/node_modules/.bin", 0755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, dir+"/node_modules/.bin/ci.yml", "should be skipped\n")

	pl := []contract.Provider{
		providers.NewGitHubResolver(""),
		providers.NewGitLabResolver(gitlabCom, "", nil),
	}
	files, err := findWorkflowFiles(dir, pl, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 4 {
		t.Errorf("expected 4 files, got %d: %v", len(files), files)
	}
	for _, f := range files {
		if strings.Contains(f, "node_modules") {
			t.Errorf("node_modules file should be excluded: %s", f)
		}
	}
}

// ── isExcluded ────────────────────────────────────────────────────────────────

func TestIsExcluded(t *testing.T) {
	cases := []struct {
		path     string
		patterns []string
		want     bool
	}{
		{ghWorkflowSkip, []string{ghWorkflowSkip}, true},
		{ghWorkflowCI, []string{"*.yml"}, true},
		{ghWorkflowCI, []string{ghWorkflowSkip}, false},
		{ghWorkflowCI, []string{}, false},
		{gitlabCIYML, []string{gitlabCIYML}, true},
	}
	for _, c := range cases {
		if got := isExcluded(c.path, c.patterns); got != c.want {
			t.Errorf("isExcluded(%q, %v) = %v, want %v", c.path, c.patterns, got, c.want)
		}
	}
}

func TestFindWorkflowFilesExclude(t *testing.T) {
	dir := t.TempDir()
	ghDir := dir + ghWorkflowDir
	if err := os.MkdirAll(ghDir, 0755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, ghDir+ciYML, checkoutV4Line)
	writeFile(t, ghDir+"/release.yml", checkoutV4Line)

	pl := []contract.Provider{providers.NewGitHubResolver("")}
	files, err := findWorkflowFiles(dir, pl, []string{".github/workflows/release.yml"})
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 1 {
		t.Fatalf("expected 1 file after exclude, got %d: %v", len(files), files)
	}
	if filepath.Base(files[0]) != "ci.yml" {
		t.Errorf("expected ci.yml to remain, got %s", files[0])
	}
}

// ── runner ────────────────────────────────────────────────────────────────────

func TestRunnerDryRun(t *testing.T) {
	srv := newFakeGitHubServer(map[string]string{"v4": testFakeSHA})
	defer srv.Close()

	dir := t.TempDir()
	ghDir := dir + ghWorkflowDir
	if err := os.MkdirAll(ghDir, 0755); err != nil {
		t.Fatal(err)
	}
	original := checkoutV4Line
	writeFile(t, ghDir+ciYML, original)

	pl := []contract.Provider{
		providers.NewGitHubResolverWithClient("", &http.Client{Transport: rewriteHost(srv.URL)}),
		providers.NewGitLabResolver(gitlabCom, "", nil),
	}
	files, err := findWorkflowFiles(dir, pl, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if _, _, err := processFile(f, dir, pl, processOpts{dryRun: true, pinActions: true, pinImages: false, format: FormatText, out: os.Stdout}); err != nil {
			t.Fatalf("processFile: %v", err)
		}
	}
	got, err := os.ReadFile(ghDir + ciYML)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != original {
		t.Errorf("dry-run modified file; want original content, got:\n%s", string(got))
	}
}

func TestRunnerAppliesChanges(t *testing.T) {
	srv := newFakeGitHubServer(map[string]string{"v4": testFakeSHA})
	defer srv.Close()

	dir := t.TempDir()
	ghDir := dir + ghWorkflowDir
	if err := os.MkdirAll(ghDir, 0755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, ghDir+ciYML, checkoutV4Line)

	pl := []contract.Provider{
		providers.NewGitHubResolverWithClient("", &http.Client{Transport: rewriteHost(srv.URL)}),
		providers.NewGitLabResolver(gitlabCom, "", nil),
	}
	fc, _, err := processFile(ghDir+ciYML, dir, pl, processOpts{dryRun: false, pinActions: true, pinImages: false, format: FormatText, out: os.Stdout})
	if err != nil {
		t.Fatalf("processFile: %v", err)
	}
	if fc == nil {
		t.Error("expected changed=true")
	}
	got, err := os.ReadFile(ghDir + ciYML)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(got), testFakeSHA) {
		t.Errorf("expected pinned SHA in file, got:\n%s", string(got))
	}
}

func TestRunnerConcurrency(t *testing.T) {
	srv := newFakeGitHubServer(map[string]string{"v3": testFakeSHA, "v4": testFakeSHA})
	defer srv.Close()

	dir := t.TempDir()
	ghDir := dir + ghWorkflowDir
	if err := os.MkdirAll(ghDir, 0755); err != nil {
		t.Fatal(err)
	}

	const numFiles = 20
	createWorkflowFiles(t, ghDir, numFiles)

	pl := []contract.Provider{
		providers.NewGitHubResolverWithClient("", &http.Client{Transport: rewriteHost(srv.URL)}),
		providers.NewGitLabResolver(gitlabCom, "", nil),
	}
	files, err := findWorkflowFiles(dir, pl, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != numFiles {
		t.Fatalf("expected %d files, got %d", numFiles, len(files))
	}

	anyChanged := processFilesConcurrently(t, files, dir, pl)
	if !anyChanged {
		t.Error("expected at least one file to change")
	}

	assertFilesPinned(t, ghDir, numFiles, testFakeSHA)
}

func createWorkflowFiles(t *testing.T, ghDir string, n int) {
	t.Helper()
	for i := range n {
		ref := "v4"
		if i%2 == 0 {
			ref = "v3"
		}
		writeFile(t, fmt.Sprintf("%s/workflow_%d.yml", ghDir, i),
			fmt.Sprintf("      - uses: actions/checkout@%s\n", ref))
	}
}

func processFilesConcurrently(t *testing.T, files []string, root string, pl []contract.Provider) bool {
	t.Helper()
	var wg sync.WaitGroup
	sem := make(chan struct{}, 8)
	var anyChanged atomic.Bool
	for _, f := range files {
		wg.Add(1)
		sem <- struct{}{}
		go func(path string) {
			defer wg.Done()
			defer func() { <-sem }()
			fc, _, err := processFile(path, root, pl, processOpts{dryRun: false, pinActions: true, pinImages: false, format: FormatText, out: os.Stdout})
			if err != nil {
				t.Errorf("processFile(%s): %v", path, err)
				return
			}
			if fc != nil {
				anyChanged.Store(true)
			}
		}(f)
	}
	wg.Wait()
	return anyChanged.Load()
}

func assertFilesPinned(t *testing.T, ghDir string, n int, sha string) {
	t.Helper()
	for i := range n {
		data, err := os.ReadFile(fmt.Sprintf("%s/workflow_%d.yml", ghDir, i))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(data), sha) {
			t.Errorf("file %d was not pinned: %s", i, string(data))
		}
	}
}
