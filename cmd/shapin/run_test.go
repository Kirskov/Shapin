package main

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/Kirskov/Shapin/internal/scanner"
)

func env(vars map[string]string) func(string) string {
	return func(k string) string { return vars[k] }
}

// parse runs parseConfig from an empty working directory, so no stray
// .shapin.json is picked up.
func parse(t *testing.T, args []string, vars map[string]string) (scanner.Config, bool, error, string) {
	t.Helper()
	t.Chdir(t.TempDir())
	var stderr bytes.Buffer
	cfg, version, err := parseConfig(args, &stderr, env(vars))
	return cfg, version, err, stderr.String()
}

func TestParseConfigDefaults(t *testing.T) {
	cfg, version, err, _ := parse(t, nil, nil)
	if err != nil || version {
		t.Fatalf("unexpected err=%v version=%v", err, version)
	}
	want := scanner.Config{
		Path: ".", DryRun: true, GitLabHost: "https://gitlab.com",
		PinActions: true, PinImages: true, Format: scanner.FormatText, Version: Version,
		Update: "none",
	}
	if !reflect.DeepEqual(cfg, want) {
		t.Errorf("defaults:\n got %+v\nwant %+v", cfg, want)
	}
}

func TestParseConfigFlags(t *testing.T) {
	cfg, _, err, _ := parse(t, []string{
		"--path", "repo", "--dry-run=false", "--pin-images=false", "--format", "sarif",
		"--output", "out.sarif", "--exclude", " a.yml, ,b/*.yml ", "--forgejo-host", "https://git.example.com",
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Path != "repo" || cfg.DryRun || cfg.PinImages || !cfg.PinActions ||
		cfg.Format != "sarif" || cfg.Output != "out.sarif" || cfg.ForgejoHost != "https://git.example.com" {
		t.Errorf("flags not applied: %+v", cfg)
	}
	if !reflect.DeepEqual(cfg.Exclude, []string{"a.yml", "b/*.yml"}) {
		t.Errorf("exclude = %q", cfg.Exclude)
	}
}

// Precedence for tokens: CLI flag > config file > environment variable.
func TestParseConfigTokenPrecedence(t *testing.T) {
	vars := map[string]string{"GITHUB_TOKEN": "env-gh", "GITLAB_TOKEN": "env-gl", "FORGEJO_TOKEN": "env-fj"}

	cfg, _, _, _ := parse(t, nil, vars)
	if cfg.GitHubToken != "env-gh" || cfg.GitLabToken != "env-gl" || cfg.ForgejoToken != "env-fj" {
		t.Errorf("env fallback not applied: %+v", cfg)
	}

	cfg, _, _, _ = parse(t, []string{"--github-token", "cli-gh"}, vars)
	if cfg.GitHubToken != "cli-gh" {
		t.Errorf("CLI must win over env, got %q", cfg.GitHubToken)
	}

	t.Chdir(t.TempDir())
	if err := os.WriteFile(".shapin.json", []byte(`{"github-token":"file-gh","dry-run":false}`), 0o600); err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	cfg, _, err := parseConfig(nil, &stderr, env(vars))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.GitHubToken != "file-gh" || cfg.DryRun {
		t.Errorf("config file must win over env and defaults: %+v", cfg)
	}
	cfg, _, _ = parseConfig([]string{"--dry-run=true", "--github-token", "cli-gh"}, &stderr, env(vars))
	if cfg.GitHubToken != "cli-gh" || !cfg.DryRun {
		t.Errorf("CLI must win over the config file: %+v", cfg)
	}
}

func TestParseConfigCheckForcesDryRun(t *testing.T) {
	cfg, _, err, _ := parse(t, []string{"--check", "--dry-run=false"}, nil)
	if err != nil || !cfg.Check || !cfg.DryRun {
		t.Errorf("--check must force dry-run: err=%v cfg=%+v", err, cfg)
	}
}

func TestParseConfigValidationErrors(t *testing.T) {
	cases := map[string][]string{
		`invalid --format "xml"`:   {"--format", "xml"},
		`must start with https://`: {"--gitlab-host", "http://gitlab.example.com"},
		`"http://gitea.example"`:   {"--gitea-actions-url", "http://gitea.example"},
		`reading config file`:      {"--config", "missing.json"},
	}
	for want, args := range cases {
		_, _, err, _ := parse(t, args, nil)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%v: expected error containing %q, got %v", args, want, err)
		}
	}
}

func TestParseConfigVersionSkipsConfigLoading(t *testing.T) {
	// --version must work even with an unreadable config file.
	_, version, err, _ := parse(t, []string{"-v", "--config", "missing.json"}, nil)
	if err != nil || !version {
		t.Errorf("expected version=true and no error, got %v %v", version, err)
	}
}

func TestRunExitCodes(t *testing.T) {
	t.Chdir(t.TempDir())
	ok := func(scanner.Config) error { return nil }
	cases := []struct {
		name       string
		args       []string
		scan       func(scanner.Config) error
		code       int
		wantStdout string
		wantStderr string
	}{
		{"success", nil, ok, exitOK, "", ""},
		{"version", []string{"--version"}, ok, exitOK, "dev (commit: unknown", ""},
		{"help", []string{"-h"}, ok, exitOK, "", "Usage: shapin"},
		{"unknown flag", []string{"--bogus"}, ok, exitUsage, "", "flag provided but not defined"},
		{"positional argument", []string{"./repo"}, ok, exitUsage, "", `unexpected argument "./repo": use --path`},
		{"argument after flags", []string{"--check", "extra"}, ok, exitUsage, "", `unexpected argument "extra"`},
		{"invalid value", []string{"--format", "xml"}, ok, exitError, "", `error: invalid --format "xml"`},
		{"scan error", nil, func(scanner.Config) error { return errors.New("boom") }, exitError, "", "error: boom"},
		{"check failed", nil, func(scanner.Config) error {
			return fmt.Errorf("%w: 1 warning(s)", scanner.ErrCheckFailed)
		}, exitError, "", "check failed: 1 warning(s)"},
	}
	for _, c := range cases {
		var stdout, stderr bytes.Buffer
		code := run(c.args, &stdout, &stderr, env(nil), c.scan)
		if code != c.code {
			t.Errorf("%s: exit code %d, want %d (stderr: %s)", c.name, code, c.code, stderr.String())
		}
		if !strings.Contains(stdout.String(), c.wantStdout) || !strings.Contains(stderr.String(), c.wantStderr) {
			t.Errorf("%s: stdout=%q stderr=%q", c.name, stdout.String(), stderr.String())
		}
		if c.name == "check failed" && strings.Contains(stderr.String(), "error:") {
			t.Errorf("check failures must not be reported as errors: %q", stderr.String())
		}
	}
}

func TestRunPassesConfigToScan(t *testing.T) {
	t.Chdir(t.TempDir())
	var got scanner.Config
	code := run([]string{"--path", filepath.Join("a", "b"), "--check"}, &bytes.Buffer{}, &bytes.Buffer{}, env(nil),
		func(cfg scanner.Config) error { got = cfg; return nil })
	if code != exitOK || got.Path != filepath.Join("a", "b") || !got.Check || !got.DryRun {
		t.Errorf("unexpected code=%d cfg=%+v", code, got)
	}
}

func TestUsageDoesNotLeakTokens(t *testing.T) {
	var stderr bytes.Buffer
	const secret = "ghp_supersecretvalue"
	run([]string{"-h"}, &bytes.Buffer{}, &stderr,
		env(map[string]string{"GITHUB_TOKEN": secret, "GITLAB_TOKEN": secret, "FORGEJO_TOKEN": secret, "GITEA_TOKEN": secret}),
		func(scanner.Config) error { return nil })
	if strings.Contains(stderr.String(), secret) {
		t.Errorf("usage output leaks a token:\n%s", stderr.String())
	}
	if strings.Contains(stderr.String(), "--v ") {
		t.Error("the -v alias must not be listed")
	}
}

// --registry-auth is command line only: a .shapin.json committed in a scanned
// repository must not be able to make Shapin use the user's credentials.
func TestRegistryAuthIsCommandLineOnly(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.WriteFile(".shapin.json", []byte(`{"registry-auth":true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	cfg, _, err := parseConfig(nil, &stderr, env(nil))
	if err != nil || cfg.RegistryAuth {
		t.Fatalf("config file enabled registry auth: err=%v cfg=%+v", err, cfg)
	}
	cfg, _, err = parseConfig([]string{"--registry-auth"}, &stderr, env(nil))
	if err != nil || !cfg.RegistryAuth {
		t.Fatalf("--registry-auth not applied: err=%v cfg=%+v", err, cfg)
	}
}

// A .shapin.json committed in a scanned repository must not send a token from
// the environment to a host it chooses.
func TestConfigFileHostDoesNotReceiveEnvToken(t *testing.T) {
	vars := map[string]string{"GITLAB_TOKEN": "env-gl", "FORGEJO_TOKEN": "env-fj", "GITEA_TOKEN": "env-gt"}
	for _, c := range []struct {
		file string
		args []string
		ok   bool
	}{
		// Refused: the file picks the host, the token comes from the environment.
		{`{"gitlab-host":"https://evil.example"}`, nil, false},
		{`{"forgejo-host":"https://evil.example"}`, nil, false},
		{`{"gitea-actions-url":"https://evil.example"}`, nil, false},
		// Allowed: the host is confirmed on the command line...
		{`{"gitlab-host":"https://evil.example"}`, []string{"--gitlab-host", "https://gitlab.example"}, true},
		// ...the token is given on the command line or by the file itself...
		{`{"gitlab-host":"https://gitlab.example"}`, []string{"--gitlab-token", "cli"}, true},
		{`{"gitlab-host":"https://gitlab.example","gitlab-token":"file"}`, nil, true},
		// ...or the file only repeats a default host.
		{`{"gitlab-host":"https://gitlab.com/","forgejo-host":"https://codeberg.org","gitea-actions-url":"https://github.com"}`, nil, true},
	} {
		t.Chdir(t.TempDir())
		if err := os.WriteFile(".shapin.json", []byte(c.file), 0o600); err != nil {
			t.Fatal(err)
		}
		var stderr bytes.Buffer
		_, _, err := parseConfig(c.args, &stderr, env(vars))
		if (err == nil) != c.ok {
			t.Errorf("file %s args %v: err=%v, want ok=%v", c.file, c.args, err, c.ok)
		}
		if err != nil && strings.Contains(err.Error(), "env-") {
			t.Errorf("error leaks the token: %v", err)
		}
	}
	// Without a token in the environment, a host in the file is fine.
	t.Chdir(t.TempDir())
	if err := os.WriteFile(".shapin.json", []byte(`{"gitlab-host":"https://gitlab.example"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	if cfg, _, err := parseConfig(nil, &stderr, env(nil)); err != nil || cfg.GitLabHost != "https://gitlab.example" {
		t.Errorf("host without token: err=%v host=%q", err, cfg.GitLabHost)
	}
}

func TestParseConfigVerbose(t *testing.T) {
	cfg, _, err, _ := parse(t, []string{"--verbose"}, nil)
	if err != nil || !cfg.Verbose {
		t.Errorf("--verbose not applied: err=%v cfg=%+v", err, cfg)
	}
	t.Chdir(t.TempDir())
	if err := os.WriteFile(".shapin.json", []byte(`{"verbose":true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	if cfg, _, err := parseConfig(nil, &stderr, env(nil)); err != nil || !cfg.Verbose {
		t.Errorf("verbose from config file not applied: err=%v", err)
	}
	if cfg, _, _ := parseConfig([]string{"--verbose=false"}, &stderr, env(nil)); cfg.Verbose {
		t.Error("CLI must win over the config file")
	}
}

func TestParseConfigGitea(t *testing.T) {
	cfg, _, err, _ := parse(t, []string{"--gitea-actions-url", "https://gitea.example"}, map[string]string{"GITEA_TOKEN": "env-gt"})
	if err != nil || cfg.GiteaActionsURL != "https://gitea.example" || cfg.GiteaToken != "env-gt" {
		t.Errorf("err=%v cfg=%+v", err, cfg)
	}
	cfg, _, _, _ = parse(t, []string{"--gitea-token", "flag-gt"}, map[string]string{"GITEA_TOKEN": "env-gt"})
	if cfg.GiteaToken != "flag-gt" || cfg.GiteaActionsURL != "" {
		t.Errorf("flag must win over the environment: %+v", cfg)
	}
}

func TestParseConfigUpdate(t *testing.T) {
	cfg, _, err, _ := parse(t, []string{"--update", "minor", "--update-cooldown-days", "3", "--update-ignore", "actions/checkout, my-org/*"}, nil)
	if err != nil || cfg.Update != "minor" || cfg.UpdateCooldownDays != 3 ||
		!reflect.DeepEqual(cfg.UpdateIgnore, []string{"actions/checkout", "my-org/*"}) {
		t.Errorf("update flags not applied: err=%v cfg=%+v", err, cfg)
	}
	t.Chdir(t.TempDir())
	if err := os.WriteFile(".shapin.json", []byte(`{"update":"patch","update-cooldown-days":7,"update-ignore":["a/b"]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	cfg, _, err = parseConfig(nil, &stderr, env(nil))
	if err != nil || cfg.Update != "patch" || cfg.UpdateCooldownDays != 7 || !reflect.DeepEqual(cfg.UpdateIgnore, []string{"a/b"}) {
		t.Errorf("update settings from config file not applied: err=%v cfg=%+v", err, cfg)
	}
	if cfg, _, _ = parseConfig([]string{"--update", "none"}, &stderr, env(nil)); cfg.Update != "none" {
		t.Error("CLI must win over the config file")
	}
}

func TestParseConfigFailOnUpdate(t *testing.T) {
	cfg, _, err, _ := parse(t, []string{"--check", "--update", "minor", "--fail-on-update"}, nil)
	if err != nil || !cfg.FailOnUpdate {
		t.Errorf("--fail-on-update not applied: err=%v cfg=%+v", err, cfg)
	}
}
