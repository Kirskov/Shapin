package scanner

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Kirskov/Shapin/internal/providers"
)

func testBuiltins() []namedProvider {
	return []namedProvider{
		{"github", providers.NewGitHubResolver("")},
		{"compose", providers.NewComposeResolver()},
	}
}

func TestBuildProvidersErrors(t *testing.T) {
	cases := []struct {
		files    []CustomFile
		patterns []CustomPattern
		want     string
	}{
		{[]CustomFile{{Glob: "ci/*.yml", As: "jenkins"}}, nil, `custom-files[0]: unknown format "jenkins" (valid: github, compose)`},
		{[]CustomFile{{Glob: "/abs/*.yml", As: "github"}}, nil, "custom-files[0]: glob"},
		{[]CustomFile{{Glob: "", As: "github"}}, nil, "custom-files[0]: empty glob"},
		{nil, []CustomPattern{{Files: "Makefile"}}, "custom-patterns[0]: missing image pattern"},
		{nil, []CustomPattern{{Files: "Makefile", Image: `IMAGE=(\S+)`}}, `custom-patterns (files "Makefile"): image pattern`},
		{nil, []CustomPattern{{Files: "", Image: `(?P<image>\S+)`}}, "empty glob"},
	}
	for _, c := range cases {
		_, err := buildProviders(testBuiltins(), c.files, c.patterns)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("expected error containing %q, got %v", c.want, err)
		}
	}
}

// User-defined providers come first, so they take precedence over built-ins.
func TestBuildProvidersPrecedence(t *testing.T) {
	list, err := buildProviders(testBuiltins(),
		[]CustomFile{{Glob: "ci/**/*.yml", As: "github"}},
		[]CustomPattern{
			{Files: "Makefile", Image: `IMAGE=(?P<image>\S+)`},
			{Files: "Makefile", Image: `BASE=(?P<image>\S+)`}, // grouped with the previous one
			{Files: "docker-compose.yml", Image: `x=(?P<image>\S+)`},
		})
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1+2+2 {
		t.Fatalf("got %d providers, want 5 (1 custom file, 2 pattern groups, 2 built-ins)", len(list))
	}
	first := func(path string) string {
		for _, p := range list {
			if p.IsMatch(path) {
				return p.Name()
			}
		}
		return ""
	}
	for path, want := range map[string]string{
		"ci/jobs/build.yml":       "GitHub Actions",
		"Makefile":                "Custom pattern",
		"docker-compose.yml":      "Custom pattern", // custom pattern wins over Compose
		".github/workflows/a.yml": "GitHub Actions",
		"compose.yaml":            "Docker Compose",
		"unrelated/file.txt":      "",
	} {
		if got := first(path); got != want {
			t.Errorf("%s handled by %q, want %q", path, got, want)
		}
	}
}

func TestLoadConfigFileCustom(t *testing.T) {
	path := filepath.Join(t.TempDir(), "shapin.json")
	if err := os.WriteFile(path, []byte(`{
		"custom-files": [{"glob": "ci/**/*.yml", "as": "github"}],
		"custom-patterns": [{"files": "Makefile", "image": "IMAGE \\?= (?P<image>\\S+)"}]
	}`), 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := LoadConfigFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var cfg Config
	f.ApplyTo(&cfg, nil)
	if len(cfg.CustomFiles) != 1 || cfg.CustomFiles[0] != (CustomFile{"ci/**/*.yml", "github"}) {
		t.Errorf("custom-files = %+v", cfg.CustomFiles)
	}
	if len(cfg.CustomPatterns) != 1 || cfg.CustomPatterns[0].Image != `IMAGE \?= (?P<image>\S+)` {
		t.Errorf("custom-patterns = %+v", cfg.CustomPatterns)
	}
}

func TestRunRejectsInvalidCustomConfig(t *testing.T) {
	err := Run(Config{Path: t.TempDir(), CustomFiles: []CustomFile{{Glob: "x", As: "nope"}}})
	if err == nil || !strings.Contains(err.Error(), "unknown format") {
		t.Errorf("expected a configuration error, got %v", err)
	}
}
