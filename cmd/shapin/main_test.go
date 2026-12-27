package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func buildBinary(t *testing.T) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "shapin")
	if runtime.GOOS == "windows" {
		bin += ".exe" // Windows only runs files with an executable extension
	}
	cmd := exec.Command("go", "build", "-o", bin, ".")
	cmd.Dir = "."
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build failed: %v\n%s", err, out)
	}
	return bin
}

func TestMainVersion(t *testing.T) {
	bin := buildBinary(t)
	out, err := exec.Command(bin, "--version").CombinedOutput()
	if err != nil {
		t.Fatalf("--version failed: %v\n%s", err, out)
	}
	if !strings.Contains(string(out), "dev") {
		t.Errorf("expected version output, got: %s", out)
	}
}

func TestMainDryRunNoFiles(t *testing.T) {
	bin := buildBinary(t)
	dir := t.TempDir()
	out, err := exec.Command(bin, "--path", dir).CombinedOutput()
	if err != nil {
		t.Fatalf("dry-run failed: %v\n%s", err, out)
	}
}

func TestMainInvalidConfigFile(t *testing.T) {
	bin := buildBinary(t)
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "bad.json")
	if err := os.WriteFile(cfgPath, []byte("{invalid}"), 0644); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(bin, "--config", cfgPath, "--path", dir)
	out, err := cmd.CombinedOutput()
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) || exitErr.ExitCode() != 1 || !strings.Contains(string(out), "parsing config file") {
		t.Errorf("expected exit code 1 and a config error, got %v: %s", err, out)
	}
}

func TestMainUsageDoesNotLeakTokens(t *testing.T) {
	bin := buildBinary(t)
	const secret = "ghp_supersecretvalue"
	cmd := exec.Command(bin, "--help")
	cmd.Env = append(os.Environ(), "GITHUB_TOKEN="+secret, "GITLAB_TOKEN="+secret, "FORGEJO_TOKEN="+secret)
	out, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(out), "Usage: shapin") {
		t.Fatalf("expected the usage text, got %v: %s", err, out)
	}
	if strings.Contains(string(out), secret) {
		t.Errorf("usage output leaks token:\n%s", out)
	}
}

func TestMainCheckExitCode(t *testing.T) {
	bin := buildBinary(t)

	clean := t.TempDir()
	if out, err := exec.Command(bin, "--check", "--path", clean).CombinedOutput(); err != nil {
		t.Fatalf("--check on a clean tree should exit 0: %v\n%s", err, out)
	}

	dirty := t.TempDir()
	if err := os.WriteFile(filepath.Join(dirty, "compose.yml"), []byte("services:\n  web:\n    image: nginx:latest\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(bin, "--check", "--path", dirty).CombinedOutput()
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) || exitErr.ExitCode() != 1 {
		t.Fatalf("--check with a latest tag should exit 1, got %v\n%s", err, out)
	}
	if !strings.Contains(string(out), "check failed") {
		t.Errorf("expected a check failure message, got:\n%s", out)
	}
}
