package scanner

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/Kirskov/Shapin/internal/contract"
	"github.com/Kirskov/Shapin/internal/providers"
)

const (
	pinnedCheckoutLine = "      - uses: actions/checkout@" + testFakeSHA + " # v4\n"
	runErrFmt          = "Run: %v"
)

// ── assertWithinRoot ──────────────────────────────────────────────────────────

func TestAssertWithinRoot(t *testing.T) {
	dir := t.TempDir()
	sub := filepath.Join(dir, "sub", "file.yml")
	if err := assertWithinRoot(sub, dir); err != nil {
		t.Errorf("expected no error for path inside root, got: %v", err)
	}
	outside := filepath.Join(dir, "..", "other")
	if err := assertWithinRoot(outside, dir); err == nil {
		t.Error("expected error for path outside root")
	}
}

// A path that does not exist yet is compared through its closest existing
// parent, which is evaluated like the root: a root reached through a symlink
// (or /var on macOS, a short name on Windows) must not make it escape.
func TestAssertWithinRootMissingPathThroughSymlink(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "root")
	other := filepath.Join(base, "other")
	for _, d := range []string{root, other} {
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	link := filepath.Join(base, "link")
	if err := os.Symlink(root, link); err != nil {
		t.Skipf("symlinks not available: %v", err)
	}
	if err := assertWithinRoot(filepath.Join(link, "sub", "new.yml"), root); err != nil {
		t.Errorf("missing path under a link to the root: %v", err)
	}
	escape := filepath.Join(root, "out")
	if err := os.Symlink(other, escape); err != nil {
		t.Fatal(err)
	}
	if err := assertWithinRoot(filepath.Join(escape, "sub", "new.yml"), root); err == nil {
		t.Error("missing path under a link that leaves the root must escape")
	}
}

// ── nothingToDoMessage ────────────────────────────────────────────────────────

// With one kind of pinning disabled, the summary of what was found is kept
// and says what was not checked; "Nothing to do" is only for both disabled.
func TestNoChangeMessageWithPinningDisabled(t *testing.T) {
	summary := fmt.Sprintf(msgAllPinnedFmt, 3, 2)
	cases := []struct {
		pinActions, pinImages bool
		want                  string
	}{
		{false, false, msgBothDisabled},
		{true, false, summary + msgImagesNotChecked},
		{false, true, summary + msgRefsNotChecked},
		{true, true, summary},
	}
	for _, c := range cases {
		if msg := noChangeMessage(c.pinActions, c.pinImages, 0, 0, summary); msg != c.want {
			t.Errorf("noChangeMessage(%v, %v) = %q, want %q", c.pinActions, c.pinImages, msg, c.want)
		}
	}
}

// ── openOutput ────────────────────────────────────────────────────────────────

func TestOpenOutputStdout(t *testing.T) {
	w, close, err := openOutput("")
	if err != nil {
		t.Fatal(err)
	}
	defer close()
	if w != os.Stdout {
		t.Error("expected os.Stdout when path is empty")
	}
}

func TestOpenOutputFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "out.txt")
	w, close, err := openOutput(path)
	if err != nil {
		t.Fatal(err)
	}
	defer close()
	if _, err := w.Write([]byte("hello")); err != nil {
		t.Fatal(err)
	}
	close()
	data, _ := os.ReadFile(path)
	if string(data) != "hello" {
		t.Errorf("expected 'hello', got %q", string(data))
	}
}

// ── matchProvider ─────────────────────────────────────────────────────────────

func TestMatchProvider(t *testing.T) {
	dir := t.TempDir()
	ghDir := dir + ghWorkflowDir
	if err := os.MkdirAll(ghDir, 0755); err != nil {
		t.Fatal(err)
	}
	path := ghDir + ciYML
	writeFile(t, path, "name: CI\n")

	pl := []contract.Provider{providers.NewGitHubResolver("")}
	p, err := matchProvider(path, dir, pl)
	if err != nil {
		t.Fatalf("expected match, got: %v", err)
	}
	if p == nil {
		t.Error("expected non-nil provider")
	}
}

