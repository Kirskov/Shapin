package providers

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const (
	tfCommitSHA = "1111111111111111111111111111111111111111"
	tfTagObjSHA = "2222222222222222222222222222222222222222"
	tfMainSHA   = "3333333333333333333333333333333333333333"
)

func pktLine(s string) string { return fmt.Sprintf("%04x%s", len(s)+4, s) }

// fakeRefAdvertisement builds an info/refs response with a lightweight tag
// v1.0.0, an annotated tag v2.0.0 (peeled to tfCommitSHA) and branch main.
func fakeRefAdvertisement() string {
	return pktLine("# service=git-upload-pack\n") + "0000" +
		pktLine(tfMainSHA+" HEAD\x00multi_ack symref=HEAD:refs/heads/main\n") +
		pktLine(tfMainSHA+" refs/heads/main\n") +
		pktLine(tfCommitSHA+" refs/tags/v1.0.0\n") +
		pktLine(tfTagObjSHA+" refs/tags/v2.0.0\n") +
		pktLine(tfCommitSHA+" refs/tags/v2.0.0^{}\n") +
		"0000"
}

func newFakeGitServer(t *testing.T, check func(*http.Request)) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if check != nil {
			check(r)
		}
		if !strings.HasSuffix(r.URL.Path, "/info/refs") || r.URL.Query().Get("service") != gitUploadPackService {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/x-git-upload-pack-advertisement")
		fmt.Fprint(w, fakeRefAdvertisement())
	}))
}

func TestParseGitModuleSource(t *testing.T) {
	cases := []struct {
		source, repoURL, ref string
		ok                   bool
	}{
		{"git::https://github.com/org/repo.git?ref=v1.0.0", "https://github.com/org/repo.git", "v1.0.0", true},
		{"git::https://example.com/vpc.git//modules/sub?ref=v1.2.0&depth=1", "https://example.com/vpc.git", "v1.2.0", true},
		{"github.com/org/repo//modules/x?ref=v3", "https://github.com/org/repo.git", "v3", true},
		{"bitbucket.org/org/repo?ref=v1", "https://bitbucket.org/org/repo.git", "v1", true},
		{"git@github.com:org/repo.git?ref=v1", "https://github.com/org/repo.git", "v1", true},
		{"git::ssh://git@gitlab.example.com:2222/grp/sub/proj.git?ref=v1", "https://gitlab.example.com/grp/sub/proj.git", "v1", true},
		{"git::https://git.example.com:8443/org/repo.git?ref=v1", "https://git.example.com:8443/org/repo.git", "v1", true}, // https port kept
		{"git::https://github.com/org/repo.git", "https://github.com/org/repo.git", "", true},
		{"terraform-aws-modules/vpc/aws", "", "", false}, // registry
		{"./modules/vpc", "", "", false},                      // local
		{"https://example.com/vpc-module.zip", "", "", false}, // HTTP archive
	}
	for _, c := range cases {
		got, ok := parseGitModuleSource(c.source)
		if ok != c.ok {
			t.Errorf("%q: ok=%v, want %v", c.source, ok, c.ok)
			continue
		}
		if !ok {
			continue
		}
		if got.repoURL != c.repoURL || got.ref != c.ref {
			t.Errorf("%q: got (%q, %q), want (%q, %q)", c.source, got.repoURL, got.ref, c.repoURL, c.ref)
		}
		if c.ref != "" && c.source[got.refStart:got.refEnd] != c.ref {
			t.Errorf("%q: ref offsets point to %q", c.source, c.source[got.refStart:got.refEnd])
		}
	}
}

func TestParseRefAdvertisement(t *testing.T) {
	refs, err := parseRefAdvertisement(strings.NewReader(fakeRefAdvertisement()))
	if err != nil {
		t.Fatal(err)
	}
	if refs["refs/tags/v1.0.0"] != tfCommitSHA || refs["refs/tags/v2.0.0^{}"] != tfCommitSHA || refs["HEAD"] != tfMainSHA {
		t.Errorf("unexpected refs: %v", refs)
	}
	if _, err := parseRefAdvertisement(strings.NewReader("<html>not git</html>")); err == nil {
		t.Error("expected error for a non-git response")
	}
}

