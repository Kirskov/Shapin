package scanner

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeConfig(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

// The config file can live in .config/ (https://dot-config.github.io).
func TestLoadConfigFileFromConfigDir(t *testing.T) {
	for _, name := range []string{".shapin.json", ".config/shapin.json", ".config/.shapin.json"} {
		t.Run(name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			writeConfig(t, name, `{"verbose": true}`)
			cfg, err := LoadConfigFile("")
			if err != nil || cfg == nil || cfg.Verbose == nil || !*cfg.Verbose {
				t.Fatalf("%s not loaded: cfg=%+v err=%v", name, cfg, err)
			}
		})
	}
}

func TestLoadConfigFileSeveralDefaults(t *testing.T) {
	t.Chdir(t.TempDir())
	writeConfig(t, ".shapin.json", `{}`)
	writeConfig(t, ".config/shapin.json", `{"verbose": true}`)

	_, err := LoadConfigFile("")
	if err == nil || !strings.Contains(err.Error(), "several config files found") ||
		!strings.Contains(err.Error(), ".shapin.json") || !strings.Contains(err.Error(), filepath.Join(".config", "shapin.json")) {
		t.Fatalf("expected an ambiguity error naming both files, got %v", err)
	}

	// --config settles it.
	cfg, err := LoadConfigFile(filepath.Join(".config", "shapin.json"))
	if err != nil || cfg.Verbose == nil || !*cfg.Verbose {
		t.Fatalf("--config not honoured: cfg=%+v err=%v", cfg, err)
	}
}