func TestMatchProviderNoMatch(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "unknown.txt")
	writeFile(t, path, "content\n")

	pl := []contract.Provider{providers.NewGitHubResolver("")}
	_, err := matchProvider(path, dir, pl)
	if err == nil {
		t.Error("expected error for unmatched file")
	}
}

// ── renderJSON ────────────────────────────────────────────────────────────────

func TestRenderJSON(t *testing.T) {
	changes := []FileChange{
		{Path: "foo.yml", Changes: []Hunk{{Old: "old", New: "new", Line: 1}}},
	}
	var buf bytes.Buffer
	if err := renderJSON(&buf, changes); err != nil {
		t.Fatal(err)
	}
	var out []FileChange
	if err := json.Unmarshal(buf.Bytes(), &out); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
	if len(out) != 1 || out[0].Path != "foo.yml" {
		t.Errorf("unexpected output: %v", out)
	}
}

func TestRenderJSONEmpty(t *testing.T) {
	var buf bytes.Buffer
	if err := renderJSON(&buf, nil); err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(buf.String()) != "[]" {
		t.Errorf("expected [] for empty changes, got %q", buf.String())
	}
}

// ── renderSARIF ───────────────────────────────────────────────────────────────

func TestRenderSARIF(t *testing.T) {
	changes := []FileChange{
		{Path: "foo.yml", Changes: []Hunk{{Old: "old", New: "new", Line: 5}}},
	}
	var buf bytes.Buffer
	if err := renderSARIF(&buf, changes, "v1.0.0"); err != nil {
		t.Fatal(err)
	}
	var out map[string]any
	if err := json.Unmarshal(buf.Bytes(), &out); err != nil {
		t.Fatalf("invalid SARIF JSON: %v", err)
	}
	if out["version"] != "2.1.0" {
		t.Errorf("expected SARIF version 2.1.0, got %v", out["version"])
	}
}

func TestRenderSARIFEmpty(t *testing.T) {
	var buf bytes.Buffer
	if err := renderSARIF(&buf, nil, "v1.0.0"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), "2.1.0") {
		t.Error("expected SARIF version in output")
	}
}

// ── config_file ───────────────────────────────────────────────────────────────

func TestLoadConfigFileNotExist(t *testing.T) {
	// An explicitly requested config file that is missing must be reported.
	if _, err := LoadConfigFile("/nonexistent/path/.shapin.json"); err == nil {
		t.Fatal("expected error for missing explicit config file")
	}
}

func TestLoadConfigFileDefaultNotExist(t *testing.T) {
	// The implicit default (.shapin.json in cwd) may be absent.
	t.Chdir(t.TempDir())
	cfg, err := LoadConfigFile("")
	if err != nil {
		t.Fatalf("expected nil error for missing default file, got: %v", err)
	}
	if cfg != nil {
		t.Error("expected nil config for missing default file")
	}
}

func TestLoadConfigFileValid(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, ".shapin.json")
	writeFile(t, path, `{"dry-run": false, "pin-refs": true, "pin-images": false}`)

	cfg, err := LoadConfigFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg == nil {
		t.Fatal("expected non-nil config")
	}
	if *cfg.DryRun != false {
		t.Error("expected dry-run=false")
	}
}

func TestLoadConfigFileInvalidJSON(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, ".shapin.json")
	writeFile(t, path, `{invalid json}`)

	_, err := LoadConfigFile(path)
	if err == nil {
		t.Error("expected error for invalid JSON")
	}
}

func TestConfigFileApplyTo(t *testing.T) {
	f := true
	token := "mytoken"
	exclude := []string{"*.skip.yml"}
	mappings := map[string]string{"MYAPP": "registry/myapp"}

	cf := &ConfigFile{
		DryRun:      &f,
		GitLabToken: &token,
		Exclude:     exclude,
		TagMappings: mappings,
	}

	cfg := Config{}
	cf.ApplyTo(&cfg, map[string]bool{})

	if !cfg.DryRun {
		t.Error("expected DryRun=true")
	}
	if cfg.GitLabToken != token {
		t.Errorf("expected GitLabToken=%q, got %q", token, cfg.GitLabToken)
	}
	if len(cfg.Exclude) != 1 {
		t.Errorf("expected 1 exclude pattern, got %d", len(cfg.Exclude))
	}
	if cfg.TagMappings["MYAPP"] != "registry/myapp" {
		t.Error("expected tag mapping to be applied")
	}
}