func TestTerraformResolverPinsGitSources(t *testing.T) {
	srv := newFakeGitServer(t, nil)
	defer srv.Close()

	r := NewTerraformResolver("", "", "", "", "")
	r.setClient(&http.Client{Transport: rewriteHostTransport{base: srv.URL}})

	content := `module "a" {
  source = "git::https://example.com/org/a.git?ref=v1.0.0"
}
module "b" {
  source = "github.com/org/b//modules/x?ref=v2.0.0"
}
module "registry" {
  source  = "terraform-aws-modules/vpc/aws"
  version = "5.0.0"
}
module "pinned" {
  source = "git::https://example.com/org/a.git?ref=` + tfCommitSHA + `" # v1.0.0
}
`
	got, warns, err := r.Resolve(content, true, true)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`source = "git::https://example.com/org/a.git?ref=` + tfCommitSHA + `" # v1.0.0`,
		// annotated tag is peeled to the commit, not the tag object
		`source = "github.com/org/b//modules/x?ref=` + tfCommitSHA + `" # v2.0.0`,
		`source  = "terraform-aws-modules/vpc/aws"`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	if strings.Contains(got, tfTagObjSHA) {
		t.Error("annotated tag must be peeled to its commit")
	}
	if strings.Count(got, "# v1.0.0") != 2 {
		t.Errorf("already-pinned source must be left untouched:\n%s", got)
	}
	if len(warns) != 0 {
		t.Errorf("unexpected warnings: %v", warns)
	}

	// Disabled ref pinning leaves the file untouched.
	if out, _, _ := r.Resolve(content, false, true); out != content {
		t.Error("pinActions=false must not modify the file")
	}
}

// Single-line blocks are pinned; commented-out sources are left alone.
func TestTerraformResolverInlineAndComments(t *testing.T) {
	srv := newFakeGitServer(t, nil)
	defer srv.Close()
	r := NewTerraformResolver("", "", "", "", "")
	r.setClient(&http.Client{Transport: rewriteHostTransport{base: srv.URL}})

	content := `module "inline" { source = "git::https://example.com/org/a.git?ref=v1.0.0" }
# source = "git::https://example.com/org/a.git?ref=v1.0.0"
  // source = "git::https://example.com/org/a.git?ref=v1.0.0"
  /* source = "git::https://example.com/org/a.git?ref=v1.0.0" */
  my_source = "git::https://example.com/org/a.git?ref=v1.0.0"
`
	got, _, err := r.Resolve(content, true, false)
	if err != nil {
		t.Fatal(err)
	}
	// A # comment would swallow the closing brace: a block comment is used.
	want := `module "inline" { source = "git::https://example.com/org/a.git?ref=` + tfCommitSHA + `" /* v1.0.0 */ }`
	if !strings.Contains(got, want) {
		t.Errorf("inline module not pinned:\n%s", got)
	}
	if strings.Count(got, tfCommitSHA) != 1 {
		t.Errorf("commented-out or unrelated attributes must not be pinned:\n%s", got)
	}
}

func TestTerraformResolverDriftAndMissingRef(t *testing.T) {
	srv := newFakeGitServer(t, nil)
	defer srv.Close()
	r := NewTerraformResolver("", "", "", "", "")
	r.setClient(&http.Client{Transport: rewriteHostTransport{base: srv.URL}})

	stale := "4444444444444444444444444444444444444444"
	content := `  source = "git::https://example.com/org/a.git?ref=` + stale + `" # v1.0.0
module "b" { source = "git::https://example.com/org/a.git?ref=` + stale + `" /* v2.0.0 */ }
  source = "git::https://example.com/org/a.git?ref=v9.9.9"
`
	got, warns, _ := r.Resolve(content, true, false)
	if got != content {
		t.Errorf("content must be unchanged, got:\n%s", got)
	}
	joined := strings.Join(warns, "\n")
	if strings.Count(joined, "drifted") != 2 {
		t.Errorf("expected drift for both # and /* */ tag comments, got: %v", warns)
	}
	if !strings.Contains(joined, "drifted") || !strings.Contains(joined, `"v9.9.9" not found`) {
		t.Errorf("expected drift and not-found warnings, got: %v", warns)
	}
}

func TestTerraformCredentialsScopedToHost(t *testing.T) {
	r := NewTerraformResolver("gh-secret", "https://gitlab.example.com/", "gl-secret", "", "fj-secret")
	if r.credentials["github.com"].token != "gh-secret" ||
		r.credentials["gitlab.example.com"].token != "gl-secret" ||
		r.credentials["codeberg.org"].token != "fj-secret" {
		t.Errorf("unexpected credentials: %+v", r.credentials)
	}

	var gotAuth string
	srv := newFakeGitServer(t, func(req *http.Request) { gotAuth = req.Header.Get("Authorization") })
	defer srv.Close()
	r.setClient(&http.Client{Transport: rewriteHostTransport{base: srv.URL}})
	if _, err := r.advertisedRefs("https://evil.example/org/repo.git"); err != nil {
		t.Fatal(err)
	}
	if gotAuth != "" {
		t.Errorf("credentials must not be sent to an unrelated host, got %q", gotAuth)
	}
}

func TestTerraformIsMatch(t *testing.T) {
	r := NewTerraformResolver("", "", "", "", "")
	for path, want := range map[string]bool{
		"main.tf":                          true,
		"modules/vpc/main.tf":              true,
		".terraform/modules/x/main.tf":     false,
		"infra/.terraform/modules/main.tf": false,
		"main.tf.json":                     false,
		"terraform.tfvars":                 false,
	} {
		if got := r.IsMatch(path); got != want {
			t.Errorf("IsMatch(%q) = %v, want %v", path, got, want)
		}
	}
}
