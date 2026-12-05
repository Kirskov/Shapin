package providers

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
)

func sha(c byte) string { return strings.Repeat(string(c), 40) }

func mustPolicy(t *testing.T, level string, cooldownDays int, ignore ...string) *UpdatePolicy {
	t.Helper()
	p, err := NewUpdatePolicy(level, cooldownDays, ignore)
	if err != nil || p == nil {
		t.Fatalf("NewUpdatePolicy(%q): %v", level, err)
	}
	return p
}

func TestNewUpdatePolicy(t *testing.T) {
	for _, level := range []string{"", "none"} {
		if p, err := NewUpdatePolicy(level, 0, nil); p != nil || err != nil {
			t.Errorf("%q must disable updates, got %v %v", level, p, err)
		}
	}
	for _, c := range []struct {
		level    string
		cooldown int
		ignore   []string
		want     string
	}{
		{"latest", 0, nil, `invalid update level "latest"`},
		{"minor", -1, nil, "must not be negative"},
		{"minor", 0, []string{"a/["}, "invalid update-ignore pattern"},
	} {
		if _, err := NewUpdatePolicy(c.level, c.cooldown, c.ignore); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%+v: expected %q, got %v", c, c.want, err)
		}
	}
}

func TestPickLevelsAndPrecision(t *testing.T) {
	tags := []remoteTag{
		{name: "v4.1.0", sha: sha('a')}, {name: "v4.1.2", sha: sha('b')}, {name: "v4.2.0", sha: sha('c')},
		{name: "v4.3.1", sha: sha('d')}, {name: "v5.0.0", sha: sha('e')}, {name: "v5.1.0-rc1", sha: sha('f')},
		{name: "v6.0.0-beta", sha: sha('f')}, {name: "4.9.9", sha: sha('f')}, // no "v": other series
		{name: "v4", sha: sha('1')}, {name: "v5", sha: sha('2')},
		{name: "v4.2", sha: sha('3')}, {name: "v4.4", sha: sha('4')}, {name: "v5.0", sha: sha('5')},
		{name: "v4.9.0", sha: "not-a-sha"}, // invalid SHA: never proposed
		{name: "release-2024", sha: sha('9')},
	}
	cases := []struct {
		level, current, want string // want "" = no update
	}{
		{"patch", "v4.1.0", "v4.1.2"},
		{"minor", "v4.1.0", "v4.3.1"},
		{"major", "v4.1.0", "v5.0.0"},
		{"major", "v5.0.0", ""}, // pre-releases ignored
		{"patch", "v4", ""},     // a major-only tag has no patch level
		{"minor", "v4", ""},
		{"major", "v4", "v5"}, // precision kept: never v5.0.0
		{"minor", "v4.2", "v4.4"},
		{"patch", "v4.2", ""},
		{"major", "v4.2", "v5.0"},
		{"major", "main", ""}, // not a version
		{"major", "v4.3.1-rc1", ""},
	}
	for _, c := range cases {
		got, ok, err := mustPolicy(t, c.level, 0).pick(c.current, tags, nil)
		if err != nil {
			t.Fatalf("%+v: %v", c, err)
		}
		if (c.want == "") == ok || ok && got.name != c.want {
			t.Errorf("%s from %s: got %q (ok=%v), want %q", c.level, c.current, got.name, ok, c.want)
		}
	}
}

func TestPickCooldown(t *testing.T) {
	now := time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)
	tags := []remoteTag{
		{name: "v1.0.1", sha: sha('a'), date: now.AddDate(0, 0, -30)},
		{name: "v1.0.2", sha: sha('b'), date: now.AddDate(0, 0, -5)},
		{name: "v1.0.3", sha: sha('c')}, // date unknown: looked up
	}
	p := mustPolicy(t, "patch", 7)
	p.now = func() time.Time { return now }

	var lookups []string
	dateOf := func(t remoteTag) (time.Time, error) {
		lookups = append(lookups, t.name)
		return now.AddDate(0, 0, -1), nil // published yesterday
	}
	got, ok, err := p.pick("v1.0.0", tags, dateOf)
	if err != nil || !ok || got.name != "v1.0.1" {
		t.Errorf("got %q ok=%v err=%v, want v1.0.1 (v1.0.3 and v1.0.2 are too recent)", got.name, ok, err)
	}
	if len(lookups) != 1 || lookups[0] != "v1.0.3" {
		t.Errorf("date lookups = %v, want only v1.0.3", lookups)
	}

	// All newer tags too recent: no update, no error.
	if _, ok, err := p.pick("v1.0.1", tags, dateOf); ok || err != nil {
		t.Errorf("expected no update, got ok=%v err=%v", ok, err)
	}
	// A source without dates cannot honour the cooldown.
	if _, ok, err := p.pick("v1.0.0", tags[2:], nil); ok || err != errNoCommitDates {
		t.Errorf("expected errNoCommitDates, got ok=%v err=%v", ok, err)
	}
	// Without a cooldown, no date is needed.
	if got, ok, _ := mustPolicy(t, "patch", 0).pick("v1.0.0", tags, nil); !ok || got.name != "v1.0.3" {
		t.Errorf("got %q, want v1.0.3", got.name)
	}
}

