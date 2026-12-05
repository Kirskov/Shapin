package providers

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestGiteaIsMatch(t *testing.T) {
	gitea := NewGiteaResolver("", "", "")
	github := NewGitHubResolver("")
	for _, c := range []struct {
		path          string
		gitea, github bool
	}{
		{".gitea/workflows/ci.yml", true, false},
		{".gitea/workflows/sub/deploy.yaml", true, false},
		{".gitea/actions/setup/action.yml", true, false},
		{"sub/.gitea/actions/setup/action.yaml", true, false},
		{".gitea/workflows/README.md", false, false},
		{".github/workflows/ci.yml", false, true},
		{".github/actions/setup/action.yml", false, true},
		{"action.yml", false, true},
	} {
		if got := gitea.IsMatch(c.path); got != c.gitea {
			t.Errorf("Gitea IsMatch(%q) = %v, want %v", c.path, got, c.gitea)
		}
		if got := github.IsMatch(c.path); got != c.github {
			t.Errorf("GitHub IsMatch(%q) = %v, want %v", c.path, got, c.github)
		}
	}
	if gitea.Name() != "Gitea Actions" {
		t.Errorf("Name = %q", gitea.Name())
	}
}

// giteaRefsAPI serves a tag ref in the GitHub format (an object) on
// api.github.com and in the Gitea/Forgejo format (an array) elsewhere.
func giteaRefsAPI(sha string) *hostMux {
	github := func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ref": "refs/tags/v4", "object": map[string]string{"sha": sha, "type": "commit"},
		})
	}
	gitea := func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/git/refs/tags/v4") {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode([]map[string]any{
			{"ref": "refs/tags/v4", "object": map[string]string{"sha": sha, "type": "commit"}},
		})
	}
	notFound := func(w http.ResponseWriter, r *http.Request) { http.NotFound(w, r) }
	return &hostMux{handlers: map[string]http.HandlerFunc{
		"api.github.com":   github,
		"gitea.example":    gitea,
		"code.forgejo.org": notFound,
	}}
}

func TestGiteaResolvesOnGitHubByDefault(t *testing.T) {
	sha := strings.Repeat("a", 40)
	mux := giteaRefsAPI(sha)
	r := NewGiteaResolver("", "gitea-secret", "gh-token").(*githubResolver)
	r.client = &http.Client{Transport: mux}

	out, _, err := r.Resolve("    - uses: actions/checkout@v4\n", true, false)
	if err != nil || out != "    - uses: actions/checkout@"+sha+" # v4\n" {
		t.Fatalf("err=%v out=%q", err, out)
	}
	for _, s := range mux.seen {
		if strings.Contains(s, "gitea-secret") {
			t.Errorf("Gitea token sent to GitHub: %s", s)
		}
	}
	if !strings.Contains(strings.Join(mux.seen, "\n"), "api.github.com Bearer gh-token") {
		t.Errorf("GitHub token not used: %v", mux.seen)
	}
}

func TestGiteaSelfHostedActions(t *testing.T) {
	sha := strings.Repeat("b", 40)
	mux := giteaRefsAPI(sha)
	r := NewGiteaResolver("https://gitea.example", "gitea-secret", "gh-token").(*forgejoResolver)
	r.client = &http.Client{Transport: mux}

	out, _, err := r.Resolve("    - uses: actions/checkout@v4\n", true, false)
	if err != nil || out != "    - uses: actions/checkout@"+sha+" # v4\n" {
		t.Fatalf("err=%v out=%q", err, out)
	}
	for _, s := range mux.seen {
		host, authz, _ := strings.Cut(s, " ")
		if host != "gitea.example" && authz != "" {
			t.Errorf("credentials sent to %s: %s", host, authz)
		}
		if strings.Contains(s, "gh-token") {
			t.Errorf("GitHub token sent to a Gitea instance: %s", s)
		}
	}

	// No code.forgejo.org fallback: the runner only downloads from the instance.
	mux.seen = nil
	if _, _, err := r.Resolve("    - uses: other/action@v4.0.0\n", true, false); err == nil {
		t.Error("expected an error for a ref missing on the instance")
	}
	if mux.contacted("code.forgejo.org") {
		t.Error("fell back to code.forgejo.org")
	}
}

func TestIsGitHubURL(t *testing.T) {
	for u, want := range map[string]bool{
		"": true, "https://github.com": true, "https://GitHub.com/": true,
		"https://gitea.example": false, "https://github.com.evil.example": false,
	} {
		if got := isGitHubURL(u); got != want {
			t.Errorf("isGitHubURL(%q) = %v, want %v", u, got, want)
		}
	}
}

// Updates on a self-hosted Gitea instance list tags on that instance only,
// like pinning: no code.forgejo.org fallback.
func TestGiteaSelfHostedUpdateNoFallback(t *testing.T) {
	mux := giteaRefsAPI(strings.Repeat("b", 40))
	r := NewGiteaResolver("https://gitea.example", "", "").(*forgejoResolver)
	r.client = &http.Client{Transport: mux}
	r.UseUpdatePolicy(mustPolicy(t, UpdateMajor, 0))

	in := "    - uses: actions/checkout@" + strings.Repeat("a", 40) + " # v4.0.0\n"
	out, warns, _ := r.Resolve(in, true, false)
	if out != in || len(warns) == 0 {
		t.Errorf("expected no update and a listing warning, got warns=%v\n%s", warns, out)
	}
	if mux.contacted("code.forgejo.org") {
		t.Error("tag listing fell back to code.forgejo.org")
	}
}
