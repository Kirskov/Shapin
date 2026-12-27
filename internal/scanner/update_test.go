package scanner

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRunUpdateValidation(t *testing.T) {
	err := Run(Config{Path: t.TempDir(), Update: "latest", Output: filepath.Join(t.TempDir(), "o")})
	if err == nil || !strings.Contains(err.Error(), `invalid update level "latest"`) {
		t.Errorf("expected an invalid level error, got %v", err)
	}
	// Validated in check mode too, even though updates are not applied there.
	err = Run(Config{Path: t.TempDir(), Check: true, Update: "minor", UpdateIgnore: []string{"["}, Output: filepath.Join(t.TempDir(), "o")})
	if err == nil || !strings.Contains(err.Error(), "invalid update-ignore pattern") {
		t.Errorf("expected an invalid pattern error, got %v", err)
	}
}

// --check never applies updates: an available update must not fail the check.
func TestCheckIgnoresUpdates(t *testing.T) {
	root := t.TempDir()
	// A Terraform source pinned to an unreachable host: an update attempt
	// would warn (and fail the check); with --check no request is made.
	tf := `module "a" {
  source = "git::https://update.invalid/org/a.git?ref=` + strings.Repeat("a", 40) + `" # v1.0.0
}
`
	if err := os.WriteFile(filepath.Join(root, "main.tf"), []byte(tf), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := Config{Path: root, Check: true, DryRun: true, PinActions: true, Update: "major", Output: filepath.Join(t.TempDir(), "o")}
	if err := Run(cfg); err != nil {
		t.Errorf("--check with --update must not try to update: %v", err)
	}
}

// --fail-on-update makes --check look for updates: here the update attempt
// on the unreachable host warns, so the check fails.
func TestFailOnUpdate(t *testing.T) {
	root := t.TempDir()
	tf := `module "a" {
  source = "git::https://update.invalid/org/a.git?ref=` + strings.Repeat("a", 40) + `" # v1.0.0
}
`
	if err := os.WriteFile(filepath.Join(root, "main.tf"), []byte(tf), 0o600); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(t.TempDir(), "o")
	cfg := Config{Path: root, Check: true, DryRun: true, PinActions: true, Update: "major", FailOnUpdate: true, Output: out}
	if err := Run(cfg); !errors.Is(err, ErrCheckFailed) {
		t.Errorf("expected the check to look for updates and fail, got %v", err)
	}

	for _, c := range []Config{
		{Path: root, Check: true, FailOnUpdate: true, Output: out},                   // no --update
		{Path: root, DryRun: true, Update: "minor", FailOnUpdate: true, Output: out}, // no --check
	} {
		if err := Run(c); err == nil || !strings.Contains(err.Error(), "--fail-on-update requires") {
			t.Errorf("%+v: expected a usage error, got %v", c, err)
		}
	}

	if err := checkResult(1, 0, 0, true); err == nil || !strings.Contains(err.Error(), "available updates") {
		t.Errorf("checkResult message: %v", err)
	}
}

// --fail-on-alias makes --check fail on refs pinned on a tag that moves.
func TestFailOnAlias(t *testing.T) {
	root := t.TempDir()
	tf := `module "a" {
  source = "git::https://update.invalid/org/a.git?ref=` + strings.Repeat("a", 40) + `" # v1
}
`
	if err := os.WriteFile(filepath.Join(root, "main.tf"), []byte(tf), 0o600); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(t.TempDir(), "o")
	cfg := Config{Path: root, Check: true, DryRun: true, PinActions: true, Output: out}
	if err := Run(cfg); err != nil {
		t.Errorf("without --fail-on-alias a pinned series tag passes, got %v", err)
	}
	cfg.FailOnAlias = true
	if err := Run(cfg); !errors.Is(err, ErrCheckFailed) {
		t.Errorf("with --fail-on-alias a pinned series tag fails, got %v", err)
	}
	if err := Run(Config{Path: root, DryRun: true, PinActions: true, FailOnAlias: true, Output: out}); err == nil ||
		!strings.Contains(err.Error(), "--fail-on-alias requires --check") {
		t.Errorf("expected a usage error without --check, got %v", err)
	}
}