func TestUpdateIgnore(t *testing.T) {
	p := mustPolicy(t, "major", 0, "actions/checkout", "my-org/*")
	for name, want := range map[string]bool{
		"actions/checkout": true, "my-org/deploy": true, "actions/setup-go": false, "my-org/a/b": false,
	} {
		if got := p.ignored(name); got != want {
			t.Errorf("ignored(%q) = %v, want %v", name, got, want)
		}
	}
}

// fakeTagAPI serves GitHub-, GitLab- and Forgejo-style tag listings and
// GitHub commit dates.
func fakeTagAPI(t *testing.T, tags []remoteTag) *hostMux {
	t.Helper()
	page := func(r *http.Request, size int) []remoteTag {
		var p int
		fmt.Sscan(r.URL.Query().Get("page"), &p)
		if p < 1 {
			return nil // not a listing (e.g. a single-tag lookup by drift detection)
		}
		start := (p - 1) * size
		if start >= len(tags) {
			return nil
		}
		return tags[start:min(start+size, len(tags))]
	}
	write := func(w http.ResponseWriter, v any) { json.NewEncoder(w).Encode(v) }
	return &hostMux{handlers: map[string]http.HandlerFunc{
		"api.github.com": func(w http.ResponseWriter, r *http.Request) {
			switch {
			case strings.HasSuffix(r.URL.Path, "/tags"):
				var out []map[string]any
				for _, tg := range page(r, 100) {
					out = append(out, map[string]any{"name": tg.name, "commit": map[string]string{"sha": tg.sha}})
				}
				write(w, out)
			case strings.Contains(r.URL.Path, "/commits/"):
				for _, tg := range tags {
					if strings.HasSuffix(r.URL.Path, "/"+tg.sha) {
						write(w, map[string]any{"commit": map[string]any{"committer": map[string]any{"date": tg.date}}})
						return
					}
				}
				w.WriteHeader(http.StatusNotFound)
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		},
		"gitlab.com": func(w http.ResponseWriter, r *http.Request) {
			var out []map[string]any
			for _, tg := range page(r, 100) {
				out = append(out, map[string]any{"name": tg.name, "commit": map[string]any{"id": tg.sha, "committed_date": tg.date}})
			}
			write(w, out)
		},
		"codeberg.org": func(w http.ResponseWriter, r *http.Request) {
			var out []map[string]any
			for _, tg := range page(r, 50) {
				out = append(out, map[string]any{"name": tg.name, "commit": map[string]any{"sha": tg.sha, "created": tg.date}})
			}
			write(w, out)
		},
	}}
}

func TestGitHubUpdate(t *testing.T) {
	var tags []remoteTag
	for i := range 150 { // two pages
		tags = append(tags, remoteTag{name: fmt.Sprintf("v4.%d.0", i), sha: fmt.Sprintf("%040x", i+1)})
	}
	tags = append(tags, remoteTag{name: "v5.0.0", sha: sha('e')})
	mux := fakeTagAPI(t, tags)
	r := NewGitHubResolverWithClient("", &http.Client{Transport: mux})

	content := "      - uses: actions/checkout@" + fmt.Sprintf("%040x", 1) + " # v4.0.0\n" +
		"      - uses: github/codeql-action/init@" + fmt.Sprintf("%040x", 1) + " # v4.0.0\n" +
		"      - uses: my-org/tool@" + fmt.Sprintf("%040x", 1) + " # v4.0.0\n"

	r.UseUpdatePolicy(mustPolicy(t, "minor", 0, "my-org/*"))
	got, warns, err := r.Resolve(content, true, false)
	if err != nil {
		t.Fatal(err)
	}
	newest := fmt.Sprintf("%040x", 150) + " # v4.149.0"
	want := "      - uses: actions/checkout@" + newest + "\n" +
		"      - uses: github/codeql-action/init@" + newest + "\n" +
		"      - uses: my-org/tool@" + fmt.Sprintf("%040x", 1) + " # v4.0.0\n" // ignored
	if got != want {
		t.Errorf("got:\n%s\nwant:\n%s\nwarns: %v", got, want, warns)
	}

	r.UseUpdatePolicy(mustPolicy(t, "major", 0))
	if got, _, _ := r.Resolve(content, true, false); !strings.Contains(got, "actions/checkout@"+sha('e')+" # v5.0.0") {
		t.Errorf("major update not applied:\n%s", got)
	}

	// Disabled by default and with --pin-refs=false.
	r.UseUpdatePolicy(nil)
	if got, _, _ := r.Resolve(content, true, false); got != content {
		t.Error("updates must be disabled without a policy")
	}
}

func TestGitHubUpdateCooldownUsesCommitDates(t *testing.T) {
	now := time.Now()
	mux := fakeTagAPI(t, []remoteTag{
		{name: "v1.0.0", sha: sha('a'), date: now.AddDate(0, 0, -100)},
		{name: "v1.1.0", sha: sha('b'), date: now.AddDate(0, 0, -10)},
		{name: "v1.2.0", sha: sha('c'), date: now.AddDate(0, 0, -1)},
	})
	r := NewGitHubResolverWithClient("", &http.Client{Transport: mux})
	r.UseUpdatePolicy(mustPolicy(t, "minor", 7))
	got, _, _ := r.Resolve("  - uses: a/b@"+sha('a')+" # v1.0.0\n", true, false)
	if got != "  - uses: a/b@"+sha('b')+" # v1.1.0\n" {
		t.Errorf("cooldown not applied:\n%s", got)
	}
}

func TestGitLabAndForgejoUpdate(t *testing.T) {
	now := time.Now()
	mux := fakeTagAPI(t, []remoteTag{
		{name: "1.0.0", sha: sha('a'), date: now.AddDate(0, 0, -100)},
		{name: "1.0.5", sha: sha('b'), date: now.AddDate(0, 0, -50)},
		{name: "1.1.0", sha: sha('c'), date: now.AddDate(0, 0, -1)},
	})

	gl := NewGitLabResolver("https://gitlab.com", "", nil)
	gl.client = &http.Client{Transport: mux}
	gl.UseUpdatePolicy(mustPolicy(t, "minor", 7))
	got, _, err := gl.Resolve("  - component: gitlab.com/group/proj/comp@"+sha('a')+" # 1.0.0\n", true, false)
	if err != nil || got != "  - component: gitlab.com/group/proj/comp@"+sha('b')+" # 1.0.5\n" {
		t.Errorf("GitLab: err=%v\n%s", err, got)
	}
	// $CI_SERVER_FQDN stands for --gitlab-host and is kept.
	got, _, err = gl.Resolve("  - component: $CI_SERVER_FQDN/group/proj/comp@"+sha('a')+" # 1.0.0\n", true, false)
	if err != nil || got != "  - component: $CI_SERVER_FQDN/group/proj/comp@"+sha('b')+" # 1.0.5\n" {
		t.Errorf("GitLab $CI_SERVER_FQDN: err=%v\n%s", err, got)
	}

	fj := NewForgejoResolver("https://codeberg.org", "")
	fj.client = &http.Client{Transport: mux}
	fj.UseUpdatePolicy(mustPolicy(t, "minor", 0))
	got, _, err = fj.Resolve("  - uses: org/act@"+sha('a')+" # 1.0.0\n", true, false)
	if err != nil || got != "  - uses: org/act@"+sha('c')+" # 1.1.0\n" {
		t.Errorf("Forgejo: err=%v\n%s", err, got)
	}
}

func TestTerraformUpdate(t *testing.T) {
	ad := pktLine("# service=git-upload-pack\n") + "0000" +
		pktLine(sha('a')+" refs/tags/v1.0.0\x00multi_ack\n") +
		pktLine(sha('b')+" refs/tags/v1.2.0\n") + // annotated: peeled below
		pktLine(sha('c')+" refs/tags/v1.2.0^{}\n") +
		pktLine(sha('d')+" refs/tags/v2.0.0\n") +
		"0000"
	mux := &hostMux{handlers: map[string]http.HandlerFunc{
		"example.com": func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, ad) },
	}}
	r := NewTerraformResolver("", "", "", "", "")
	r.setClient(&http.Client{Transport: mux})

	content := `module "a" {
  source = "git::https://example.com/org/a.git?ref=` + sha('a') + `" # v1.0.0
}
module "b" { source = "git::https://example.com/org/a.git//sub?ref=` + sha('a') + `" /* v1.0.0 */ }
`
	r.UseUpdatePolicy(mustPolicy(t, "minor", 0))
	got, warns, err := r.Resolve(content, true, false)
	if err != nil {
		t.Fatal(err)
	}
	want := `module "a" {
  source = "git::https://example.com/org/a.git?ref=` + sha('c') + `" # v1.2.0
}
module "b" { source = "git::https://example.com/org/a.git//sub?ref=` + sha('c') + `" /* v1.2.0 */ }
`
	if got != want {
		t.Errorf("got:\n%s\nwant:\n%s\nwarns: %v", got, want, warns)
	}

	// The Git protocol has no commit dates: a cooldown cannot be honoured.
	r.UseUpdatePolicy(mustPolicy(t, "minor", 3))
	got, warns, _ = r.Resolve(content, true, false)
	if got != content || len(warns) == 0 || !strings.Contains(warns[0], "cooldown cannot be checked") {
		t.Errorf("expected no update and a warning, got warns=%v\n%s", warns, got)
	}

	r.UseUpdatePolicy(mustPolicy(t, "minor", 0, "example.com/org/a"))
	if got, _, _ := r.Resolve(content, true, false); got != content {
		t.Error("update-ignore not applied to Terraform modules")
	}
}
