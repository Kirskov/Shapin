package scanner

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const pinnedCompose = "services:\n  web:\n    image: nginx@sha256:" +
	"6784fb0834aa7dbbe12e3d7471e69c290df3e6ba810dc38b34ae33d3c1c05f7d\n"

func checkConfig(dir string, format string) Config {
	return Config{
		Path: dir, Check: true, DryRun: true, PinActions: true, PinImages: true,
		Format: format, Output: filepath.Join(dir, "..", filepath.Base(dir)+".out"),
	}
}

func TestCheckPassesWhenEverythingPinned(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "compose.yml"), pinnedCompose)
	if err := Run(checkConfig(dir, FormatText)); err != nil {
		t.Fatalf("expected check to pass, got %v", err)
	}
}

func TestCheckPassesWithNoFiles(t *testing.T) {
	if err := Run(checkConfig(t.TempDir(), FormatText)); err != nil {
		t.Fatalf("expected check to pass on an empty tree, got %v", err)
	}
}

// A floating `latest` tag cannot be pinned and only yields a warning: check
// mode must still fail, in every output format.
func TestCheckFailsOnLatestTag(t *testing.T) {
	for _, format := range []string{FormatText, FormatJSON, FormatSARIF} {
		dir := t.TempDir()
		writeFile(t, filepath.Join(dir, "compose.yml"), "services:\n  web:\n    image: nginx:latest\n")
		err := Run(checkConfig(dir, format))
		if !errors.Is(err, ErrCheckFailed) {
			t.Fatalf("%s: expected ErrCheckFailed, got %v", format, err)
		}
		if !strings.Contains(err.Error(), "1 warning(s)") {
			t.Errorf("%s: unexpected message %q", format, err)
		}
	}
}

func TestCheckFailsOnDockerfileLatest(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "Dockerfile"), "FROM alpine:latest\n")
	if err := Run(checkConfig(dir, FormatText)); !errors.Is(err, ErrCheckFailed) {
		t.Fatalf("expected ErrCheckFailed for FROM alpine:latest, got %v", err)
	}
}

// Check mode must never write, even if DryRun is false.
func TestCheckNeverWrites(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "compose.yml")
	const content = "services:\n  web:\n    image: nginx:latest\n"
	writeFile(t, path, content)
	cfg := checkConfig(dir, FormatText)
	cfg.DryRun = false
	_ = Run(cfg)
	if got, _ := os.ReadFile(path); string(got) != content {
		t.Errorf("check mode modified the file:\n%s", got)
	}
}

func TestCheckResult(t *testing.T) {
	if err := checkResult(0, 0, 0, false); err != nil {
		t.Errorf("clean scan should pass, got %v", err)
	}
	err := checkResult(2, 1, 1, false)
	if !errors.Is(err, ErrCheckFailed) {
		t.Fatalf("expected ErrCheckFailed, got %v", err)
	}
	for _, want := range []string{fmt.Sprintf(reasonUnpinnedFmt, 2), fmt.Sprintf(reasonWarningsFmt, 1), fmt.Sprintf(reasonFileErrorsFmt, 1)} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("missing %q in %q", want, err)
		}
	}
}

// Without --check, the same findings do not make Run fail.
func TestNoCheckDoesNotFail(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "compose.yml"), "services:\n  web:\n    image: nginx:latest\n")
	cfg := checkConfig(dir, FormatText)
	cfg.Check = false
	if err := Run(cfg); err != nil {
		t.Fatalf("expected no error without --check, got %v", err)
	}
}