func TestConfigFileApplyToNil(t *testing.T) {
	var cf *ConfigFile
	cfg := Config{DryRun: true}
	cf.ApplyTo(&cfg, map[string]bool{})
	if !cfg.DryRun {
		t.Error("nil ConfigFile.ApplyTo should be a no-op")
	}
}

func TestConfigFileApplyToExplicitFlags(t *testing.T) {
	f := false
	cf := &ConfigFile{DryRun: &f}
	cfg := Config{DryRun: true}
	cf.ApplyTo(&cfg, map[string]bool{"dry-run": true})
	if !cfg.DryRun {
		t.Error("explicit CLI flag should take precedence over config file")
	}
}

// ── Run ───────────────────────────────────────────────────────────────────────

func TestRunDryRunNoFiles(t *testing.T) {
	dir := t.TempDir()
	err := Run(Config{
		Path:       dir,
		DryRun:     true,
		PinActions: true,
		PinImages:  true,
		Format:     FormatText,
	})
	if err != nil {
		t.Fatalf(runErrFmt, err)
	}
}

func TestRunNothingToDoAlreadyPinned(t *testing.T) {
	dir := t.TempDir()
	ghDir := dir + ghWorkflowDir
	if err := os.MkdirAll(ghDir, 0755); err != nil {
		t.Fatal(err)
	}
	// Already pinned — Run should print "nothing to do"
	writeFile(t, ghDir+ciYML, pinnedCheckoutLine)
	err := Run(Config{
		Path:       dir,
		DryRun:     true,
		PinActions: true,
		PinImages:  true,
		Format:     FormatText,
	})
	if err != nil {
		t.Fatalf(runErrFmt, err)
	}
}

func TestRunNothingToDoPinActionsDisabled(t *testing.T) {
	dir := t.TempDir()
	ghDir := dir + ghWorkflowDir
	if err := os.MkdirAll(ghDir, 0755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, ghDir+ciYML, pinnedCheckoutLine)
	err := Run(Config{
		Path:       dir,
		DryRun:     true,
		PinActions: false,
		PinImages:  false,
		Format:     FormatText,
	})
	if err != nil {
		t.Fatalf(runErrFmt, err)
	}
}

func TestRunOutputToFile(t *testing.T) {
	dir := t.TempDir()
	outPath := filepath.Join(dir, "out.txt")
	err := Run(Config{
		Path:       dir,
		DryRun:     true,
		PinActions: true,
		PinImages:  true,
		Format:     FormatText,
		Output:     outPath,
	})
	if err != nil {
		t.Fatalf(runErrFmt, err)
	}
}

func TestRunJSONFormat(t *testing.T) {
	dir := t.TempDir()
	ghDir := dir + ghWorkflowDir
	if err := os.MkdirAll(ghDir, 0755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, ghDir+ciYML, pinnedCheckoutLine)
	outPath := filepath.Join(dir, "out.json")
	err := Run(Config{
		Path:       dir,
		DryRun:     true,
		PinActions: true,
		PinImages:  true,
		Format:     FormatJSON,
		Output:     outPath,
	})
	if err != nil {
		t.Fatalf("Run JSON: %v", err)
	}
}

func TestRunSARIFFormat(t *testing.T) {
	dir := t.TempDir()
	ghDir := dir + ghWorkflowDir
	if err := os.MkdirAll(ghDir, 0755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, ghDir+ciYML, pinnedCheckoutLine)
	outPath := filepath.Join(dir, "out.sarif")
	err := Run(Config{
		Path:       dir,
		DryRun:     true,
		PinActions: true,
		PinImages:  true,
		Format:     FormatSARIF,
		Output:     outPath,
	})
	if err != nil {
		t.Fatalf("Run SARIF: %v", err)
	}
}

func TestRunMatchesGlobInvalidPattern(t *testing.T) {
	// matchesGlob with invalid pattern should return false without panic
	result := matchesGlob("[invalid", "file.yml")
	if result {
		t.Error("expected false for invalid glob pattern")
	}
}

