package scanner

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRunRegistryAuth(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("DOCKER_CONFIG", dir)
	cfg := Config{Path: t.TempDir(), DryRun: true, PinImages: true, RegistryAuth: true, Output: filepath.Join(t.TempDir(), "out.txt")}

	// --registry-auth with no Docker config is an error, not a silent fallback.
	if err := Run(cfg); err == nil || !strings.Contains(err.Error(), "registry auth") {
		t.Fatalf("expected a registry auth error, got %v", err)
	}

	if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte(`{"auths":{}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Run(cfg); err != nil {
		t.Fatalf("Run with a valid Docker config: %v", err)
	}

	// Without the flag the Docker config is never read.
	if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte(`not json`), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg.RegistryAuth = false
	if err := Run(cfg); err != nil {
		t.Fatalf("Docker config read without --registry-auth: %v", err)
	}
}