func TestRunAppliesChanges(t *testing.T) {
	srv := newFakeGitHubServer(map[string]string{"v4": testFakeSHA})
	defer srv.Close()

	dir := t.TempDir()
	ghDir := dir + ghWorkflowDir
	if err := os.MkdirAll(ghDir, 0755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, ghDir+ciYML, checkoutV4Line)

	// Inject fake HTTP client via a custom provider list is not possible through Run directly,
	// so we test Run with a real path and no token (will fail to resolve, but exercises the path).
	// Use processFile directly with fake server instead.
	pl := []contract.Provider{
		providers.NewGitHubResolverWithClient("", &http.Client{Transport: rewriteHost(srv.URL)}),
	}
	fc, _, err := processFile(ghDir+ciYML, dir, pl, processOpts{
		dryRun:     false,
		pinActions: true,
		pinImages:  false,
		format:     FormatText,
		out:        os.Stdout,
	})
	if err != nil {
		t.Fatal(err)
	}
	if fc == nil {
		t.Error("expected file to change")
	}
}

func TestRunJSON(t *testing.T) {
	srv := newFakeGitHubServer(map[string]string{"v4": testFakeSHA})
	defer srv.Close()

	dir := t.TempDir()
	ghDir := dir + ghWorkflowDir
	if err := os.MkdirAll(ghDir, 0755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, ghDir+ciYML, checkoutV4Line)

	outFile := filepath.Join(dir, "out.json")
	pl := []contract.Provider{
		providers.NewGitHubResolverWithClient("", &http.Client{Transport: rewriteHost(srv.URL)}),
	}
	fc, _, err := processFile(ghDir+ciYML, dir, pl, processOpts{
		dryRun:     true,
		pinActions: true,
		pinImages:  false,
		format:     FormatJSON,
		out:        os.Stdout,
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = outFile
	_ = fc
}

func TestRunSARIF(t *testing.T) {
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
	}
	fc, _, err := processFile(ghDir+ciYML, dir, pl, processOpts{
		dryRun:     true,
		pinActions: true,
		pinImages:  false,
		format:     FormatSARIF,
		out:        os.Stdout,
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = fc
}

func TestNoChangeMessage(t *testing.T) {
	cases := []struct {
		fileErrors, warnings int
		want                 string
	}{
		{0, 0, fmt.Sprintf(msgAllPinnedFmt, 3, 2)},
		{2, 0, fmt.Sprintf(msgFileErrorsFmt, 2)},
		{0, 3, fmt.Sprintf(msgWarningsFmt, 3)},
		{1, 3, fmt.Sprintf(msgFileErrorsFmt, 1)},
	}
	for _, c := range cases {
		if msg := noChangeMessage(true, true, c.fileErrors, c.warnings, fmt.Sprintf(msgAllPinnedFmt, 3, 2)); !strings.Contains(msg, c.want) {
			t.Errorf("noChangeMessage(%d, %d) = %q, want substring %q", c.fileErrors, c.warnings, msg, c.want)
		}
	}
}

func TestCheckRoot(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "file.yml")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		path, want string
	}{
		{dir, ""},
		{filepath.Join(dir, "missing"), "no such directory"},
		{file, "not a directory"},
	}
	for _, c := range cases {
		err := checkRoot(c.path)
		if (c.want == "") != (err == nil) || (err != nil && !strings.Contains(err.Error(), c.want)) {
			t.Errorf("checkRoot(%q) = %v, want %q", c.path, err, c.want)
		}
	}

	// Run stops before writing anything, and the error is not a check failure.
	out := filepath.Join(dir, "report.json")
	err := Run(Config{Path: filepath.Join(dir, "missing"), Check: true, Output: out})
	if err == nil || errors.Is(err, ErrCheckFailed) {
		t.Errorf("Run on a missing path: %v", err)
	}
	if _, statErr := os.Stat(out); !os.IsNotExist(statErr) {
		t.Errorf("output file created before the path was checked: %v", statErr)
	}
}

func TestCheckRootUnreadable(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("permissions are not enforced here")
	}
	dir := filepath.Join(t.TempDir(), "locked")
	if err := os.Mkdir(dir, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	if err := checkRoot(dir); err == nil || !strings.Contains(err.Error(), "permission denied") {
		t.Errorf("unreadable directory: %v", err)
	}
}
