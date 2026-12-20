package providers

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"sort"
	"strings"
	"testing"
)

type rewriteHostTransport struct{ base string }

func (tr rewriteHostTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	req = req.Clone(req.Context())
	req.URL.Scheme = "http"
	req.URL.Host = strings.TrimPrefix(tr.base, "http://")
	return http.DefaultTransport.RoundTrip(req)
}

func rewriteHost(base string) http.RoundTripper { return rewriteHostTransport{base: base} }

const (
	ghWorkflowCI         = ".github/workflows/ci.yml"
	ghWorkflowSkip       = ".github/workflows/skip.yml"
	ghWorkflowDir        = "/.github/workflows"
	ciYML                = "/ci.yml"
	checkoutV4Line       = "      - uses: actions/checkout@v4\n"
	testFakeSHA          = "aabbccdd11223344556677889900aabbccdd1100"
	gitlabCom            = "https://gitlab.com"
	gitlabCIYML          = ".gitlab-ci.yml"
	manifestsPath        = "/manifests/"
	dockerDigestHeader   = "Docker-Content-Digest"
	wantDigestInOutput   = "expected digest in output, got:\n%s"
	wantTagAsComment     = "expected original tag as comment, got:\n%s"
	wantContentUnchanged = "expected content unchanged when pinImages=false, got:\n%s"
	wantSHAInOutput      = "expected SHA in output, got:\n%s"
	gitRefsTagsPath      = "/git/refs/tags/"
	commitsPath          = "/commits/"
	trivyVersion         = "0.69.3"
	wantTrivyTagComment  = "# " + trivyVersion
	imageTerraform       = "hashicorp/terraform"
	imageTrivy           = "aquasec/trivy"
)

// ── isSHA ────────────────────────────────────────────────────────────────────

func TestIsSHA(t *testing.T) {
	cases := []struct {
		input string
		want  bool
	}{
		{"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", true},                                // 40 hex chars
		{"0000000000000000000000000000000000000000", true},                                // all zeros
		{"sha256:6ca13d52ca70c883e0f0bb101e425a89e8624de51db2d2392593af6a84118090", true}, // docker digest
		{"v4", false},     // tag
		{"main", false},   // branch
		{"abc123", false}, // short sha
		{"", false},
	}
	for _, c := range cases {
		if got := isSHA(c.input); got != c.want {
			t.Errorf("isSHA(%q) = %v, want %v", c.input, got, c.want)
		}
	}
}

// ── isGitHubWorkflow ─────────────────────────────────────────────────────────

func TestIsGitHubWorkflow(t *testing.T) {
	p := NewGitHubResolver("")
	cases := []struct {
		path string
		want bool
	}{
		{ghWorkflowCI, true},
		{".github/workflows/release.yaml", true},
		{".github/workflows/sub/deploy.yml", true},
		{".github/ci.yml", false},
		{"workflows/ci.yml", false},
		{gitlabCIYML, false},
		{"src/main.go", false},
		// action metadata files (composite actions)
		{"action.yml", true},
		{"action.yaml", true},
		{".github/actions/setup/action.yml", true},
		{"init/action.yml", true},
		{".forgejo/actions/setup/action.yml", false},
		{"sub/.forgejo/actions/x/action.yaml", false},
		{"my-action.yml", false},
		{"action.json", false},
	}
	for _, c := range cases {
		if got := p.IsMatch(c.path); got != c.want {
			t.Errorf("GitHub IsMatch(%q) = %v, want %v", c.path, got, c.want)
		}
	}
}

// ── isGitLabCI ───────────────────────────────────────────────────────────────

func TestIsGitLabCI(t *testing.T) {
	p := NewGitLabResolver(gitlabCom, "", nil)
	cases := []struct {
		path string
		want bool
	}{
		// root-level files
		{gitlabCIYML, true},
		{".gitlab-ci.yaml", true},
		{".gitlab-ci-build.yml", true},
		{".gitlab/ci.yml", true},
		{".gitlab/templates/deploy.yaml", true},
		// monorepo: project subdirectory
		{"my-service/.gitlab-ci.yml", true},
		{"my-service/.gitlab-ci.yaml", true},
		{"my-service/.gitlab-ci-build.yml", true},
		{"my-service/.gitlab/logic.yml", true},
		{"my-service/.gitlab/templates/deploy.yaml", true},
		// non-matches
		{ghWorkflowCI, false},
		{"src/gitlab.yml", false},
		{"ci.yml", false},
	}
	for _, c := range cases {
		if got := p.IsMatch(c.path); got != c.want {
			t.Errorf("GitLab IsMatch(%q) = %v, want %v", c.path, got, c.want)
		}
	}
}

// ── GitLab image:tag variable pinning (TAG keys) ─────────────────────────────

func TestGitLabPinsImageTagVariable(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, manifestsPath) {
			w.Header().Set(dockerDigestHeader, "sha256:03f7c8d6d134e39b967b1bae3841ade947aac8cc94a74f747d98d11199875a32")
			w.WriteHeader(http.StatusOK)
			return
		}
		json.NewEncoder(w).Encode(map[string]string{"token": "fake"})
	}))
	defer srv.Close()

	p := NewGitLabResolver(gitlabCom, "", nil)
	p.docker.client = &http.Client{Transport: rewriteHost(srv.URL)}

	content := "variables:\n  TRIVY_TAG: aquasec/trivy:0.69.3\n"
	got, _, err := p.Resolve(content, false, true)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got, "sha256:03f7c8d6d134e39b967b1bae3841ade947aac8cc94a74f747d98d11199875a32") {
		t.Errorf(wantDigestInOutput, got)
	}
	if !strings.Contains(got, "# aquasec/trivy:0.69.3") {
		t.Errorf("expected comment to include image name and tag, got:\n%s", got)
	}
}

func TestGitLabSkipsImageTagVariableLatest(t *testing.T) {
	p := NewGitLabResolver(gitlabCom, "", nil)
	content := "variables:\n  SCANNER_TAG: aquasec/trivy:latest\n"
	got, _, err := p.Resolve(content, false, true)
	if err != nil {
		t.Fatal(err)
	}
	if got != content {
		t.Errorf("expected 'latest' TAG variable to be skipped, got:\n%s", got)
	}
}

func TestGitLabSkipsImageTagVariableAlreadyPinned(t *testing.T) {
	p := NewGitLabResolver(gitlabCom, "", nil)
	content := "variables:\n  SCANNER_TAG: aquasec/trivy@sha256:abc123\n"
	got, _, err := p.Resolve(content, false, true)
	if err != nil {
		t.Fatal(err)
	}
	if got != content {
		t.Errorf("expected already-pinned TAG variable to be skipped, got:\n%s", got)
	}
}

func TestGitLabDoesNotPinNonTagKey(t *testing.T) {
	p := NewGitLabResolver(gitlabCom, "", nil)
	// Key does not contain TAG — must not be touched even if value looks like image:tag
	content := "variables:\n  SCANNER_IMAGE: aquasec/trivy:0.69.3\n"
	got, _, err := p.Resolve(content, false, true)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(got, "sha256:") {
		t.Errorf("expected non-TAG key to be left untouched, got:\n%s", got)
	}
}

// ── GitLab version input pinning ─────────────────────────────────────────────

func TestGitLabPinsBuiltinVersionInput(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, manifestsPath) {
			w.Header().Set(dockerDigestHeader, "sha256:92a329f30f2c654d9a15977a8b5ad28522e807e26da2749fcbc2ffe852159cde")
			w.WriteHeader(http.StatusOK)
			return
		}
		json.NewEncoder(w).Encode(map[string]string{"token": "fake"})
	}))
	defer srv.Close()

	p := NewGitLabResolver(gitlabCom, "", nil)
	p.docker.client = &http.Client{Transport: rewriteHost(srv.URL)}

	content := "      TF_VERSION: \"1.14.8\"\n"
	got, _, err := p.Resolve(content, false, true)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got, "TF_DIGEST") {
		t.Errorf("expected key renamed to TF_DIGEST, got:\n%s", got)
	}
	if !strings.Contains(got, "sha256:92a329f30f2c654d9a15977a8b5ad28522e807e26da2749fcbc2ffe852159cde") {
		t.Errorf(wantDigestInOutput, got)
	}
	if !strings.Contains(got, "# hashicorp/terraform:1.14.8") {
		t.Errorf(wantTagAsComment, got)
	}
}

func TestGitLabPinsUserMappingOverridesBuiltin(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, manifestsPath) {
			w.Header().Set(dockerDigestHeader, "sha256:1d14809c0c1b25d53af6281c48272a7492efcc6c43f981ecae1e563474e2e579")
			w.WriteHeader(http.StatusOK)
			return
		}
		json.NewEncoder(w).Encode(map[string]string{"token": "fake"})
	}))
	defer srv.Close()

	p := NewGitLabResolver(gitlabCom, "", map[string]string{"TF": "myregistry.example.com/terraform"})
	p.docker.client = &http.Client{Transport: rewriteHost(srv.URL)}

	content := "      TF_VERSION: \"1.14.8\"\n"
	got, _, err := p.Resolve(content, false, true)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got, "sha256:1d14809c0c1b25d53af6281c48272a7492efcc6c43f981ecae1e563474e2e579") {
		t.Errorf(wantDigestInOutput, got)
	}
}

func TestGitLabSkipsVersionInputWithDollarSign(t *testing.T) {
	p := NewGitLabResolver(gitlabCom, "", nil)
	content := "      TF_VERSION: \"$SOME_VAR\"\n"
	got, _, err := p.Resolve(content, false, true)
	if err != nil {
		t.Fatal(err)
	}
	if got != content {
		t.Errorf("expected CI variable interpolation to be skipped, got:\n%s", got)
	}
}

func TestGitLabSkipsVersionInputAlreadyDigest(t *testing.T) {
	p := NewGitLabResolver(gitlabCom, "", nil)
	content := "      TF_VERSION: \"sha256:abc123\"\n"
	got, _, err := p.Resolve(content, false, true)
	if err != nil {
		t.Fatal(err)
	}
	if got != content {
		t.Errorf("expected already-digested value to be skipped, got:\n%s", got)
	}
}

func TestGitLabRepinsDigestKeyWithBareVersion(t *testing.T) {
	// TF_DIGEST: "1.14.8" (bare version, not yet a digest) should be re-pinned
	// to TF_DIGEST: "sha256:... # 1.14.8" — this is the upgrade workflow.
	p := NewGitLabResolver(gitlabCom, "", nil)
	// Fake Docker Hub: the test must not depend on the network.
	p.docker.client = &http.Client{Transport: &hostMux{handlers: map[string]http.HandlerFunc{
		"auth.docker.io": func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`{"token":"t"}`))
		},
		"registry-1.docker.io": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set(dockerContentDigest, imageDigest("1.14.8"))
		},
	}}}
	content := "  TF_DIGEST: \"1.14.8\"\n"
	got, _, err := p.Resolve(content, false, true)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got, "sha256:") {
		t.Errorf("expected TF_DIGEST bare version to be pinned, got:\n%s", got)
	}
	if !strings.Contains(got, "# hashicorp/terraform:1.14.8") {
		t.Errorf("expected original version in comment, got:\n%s", got)
	}
	if !strings.Contains(got, "TF_DIGEST:") {
		t.Errorf("expected key to remain TF_DIGEST, got:\n%s", got)
	}
}

func TestLookupStem(t *testing.T) {
	p := NewGitLabResolver(gitlabCom, "", nil)
	cases := []struct {
		stem string
		want string // "" means no match expected
	}{
		{"NODE", "node"},
		{"NODE_IMAGE", "node"},  // intermediate segment stripped
		{"NODE_RUNNER", "node"}, // any unknown suffix stripped
		{"TF", imageTerraform},
		{"TF_IMAGE", imageTerraform},
		{"TRIVY", imageTrivy},
		{"TRIVY_IMAGE", imageTrivy},
		{"FAKESTEM", ""},       // unknown stem, no match
		{"FAKESTEM_IMAGE", ""}, // unknown even after stripping
		{"FAKESTEM_IMAGE_DIGEST", ""},
	}
	for _, c := range cases {
		got := p.lookupStem(c.stem)
		if got != c.want {
			t.Errorf("lookupStem(%q) = %q, want %q", c.stem, got, c.want)
		}
	}
}

func TestGitLabPinsVersionInputWithIntermediateSuffix(t *testing.T) {
	// NODE_IMAGE_DIGEST: "24.14.1-alpine3.23" should be pinned even though
	// the stem is NODE_IMAGE, not NODE — lookupStem must strip _IMAGE to find NODE.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, manifestsPath) {
			w.Header().Set(dockerDigestHeader, "sha256:83bffe7e79c1acd450869a06efdffe35ccbe80fe9fe125ccb3ff5cd1b3f6fa98")
			w.WriteHeader(http.StatusOK)
			return
		}
		json.NewEncoder(w).Encode(map[string]string{"token": "fake"})
	}))
	defer srv.Close()

	p := NewGitLabResolver(gitlabCom, "", nil)
	p.docker.client = &http.Client{Transport: rewriteHost(srv.URL)}

	content := "      NODE_IMAGE_DIGEST: \"24.14.1-alpine3.23\"\n"
	got, _, err := p.Resolve(content, false, true)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got, "sha256:83bffe7e79c1acd450869a06efdffe35ccbe80fe9fe125ccb3ff5cd1b3f6fa98") {
		t.Errorf(wantDigestInOutput, got)
	}
	if !strings.Contains(got, "# node:24.14.1-alpine3.23") {
		t.Errorf(wantTagAsComment, got)
	}
}

func TestGitLabMixedPinnedAndUnpinnedInputs(t *testing.T) {
	// Regression test: when some inputs are already pinned (sha256:...) and one
	// is not (NODE_IMAGE_DIGEST: bare version), shapin must pin the unpinned one
	// and not report "everything already pinned".
	digests := map[string]string{
		"node": "sha256:4021d4c7f071ad727b22d012fcaca1fe7adf3b8ce4107819c6457de5354f7800",
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, manifestsPath) {
			w.Header().Set(dockerDigestHeader, digestForPath(r.URL.Path, digests))
			w.WriteHeader(http.StatusOK)
			return
		}
		json.NewEncoder(w).Encode(map[string]string{"token": "fake"})
	}))
	defer srv.Close()

	p := NewGitLabResolver(gitlabCom, "", nil)
	p.docker.client = &http.Client{Transport: rewriteHost(srv.URL)}

	content := `include:
  - component: $SPLIT_GLOBAL_COMPONENT_ROOT/node-catalogue/node-lambda-base@2.2.5
    inputs:
      TF_IMAGE_DIGEST: 'sha256:6bbb82d575aa7bd4f0a2c6e3a0838ab9590426c08a71d7a2783643f01004d356' # 1.13.5
      TRIVY_IMAGE_DIGEST: "sha256:bcc376de8d77cfe086a917230e818dc9f8528e3c852f7b1aff648949b6258d1c" # 0.69.3
      NODE_IMAGE_DIGEST: 24.14.1-alpine3.23
`
	got, _, err := p.Resolve(content, false, true)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got, "sha256:4021d4c7f071ad727b22d012fcaca1fe7adf3b8ce4107819c6457de5354f7800") {
		t.Errorf("expected NODE_IMAGE_DIGEST to be pinned, got:\n%s", got)
	}
	if !strings.Contains(got, "# node:24.14.1-alpine3.23") {
		t.Errorf(wantTagAsComment, got)
	}
	// Already-pinned inputs must be left untouched
	if !strings.Contains(got, "sha256:6bbb82d575aa7bd4f0a2c6e3a0838ab9590426c08a71d7a2783643f01004d356") {
		t.Errorf("expected TF_IMAGE_DIGEST to remain unchanged, got:\n%s", got)
	}
}

func TestGitLabPinsGlobalImage(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, manifestsPath) {
			w.Header().Set(dockerDigestHeader, "sha256:2c1ed0f538659c08c6c4a880083fcc4db5b7429eea68e07bd39a1a2692933280")
			w.WriteHeader(http.StatusOK)
			return
		}
		json.NewEncoder(w).Encode(map[string]string{"token": "fake"})
	}))
	defer srv.Close()

	p := NewGitLabResolver(gitlabCom, "", nil)
	p.docker.client = &http.Client{Transport: rewriteHost(srv.URL)}

	content := "image: golang:1.24\n\njob:\n  script:\n    - go build\n"
	got, _, err := p.Resolve(content, false, true)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got, "sha256:2c1ed0f538659c08c6c4a880083fcc4db5b7429eea68e07bd39a1a2692933280") {
		t.Errorf(wantDigestInOutput, got)
	}
	if !strings.Contains(got, "# golang:1.24") {
		t.Errorf(wantTagAsComment, got)
	}
}

func TestGitLabPinsDefaultBlockImage(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, manifestsPath) {
			w.Header().Set(dockerDigestHeader, "sha256:d627f280be45b616c95f3962fdbe9ddc0fa9080b78862f06ddcd213957e0ec84")
			w.WriteHeader(http.StatusOK)
			return
		}
		json.NewEncoder(w).Encode(map[string]string{"token": "fake"})
	}))
	defer srv.Close()

	p := NewGitLabResolver(gitlabCom, "", nil)
	p.docker.client = &http.Client{Transport: rewriteHost(srv.URL)}

	content := "default:\n  image: golang:1.24\n\njob:\n  script:\n    - go build\n"
	got, _, err := p.Resolve(content, false, true)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got, "sha256:d627f280be45b616c95f3962fdbe9ddc0fa9080b78862f06ddcd213957e0ec84") {
		t.Errorf(wantDigestInOutput, got)
	}
	if !strings.Contains(got, "# golang:1.24") {
		t.Errorf(wantTagAsComment, got)
	}
}

func TestGitLabPinsDefaultBlockServices(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, manifestsPath) {
			w.Header().Set(dockerDigestHeader, "sha256:86b852cd9114b0fd0b1ac6465f943bac856ee69e139da87770c2b6fb7166979c")
			w.WriteHeader(http.StatusOK)
			return
		}
		json.NewEncoder(w).Encode(map[string]string{"token": "fake"})
	}))
	defer srv.Close()

	p := NewGitLabResolver(gitlabCom, "", nil)
	p.docker.client = &http.Client{Transport: rewriteHost(srv.URL)}

	content := "default:\n  image: golang:1.24\n  services:\n    - postgres:15\n"
	got, _, err := p.Resolve(content, false, true)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(got, "sha256:86b852cd9114b0fd0b1ac6465f943bac856ee69e139da87770c2b6fb7166979c") != 2 {
		t.Errorf("expected both image and service to be pinned, got:\n%s", got)
	}
	if !strings.Contains(got, "# golang:1.24") {
		t.Errorf("expected image comment, got:\n%s", got)
	}
	if !strings.Contains(got, "# postgres:15") {
		t.Errorf("expected service comment, got:\n%s", got)
	}
}

func TestGitLabPinsTriggerInputs(t *testing.T) {
	// trigger: inputs: TF_VERSION and TRIVY_TAG must be pinned just like top-level inputs.
	digests := map[string]string{
		imageTerraform: "sha256:488ffdae2c862f23559e325d399368a16eeb3f50b9ec9f888b78c0f63189a6fb",
		imageTrivy:     "sha256:f2e97ed28b11792366cd1a9247c56cbdfa96e941d9208f84fe51f6e28b5c88f3",
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, manifestsPath) {
			w.Header().Set(dockerDigestHeader, digestForPath(r.URL.Path, digests))
			w.WriteHeader(http.StatusOK)
			return
		}
		json.NewEncoder(w).Encode(map[string]string{"token": "fake"})
	}))
	defer srv.Close()

	p := NewGitLabResolver(gitlabCom, "", nil)
	p.docker.client = &http.Client{Transport: rewriteHost(srv.URL)}

	content := `deploy:
  trigger:
    project: my-group/my-project
    inputs:
      TF_VERSION: "1.14.8"
      TRIVY_TAG: aquasec/trivy:0.69.3
`
	got, _, err := p.Resolve(content, false, true)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got, "sha256:488ffdae2c862f23559e325d399368a16eeb3f50b9ec9f888b78c0f63189a6fb") {
		t.Errorf("expected TF_VERSION to be pinned via trigger inputs, got:\n%s", got)
	}
	if !strings.Contains(got, "# hashicorp/terraform:1.14.8") {
		t.Errorf("expected terraform comment in trigger inputs, got:\n%s", got)
	}
	if !strings.Contains(got, "sha256:f2e97ed28b11792366cd1a9247c56cbdfa96e941d9208f84fe51f6e28b5c88f3") {
		t.Errorf("expected TRIVY_TAG to be pinned via trigger inputs, got:\n%s", got)
	}
	if !strings.Contains(got, "# aquasec/trivy:0.69.3") {
		t.Errorf("expected trivy comment in trigger inputs, got:\n%s", got)
	}
}

func TestGitLabPinsMultiDocumentFile(t *testing.T) {
	// Files with a --- separator (spec: preamble + pipeline body) must have
	// inputs in the second document pinned, not just the first.
	digests := map[string]string{
		"amazon/aws-cli":      "sha256:3ed9b0d29576c5448fb6996747bd86c13b70aff915706a2796298c1f3bee5f08",
		"hashicorp/terraform": "sha256:488ffdae2c862f23559e325d399368a16eeb3f50b9ec9f888b78c0f63189a6fb",
		"aquasec/trivy":       "sha256:f2e97ed28b11792366cd1a9247c56cbdfa96e941d9208f84fe51f6e28b5c88f3",
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, manifestsPath) {
			w.Header().Set(dockerDigestHeader, digestForPath(r.URL.Path, digests))
			w.WriteHeader(http.StatusOK)
			return
		}
		json.NewEncoder(w).Encode(map[string]string{"token": "fake"})
	}))
	defer srv.Close()

	p := NewGitLabResolver(gitlabCom, "", nil)
	p.docker.client = &http.Client{Transport: rewriteHost(srv.URL)}

	content := `spec:
  inputs:
    AWS_CLI_IMAGE_DIGEST:
      default: 2.34.28
      description: "SHA256 digest of amazon/aws-cli"
    TF_IMAGE_DIGEST:
      default: "1.14.8"
      description: "SHA256 digest of hashicorp/terraform"
---
include:
  - component: $ROOT/trivy-catalogue/trivy-complete-workflow@2.3.0
    inputs:
      TRIVY_IMAGE_DIGEST: '0.69.3'
  - component: $ROOT/aws-catalogue/aws-authentication@2.1.1
    inputs:
      AWS_CLI_IMAGE_DIGEST: $[[ inputs.AWS_CLI_IMAGE_DIGEST ]]
`
	got, _, err := p.Resolve(content, false, true)
	if err != nil {
		t.Fatal(err)
	}
	// spec: inputs: defaults in doc 1 must be pinned with updated descriptions
	if !strings.Contains(got, "sha256:3ed9b0d29576c5448fb6996747bd86c13b70aff915706a2796298c1f3bee5f08") {
		t.Errorf("expected AWS_CLI_IMAGE_DIGEST default to be pinned, got:\n%s", got)
	}
	if !strings.Contains(got, `"SHA256 digest of amazon/aws-cli:2.34.28"`) {
		t.Errorf("expected aws-cli description to be updated, got:\n%s", got)
	}
	if !strings.Contains(got, "sha256:488ffdae2c862f23559e325d399368a16eeb3f50b9ec9f888b78c0f63189a6fb") {
		t.Errorf("expected TF_IMAGE_DIGEST default to be pinned, got:\n%s", got)
	}
	if !strings.Contains(got, `"SHA256 digest of hashicorp/terraform:1.14.8"`) {
		t.Errorf("expected terraform description to be updated, got:\n%s", got)
	}
	// inputs: in doc 2 must also be pinned (uses inline comment, not description:)
	if !strings.Contains(got, "sha256:f2e97ed28b11792366cd1a9247c56cbdfa96e941d9208f84fe51f6e28b5c88f3") {
		t.Errorf("expected TRIVY_IMAGE_DIGEST in second document to be pinned, got:\n%s", got)
	}
	if !strings.Contains(got, "# aquasec/trivy:0.69.3") {
		t.Errorf("expected trivy version comment, got:\n%s", got)
	}
	// $[[ ]] reference must remain untouched
	if !strings.Contains(got, "$[[ inputs.AWS_CLI_IMAGE_DIGEST ]]") {
		t.Errorf("expected component input reference to remain unchanged, got:\n%s", got)
	}
}

func TestGitLabPinsSpecInputsDefaultVersion(t *testing.T) {
	// spec: inputs: with nested {default: version, description: ...} must be pinned.
	digests := map[string]string{
		"amazon/aws-cli":      "sha256:3ed9b0d29576c5448fb6996747bd86c13b70aff915706a2796298c1f3bee5f08",
		"hashicorp/terraform": "sha256:488ffdae2c862f23559e325d399368a16eeb3f50b9ec9f888b78c0f63189a6fb",
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, manifestsPath) {
			w.Header().Set(dockerDigestHeader, digestForPath(r.URL.Path, digests))
			w.WriteHeader(http.StatusOK)
			return
		}
		json.NewEncoder(w).Encode(map[string]string{"token": "fake"})
	}))
	defer srv.Close()

	p := NewGitLabResolver(gitlabCom, "", nil)
	p.docker.client = &http.Client{Transport: rewriteHost(srv.URL)}

	content := `spec:
  inputs:
    AWS_CLI_IMAGE_DIGEST:
      default: 2.34.28
      description: "SHA256 digest of amazon/aws-cli"
    TF_IMAGE_DIGEST:
      default: "1.14.8"
      description: "SHA256 digest of hashicorp/terraform"
include:
  - component: $ROOT/aws-catalogue/aws-authentication@2.1.1
    inputs:
      AWS_CLI_IMAGE_DIGEST: $[[ inputs.AWS_CLI_IMAGE_DIGEST ]]
`
	got, _, err := p.Resolve(content, false, true)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got, "sha256:3ed9b0d29576c5448fb6996747bd86c13b70aff915706a2796298c1f3bee5f08") {
		t.Errorf("expected AWS_CLI_IMAGE_DIGEST default to be pinned, got:\n%s", got)
	}
	if !strings.Contains(got, `"SHA256 digest of amazon/aws-cli:2.34.28"`) {
		t.Errorf("expected aws-cli description to be updated, got:\n%s", got)
	}
	if !strings.Contains(got, "sha256:488ffdae2c862f23559e325d399368a16eeb3f50b9ec9f888b78c0f63189a6fb") {
		t.Errorf("expected TF_IMAGE_DIGEST default to be pinned, got:\n%s", got)
	}
	if !strings.Contains(got, `"SHA256 digest of hashicorp/terraform:1.14.8"`) {
		t.Errorf("expected terraform description to be updated, got:\n%s", got)
	}
	// No inline comment on the default: line.
	if strings.Contains(got, "# amazon/aws-cli:2.34.28") {
		t.Errorf("expected no inline comment on default: line, got:\n%s", got)
	}
	// The $[[ inputs.AWS_CLI_IMAGE_DIGEST ]] reference must not be modified.
	if !strings.Contains(got, "$[[ inputs.AWS_CLI_IMAGE_DIGEST ]]") {
		t.Errorf("expected component input reference to remain unchanged, got:\n%s", got)
	}
}

func TestExtractStem(t *testing.T) {
	cases := []struct {
		key  string
		want string
	}{
		// suffix form
		{"TF_VERSION", "TF"},
		{"TF_TAG", "TF"},
		{"TF_DIGEST", "TF"},
		{"NODE_VERSION", "NODE"},
		{"tf_version", "TF"}, // case-insensitive
		// prefix form
		{"VERSION_TF", "TF"},
		{"TAG_TF", "TF"},
		{"DIGEST_NODE", "NODE"},
		// no marker
		{"NOTSUFFIX", ""},
		{"VERSION", ""}, // marker only, no stem
		{"TAG", ""},
	}
	for _, c := range cases {
		if got := extractStem(c.key); got != c.want {
			t.Errorf("extractStem(%q) = %q, want %q", c.key, got, c.want)
		}
	}
}

func digestForPath(path string, digests map[string]string) string {
	for image, digest := range digests {
		if strings.Contains(path, image) {
			return digest
		}
	}
	return "sha256:ae94d0c86de1d5723f5e8d39a1aaefdfdc9899f2d93b84156837154b4658e151"
}

func TestToDigestKey(t *testing.T) {
	cases := []struct {
		key  string
		want string
	}{
		{"TF_VERSION", "TF_DIGEST"},
		{"TF_TAG", "TF_DIGEST"},
		{"TF_DIGEST", "TF_DIGEST"}, // already DIGEST, unchanged
		{"NODE_VERSION", "NODE_DIGEST"},
		{"VERSION_TF", "DIGEST_TF"},
		{"TAG_NODE", "DIGEST_NODE"},
		{"NOMARKER", "NOMARKER"}, // no marker, unchanged
	}
	for _, c := range cases {
		if got := toDigestKey(c.key); got != c.want {
			t.Errorf("toDigestKey(%q) = %q, want %q", c.key, got, c.want)
		}
	}
}

func TestGitLabRealWorldComponentInputs(t *testing.T) {
	// Each image gets a distinct digest so we can assert each one was resolved.
	digests := map[string]string{
		imageTerraform: "sha256:54ceca12c74a2b7f62f012547527f35a13163787fd63d9e93797cc0666c0506d",
		imageTrivy:     "sha256:03f7c8d6d134e39b967b1bae3841ade947aac8cc94a74f747d98d11199875a32",
		"node":         "sha256:2650fecf78a475964f7cb65abe6975f84ab521aad40a8ab42765d57671903cb6",
		"alpine":       "sha256:38b61217eff497e8c3d6447af618795cf7e69e1e04d164b0e36a79f51940b2ea",
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, manifestsPath) {
			w.Header().Set(dockerDigestHeader, digestForPath(r.URL.Path, digests))
			w.WriteHeader(http.StatusOK)
			return
		}
		json.NewEncoder(w).Encode(map[string]string{"token": "fake"})
	}))
	defer srv.Close()

	p := NewGitLabResolver(gitlabCom, "", nil)
	p.docker.client = &http.Client{Transport: rewriteHost(srv.URL)}

	content := `variables:
  DEPLOY_ENV:
    description: 'Deploy on the environment'
    value: 'dev'
    options:
      - 'dev'
      - 'int'
      - 'uat'
      - 'stg'
      - 'prd'
  INFRA_DIR: ./infra/
  WORKING_DIR: .
  PACKAGE_JSON_DIR: ./lambdas/
  IS_PACKAGE_BUILD_NEEDED: 'false'

include:
  - component: $SPLIT_GLOBAL_COMPONENT_ROOT/node-catalogue/node-lambda-base@2.1.4
    inputs:
      TFSTATE_KEY_PATH: 'lambdas-ingestions-stepfunction'
      SCAN_PREFIX: 'lambdas'
      TF_VERSION: '1.13.5'
      TRIVY_VERSION: "0.69.1"
      NODE_VERSION: '24.13.0'
      ALPINE_VERSION: '3.23'
`
	got, _, err := p.Resolve(content, false, true)
	if err != nil {
		t.Fatal(err)
	}

	// Version inputs must be renamed to DIGEST and pinned.
	pinned := []struct{ digestKey, comment string }{
		{"TF_DIGEST", "# hashicorp/terraform:1.13.5"},
		{"TRIVY_DIGEST", "# aquasec/trivy:0.69.1"},
		{"NODE_DIGEST", "# node:24.13.0"},
		{"ALPINE_DIGEST", "# alpine:3.23"},
	}
	for _, c := range pinned {
		if !strings.Contains(got, c.digestKey+":") {
			t.Errorf("expected key %s in output, got:\n%s", c.digestKey, got)
		}
		if !strings.Contains(got, c.comment) {
			t.Errorf("expected comment %s in output, got:\n%s", c.comment, got)
		}
	}
	// Original _VERSION keys must be gone.
	for _, key := range []string{"TF_VERSION", "TRIVY_VERSION", "NODE_VERSION", "ALPINE_VERSION"} {
		if strings.Contains(got, key+":") {
			t.Errorf("expected %s to be renamed, still present in output:\n%s", key, got)
		}
	}

	// Non-version keys must be unchanged.
	unchanged := []string{
		"DEPLOY_ENV:",
		"INFRA_DIR: ./infra/",
		"WORKING_DIR: .",
		"IS_PACKAGE_BUILD_NEEDED: 'false'",
		"TFSTATE_KEY_PATH: 'lambdas-ingestions-stepfunction'",
		"SCAN_PREFIX: 'lambdas'",
		"component: $SPLIT_GLOBAL_COMPONENT_ROOT/node-catalogue/node-lambda-base@2.1.4",
	}
	for _, s := range unchanged {
		if !strings.Contains(got, s) {
			t.Errorf("expected %q to be unchanged in output, got:\n%s", s, got)
		}
	}
}

// ── CircleCI ──────────────────────────────────────────────────────────────────

func TestIsCircleCI(t *testing.T) {
	p := NewCircleCIResolver()
	cases := []struct {
		path string
		want bool
	}{
		{circleciConfigs[0], true},
		{".circleci/config.yaml", true},
		{".circleci/other.yml", false},
		{ghWorkflowCI, false},
		{"config.yml", false},
	}
	for _, c := range cases {
		if got := p.IsMatch(c.path); got != c.want {
			t.Errorf("CircleCI IsMatch(%q) = %v, want %v", c.path, got, c.want)
		}
	}
}

func TestCircleCIPinsImages(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, manifestsPath) {
			w.Header().Set(dockerDigestHeader, "sha256:ec31308297cdb0a2d9b85a4a8cf04cdee9a270f1257a4bbb5ad70540278a84ed")
			w.WriteHeader(http.StatusOK)
			return
		}
		json.NewEncoder(w).Encode(map[string]string{"token": "fake"})
	}))
	defer srv.Close()

	p := NewCircleCIResolver()
	p.setClient(&http.Client{Transport: rewriteHost(srv.URL)})

	content := "      image: myregistry.example.com/myimage:1.0.0\n"
	got, _, err := p.Resolve(content, false, true)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got, "sha256:ec31308297cdb0a2d9b85a4a8cf04cdee9a270f1257a4bbb5ad70540278a84ed") {
		t.Errorf(wantDigestInOutput, got)
	}
	if !strings.Contains(got, "# myregistry.example.com/myimage:1.0.0") {
		t.Errorf(wantTagAsComment, got)
	}
}

func TestCircleCISkipsWhenPinImagesFalse(t *testing.T) {
	p := NewCircleCIResolver()
	content := "      image: myregistry.example.com/myimage:1.0.0\n"
	got, _, err := p.Resolve(content, false, false)
	if err != nil {
		t.Fatal(err)
	}
	if got != content {
		t.Errorf(wantContentUnchanged, got)
	}
}

// ── Forgejo Actions ───────────────────────────────────────────────────────────

func TestIsForgejoActions(t *testing.T) {
	p := NewForgejoResolver("", "")
	cases := []struct {
		path string
		want bool
	}{
		{".forgejo/workflows/ci.yml", true},
		{".forgejo/workflows/release.yaml", true},
		{".forgejo/workflows/sub/deploy.yml", true},
		{".forgejo/ci.yml", false},
		{ghWorkflowCI, false},
		{gitlabCIYML, false},
	}
	for _, c := range cases {
		if got := p.IsMatch(c.path); got != c.want {
			t.Errorf("Forgejo IsMatch(%q) = %v, want %v", c.path, got, c.want)
		}
	}
}

func newFakeForgejoServer(tagSHAs map[string]string) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// GET /api/v1/repos/owner/repo/git/refs/tags/v1
		if strings.Contains(r.URL.Path, gitRefsTagsPath) {
			parts := strings.Split(r.URL.Path, gitRefsTagsPath)
			tag := parts[1]
			// Mimic Gitea/Forgejo: return every ref whose name starts with
			// the requested one, longest first, so callers must pick the
			// exact match rather than refs[0].
			var refs []map[string]any
			for name, sha := range tagSHAs {
				if strings.HasPrefix(name, tag) {
					refs = append(refs, map[string]any{
						"ref":    "refs/tags/" + name,
						"object": map[string]string{"sha": sha, "type": "commit"},
					})
				}
			}
			if len(refs) == 0 {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			sort.Slice(refs, func(i, j int) bool {
				return len(refs[i]["ref"].(string)) > len(refs[j]["ref"].(string))
			})
			json.NewEncoder(w).Encode(refs)
			return
		}
		// GET /api/v1/repos/owner/repo/commits/ref (branch fallback)
		if strings.Contains(r.URL.Path, commitsPath) {
			parts := strings.Split(r.URL.Path, commitsPath)
			ref := parts[1]
			sha, ok := tagSHAs[ref]
			if !ok {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			json.NewEncoder(w).Encode(map[string]string{"sha": sha})
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
}

func TestForgejoResolverPinsActions(t *testing.T) {
	srv := newFakeForgejoServer(map[string]string{"v1": testFakeSHA})
	defer srv.Close()

	r := NewForgejoResolver(srv.URL, "")
	content := "      - uses: actions/checkout@v1\n"
	got, _, err := r.Resolve(content, true, false)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got, testFakeSHA) {
		t.Errorf(wantSHAInOutput, got)
	}
	if !strings.Contains(got, "# v1") {
		t.Errorf(wantTagAsComment, got)
	}
}

func TestForgejoResolverPicksExactTag(t *testing.T) {
	otherSHA := strings.Repeat("b", 40)
	srv := newFakeForgejoServer(map[string]string{"v1": testFakeSHA, "v1.2.3": otherSHA})
	defer srv.Close()

	r := NewForgejoResolver(srv.URL, "")
	got, _, err := r.Resolve("      - uses: actions/checkout@v1\n", true, false)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got, testFakeSHA) || strings.Contains(got, otherSHA) {
		t.Errorf("expected exact tag v1 SHA, got:\n%s", got)
	}
}

func TestForgejoTokenNotSentToFallbackHost(t *testing.T) {
	r := NewForgejoResolver("https://git.example.com/", "secret")
	if r.host != "https://git.example.com" {
		t.Errorf("host not normalised: %q", r.host)
	}
	req, _ := http.NewRequest("GET", forgejoActionsHost+"/api/v1/x", nil)
	r.authorize(req, forgejoActionsHost)
	if req.Header.Get("Authorization") != "" {
		t.Error("token must not be sent to the code.forgejo.org fallback")
	}
	r.authorize(req, r.host)
	if req.Header.Get("Authorization") == "" {
		t.Error("token should be sent to the configured host")
	}
}

func TestForgejoResolverSkipsAlreadyPinned(t *testing.T) {
	srv := newFakeForgejoServer(map[string]string{"v1": testFakeSHA})
	defer srv.Close()

	r := NewForgejoResolver(srv.URL, "")
	content := fmt.Sprintf("      - uses: actions/checkout@%s # v1\n", testFakeSHA)
	got, _, err := r.Resolve(content, true, false)
	if err != nil {
		t.Fatal(err)
	}
	if got != content {
		t.Errorf("expected content unchanged, got:\n%s", got)
	}
}

// ── Bitbucket Pipelines ───────────────────────────────────────────────────────

func TestIsBitbucketPipelines(t *testing.T) {
	p := NewBitbucketResolver()
	cases := []struct {
		path string
		want bool
	}{
		{"bitbucket-pipelines.yml", true},
		{"bitbucket-pipelines.yaml", true},
		{"bitbucket-pipelines-other.yml", false},
		{ghWorkflowCI, false},
		{gitlabCIYML, false},
	}
	for _, c := range cases {
		if got := p.IsMatch(c.path); got != c.want {
			t.Errorf("Bitbucket IsMatch(%q) = %v, want %v", c.path, got, c.want)
		}
	}
}

func TestBitbucketPipelinesPinsImages(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, manifestsPath) {
			w.Header().Set(dockerDigestHeader, "sha256:b4b663a33ebc392f064d03f937c16de0760e3f630211e02dd159277a5329213c")
			w.WriteHeader(http.StatusOK)
			return
		}
		json.NewEncoder(w).Encode(map[string]string{"token": "fake"})
	}))
	defer srv.Close()

	p := NewBitbucketResolver()
	p.setClient(&http.Client{Transport: rewriteHost(srv.URL)})

	content := "      image: myregistry.example.com/myimage:3.0.0\n"
	got, _, err := p.Resolve(content, false, true)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got, "sha256:b4b663a33ebc392f064d03f937c16de0760e3f630211e02dd159277a5329213c") {
		t.Errorf(wantDigestInOutput, got)
	}
	if !strings.Contains(got, "# myregistry.example.com/myimage:3.0.0") {
		t.Errorf(wantTagAsComment, got)
	}
}

func TestBitbucketPipelinesSkipsWhenPinImagesFalse(t *testing.T) {
	p := NewBitbucketResolver()
	content := "      image: myregistry.example.com/myimage:3.0.0\n"
	got, _, err := p.Resolve(content, false, false)
	if err != nil {
		t.Fatal(err)
	}
	if got != content {
		t.Errorf(wantContentUnchanged, got)
	}
}

// ── splitRegistryAndRepo ─────────────────────────────────────────────────────

func TestSplitRegistryAndRepo(t *testing.T) {
	cases := []struct {
		image    string
		wantHost string
		wantRepo string
	}{
		{"maildev/maildev", "registry-1.docker.io", "maildev/maildev"},
		{"nginx", "registry-1.docker.io", "library/nginx"},
		{"registry.gitlab.com/group/image", "registry.gitlab.com", "group/image"},
		{"ghcr.io/owner/repo", "ghcr.io", "owner/repo"},
		{"quay.io/prometheus/golang-builder", "quay.io", "prometheus/golang-builder"},
		// Docker Hub aliases: the API is only served on registry-1.docker.io.
		{"docker.io/library/alpine", "registry-1.docker.io", "library/alpine"},
		{"docker.io/alpine", "registry-1.docker.io", "library/alpine"},
		{"index.docker.io/team/app", "registry-1.docker.io", "team/app"},
		{"registry-1.docker.io/library/node", "registry-1.docker.io", "library/node"},
	}
	for _, c := range cases {
		host, repo := splitRegistryAndRepo(c.image)
		if host != c.wantHost || repo != c.wantRepo {
			t.Errorf("splitRegistryAndRepo(%q) = (%q, %q), want (%q, %q)",
				c.image, host, repo, c.wantHost, c.wantRepo)
		}
	}
}

// ── githubResolver.resolve ───────────────────────────────────────────────────

func newFakeGitHubServer(tagSHAs map[string]string) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// GET /repos/owner/repo/git/refs/tags/v1
		if strings.Contains(r.URL.Path, gitRefsTagsPath) {
			parts := strings.Split(r.URL.Path, gitRefsTagsPath)
			tag := parts[1]
			sha, ok := tagSHAs[tag]
			if !ok {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			json.NewEncoder(w).Encode(map[string]any{
				"object": map[string]string{"sha": sha, "type": "commit"},
			})
			return
		}
		// GET /repos/owner/repo/commits/ref (branch fallback)
		if strings.Contains(r.URL.Path, commitsPath) {
			parts := strings.Split(r.URL.Path, commitsPath)
			ref := parts[1]
			sha, ok := tagSHAs[ref]
			if !ok {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			json.NewEncoder(w).Encode(map[string]string{"sha": sha})
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
}

func TestGitHubResolverPinsActions(t *testing.T) {
	fakeSHA := testFakeSHA
	srv := newFakeGitHubServer(map[string]string{"v4": fakeSHA})
	defer srv.Close()

	r := NewGitHubResolver("")
	// Point the resolver at our fake server
	r.client = &http.Client{
		Transport: rewriteHost(srv.URL),
	}

	content := checkoutV4Line
	got, _, err := r.Resolve(content, true, false)
	if err != nil {
		t.Fatal(err)
	}

	wantContains := fmt.Sprintf("actions/checkout@%s # v4", fakeSHA)
	if !strings.Contains(got, wantContains) {
		t.Errorf("expected %q in output, got:\n%s", wantContains, got)
	}
}

func TestGitHubResolverSkipsAlreadyPinned(t *testing.T) {
	// Fake server returns the same SHA — no drift, content must be unchanged.
	srv := newFakeGitHubServer(map[string]string{"v4": testFakeSHA})
	defer srv.Close()

	r := NewGitHubResolverWithClient("", &http.Client{Transport: rewriteHost(srv.URL)})
	content := fmt.Sprintf("      - uses: actions/checkout@%s # v4\n", testFakeSHA)

	got, _, err := r.Resolve(content, true, false)
	if err != nil {
		t.Fatal(err)
	}
	if got != content {
		t.Errorf("expected content to be unchanged, got:\n%s", got)
	}
}

func TestGitHubResolverPinImages(t *testing.T) {
	// Docker resolver needs a fake registry — skip API calls by providing a
	// server that returns a digest header.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, manifestsPath) {
			w.Header().Set(dockerDigestHeader, "sha256:2baf1f40105d9501fe319a8ec463fdf4325a2a5df445adf3f572f626253678c9")
			w.WriteHeader(http.StatusOK)
			return
		}
		// Auth token endpoint
		json.NewEncoder(w).Encode(map[string]string{"token": "fake"})
	}))
	defer srv.Close()

	r := NewGitHubResolver("")
	r.docker.client = &http.Client{Transport: rewriteHost(srv.URL)}

	content := "        image: myregistry.example.com/myimage:1.2.3\n"
	got, _, err := r.Resolve(content, false, true)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got, "sha256:2baf1f40105d9501fe319a8ec463fdf4325a2a5df445adf3f572f626253678c9") {
		t.Errorf(wantDigestInOutput, got)
	}
	if !strings.Contains(got, "# myregistry.example.com/myimage:1.2.3") {
		t.Errorf(wantTagAsComment, got)
	}
}

func TestGitLabPinsImageWithDependencyProxyPrefix(t *testing.T) {
	// Regression test: when an image uses a dependency proxy variable prefix
	// (e.g. image: ${CI_DEPENDENCY_PROXY_GROUP_IMAGE_PREFIX}/alpine:3.20),
	// the pinned output must preserve the proxy prefix — it must not be stripped.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, manifestsPath) {
			w.Header().Set(dockerDigestHeader, "sha256:88f7b4f805e5d8ca7c93e4edbb3674f6d836f7973790c0ae217343831475e534")
			w.WriteHeader(http.StatusOK)
			return
		}
		json.NewEncoder(w).Encode(map[string]string{"token": "fake"})
	}))
	defer srv.Close()

	p := NewGitLabResolver(gitlabCom, "", nil)
	p.docker.client = &http.Client{Transport: rewriteHost(srv.URL)}

	cases := []struct {
		name    string
		content string
		want    string
	}{
		{
			name:    "brace syntax group prefix",
			content: "  image: ${CI_DEPENDENCY_PROXY_GROUP_IMAGE_PREFIX}/alpine:3.20\n",
			want:    "${CI_DEPENDENCY_PROXY_GROUP_IMAGE_PREFIX}/alpine@sha256:88f7b4f805e5d8ca7c93e4edbb3674f6d836f7973790c0ae217343831475e534",
		},
		{
			name:    "bare dollar syntax",
			content: "  image: $CI_DEPENDENCY_PROXY_GROUP_IMAGE_PREFIX/alpine:3.20\n",
			want:    "$CI_DEPENDENCY_PROXY_GROUP_IMAGE_PREFIX/alpine@sha256:88f7b4f805e5d8ca7c93e4edbb3674f6d836f7973790c0ae217343831475e534",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, _, err := p.Resolve(c.content, false, true)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(got, c.want) {
				t.Errorf("expected proxy prefix preserved in output, want substring %q, got:\n%s", c.want, got)
			}
			if !strings.Contains(got, "# alpine:3.20") {
				t.Errorf(wantTagAsComment, got)
			}
		})
	}
}

// ── GitLab extended image syntax (image: {name: ...}) ────────────────────────

func TestGitLabPinsImageNameSubkey(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, manifestsPath) {
			w.Header().Set(dockerDigestHeader, "sha256:59c1dfe710023574a2736949b5e10dc3644112edc03ef0980aad7b93b5d3c7ed")
			w.WriteHeader(http.StatusOK)
			return
		}
		json.NewEncoder(w).Encode(map[string]string{"token": "fake"})
	}))
	defer srv.Close()

	p := NewGitLabResolver(gitlabCom, "", nil)
	p.docker.client = &http.Client{Transport: rewriteHost(srv.URL)}

	content := "image:\n  name: myregistry.example.com/myimage:1.0.0\n"
	got, _, err := p.Resolve(content, false, true)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got, "sha256:59c1dfe710023574a2736949b5e10dc3644112edc03ef0980aad7b93b5d3c7ed") {
		t.Errorf(wantDigestInOutput, got)
	}
	if !strings.Contains(got, "# myregistry.example.com/myimage:1.0.0") {
		t.Errorf(wantTagAsComment, got)
	}
}

func TestGitLabPinsImageNameSubkeyWithEntrypoint(t *testing.T) {
	// Extended image syntax with entrypoint — name: must be pinned, entrypoint untouched.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, manifestsPath) {
			w.Header().Set(dockerDigestHeader, "sha256:f0b4bc5c43999c2ad1e05895438ad8a27ed9fdb22a53b4a064a693d02aa4fc68")
			w.WriteHeader(http.StatusOK)
			return
		}
		json.NewEncoder(w).Encode(map[string]string{"token": "fake"})
	}))
	defer srv.Close()

	p := NewGitLabResolver(gitlabCom, "", nil)
	p.docker.client = &http.Client{Transport: rewriteHost(srv.URL)}

	content := "image:\n  name: myregistry.example.com/myimage:2.3.4\n  entrypoint: [\"/bin/sh\", \"-c\"]\n"
	got, _, err := p.Resolve(content, false, true)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got, "sha256:f0b4bc5c43999c2ad1e05895438ad8a27ed9fdb22a53b4a064a693d02aa4fc68") {
		t.Errorf(wantDigestInOutput, got)
	}
	if !strings.Contains(got, "# myregistry.example.com/myimage:2.3.4") {
		t.Errorf(wantTagAsComment, got)
	}
	if !strings.Contains(got, "entrypoint: [\"/bin/sh\", \"-c\"]") {
		t.Errorf("expected entrypoint to be preserved, got:\n%s", got)
	}
}

func TestGitLabSkipsImageNameSubkeyLatest(t *testing.T) {
	p := NewGitLabResolver(gitlabCom, "", nil)
	content := "image:\n  name: myregistry.example.com/myimage:latest\n"
	got, _, err := p.Resolve(content, false, true)
	if err != nil {
		t.Fatal(err)
	}
	if got != content {
		t.Errorf("expected 'latest' in name: to be skipped, got:\n%s", got)
	}
}

func TestGitLabSkipsImageNameSubkeyAlreadyPinned(t *testing.T) {
	p := NewGitLabResolver(gitlabCom, "", nil)
	content := "image:\n  name: myregistry.example.com/myimage@sha256:abc123\n"
	got, _, err := p.Resolve(content, false, true)
	if err != nil {
		t.Fatal(err)
	}
	if got != content {
		t.Errorf("expected already-pinned name: to be skipped, got:\n%s", got)
	}
}

// ── GitLab services: block ───────────────────────────────────────────────────

func TestGitLabPinsServiceBareItem(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, manifestsPath) {
			w.Header().Set(dockerDigestHeader, "sha256:bed15a97347c5da9c30ce9af42def163052f0a3c7f1d169b3daeb6c943d96b49")
			w.WriteHeader(http.StatusOK)
			return
		}
		json.NewEncoder(w).Encode(map[string]string{"token": "fake"})
	}))
	defer srv.Close()

	p := NewGitLabResolver(gitlabCom, "", nil)
	p.docker.client = &http.Client{Transport: rewriteHost(srv.URL)}

	content := "services:\n  - postgres:15\n"
	got, _, err := p.Resolve(content, false, true)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got, "sha256:bed15a97347c5da9c30ce9af42def163052f0a3c7f1d169b3daeb6c943d96b49") {
		t.Errorf(wantDigestInOutput, got)
	}
	if !strings.Contains(got, "# postgres:15") {
		t.Errorf(wantTagAsComment, got)
	}
}

func TestGitLabPinsServiceNameSubkey(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, manifestsPath) {
			w.Header().Set(dockerDigestHeader, "sha256:1b050d6863d30b6a74808fd02277127c138811613d82e944c34f39d62988f234")
			w.WriteHeader(http.StatusOK)
			return
		}
		json.NewEncoder(w).Encode(map[string]string{"token": "fake"})
	}))
	defer srv.Close()

	p := NewGitLabResolver(gitlabCom, "", nil)
	p.docker.client = &http.Client{Transport: rewriteHost(srv.URL)}

	content := "services:\n  - name: redis:7\n    alias: cache\n"
	got, _, err := p.Resolve(content, false, true)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got, "sha256:1b050d6863d30b6a74808fd02277127c138811613d82e944c34f39d62988f234") {
		t.Errorf(wantDigestInOutput, got)
	}
	if !strings.Contains(got, "# redis:7") {
		t.Errorf(wantTagAsComment, got)
	}
}

func TestGitLabSkipsServiceBareItemLatest(t *testing.T) {
	p := NewGitLabResolver(gitlabCom, "", nil)
	content := "services:\n  - postgres:latest\n"
	got, _, err := p.Resolve(content, false, true)
	if err != nil {
		t.Fatal(err)
	}
	if got != content {
		t.Errorf("expected 'latest' service item to be skipped, got:\n%s", got)
	}
}

func TestGitLabSkipsServiceBareItemAlreadyPinned(t *testing.T) {
	p := NewGitLabResolver(gitlabCom, "", nil)
	content := "services:\n  - postgres@sha256:abc123\n"
	got, _, err := p.Resolve(content, false, true)
	if err != nil {
		t.Fatal(err)
	}
	if got != content {
		t.Errorf("expected already-pinned service item to be skipped, got:\n%s", got)
	}
}

func TestGitLabPinsMultipleServicesInBlock(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, manifestsPath) {
			w.Header().Set(dockerDigestHeader, "sha256:56e993a2b0f7aaf4c0617999074b27af5026e5bc01edd3c041ac376e966b8274")
			w.WriteHeader(http.StatusOK)
			return
		}
		json.NewEncoder(w).Encode(map[string]string{"token": "fake"})
	}))
	defer srv.Close()

	p := NewGitLabResolver(gitlabCom, "", nil)
	p.docker.client = &http.Client{Transport: rewriteHost(srv.URL)}

	content := "services:\n  - postgres:15\n  - redis:7\n"
	got, _, err := p.Resolve(content, false, true)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(got, "sha256:56e993a2b0f7aaf4c0617999074b27af5026e5bc01edd3c041ac376e966b8274") != 2 {
		t.Errorf("expected both services to be pinned, got:\n%s", got)
	}
}

func TestGitLabPinsServiceInJob(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, manifestsPath) {
			w.Header().Set(dockerDigestHeader, "sha256:d9dc40e5f6e87ccc67aa40b7910542b857220a92411fa37eecf0ea55564b3ee6")
			w.WriteHeader(http.StatusOK)
			return
		}
		json.NewEncoder(w).Encode(map[string]string{"token": "fake"})
	}))
	defer srv.Close()

	p := NewGitLabResolver(gitlabCom, "", nil)
	p.docker.client = &http.Client{Transport: rewriteHost(srv.URL)}

	content := "test:\n  image: golang:1.24\n  services:\n    - postgres:15\n"
	got, _, err := p.Resolve(content, false, true)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got, "sha256:d9dc40e5f6e87ccc67aa40b7910542b857220a92411fa37eecf0ea55564b3ee6") {
		t.Errorf(wantDigestInOutput, got)
	}
	if !strings.Contains(got, "# postgres:15") {
		t.Errorf(wantTagAsComment, got)
	}
}

func TestGitLabServicesBlockDoesNotLeakIntoNextKey(t *testing.T) {
	p := NewGitLabResolver(gitlabCom, "", nil)
	// `script:` follows `services:` — the `- not-an-image:value` line must not be touched.
	content := "services:\n  - postgres:latest\nscript:\n  - not-an-image:value\n"
	got, _, err := p.Resolve(content, false, true)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got, "- not-an-image:value") {
		t.Errorf("expected script item to be untouched, got:\n%s", got)
	}
}

// ── dockerResolver ───────────────────────────────────────────────────────────

func TestDockerResolverSkipsLatest(t *testing.T) {
	d := newDockerResolver()
	content := "image: nginx:latest\n"
	got := d.resolveImages(content, &[]string{})
	if got != content {
		t.Errorf("expected 'latest' to be skipped, got:\n%s", got)
	}
}

func TestDockerResolverSkipsDigest(t *testing.T) {
	d := newDockerResolver()
	content := "image: nginx@sha256:abc123\n"
	got := d.resolveImages(content, &[]string{})
	if got != content {
		t.Errorf("expected already-digested image to be skipped, got:\n%s", got)
	}
}

// ── stripDependencyProxyPrefix ───────────────────────────────────────────────

func TestStripDependencyProxyPrefix(t *testing.T) {
	cases := []struct {
		name    string
		input   string
		want    string
		changed bool
	}{
		{
			name:    "brace syntax group prefix",
			input:   "${CI_DEPENDENCY_PROXY_GROUP_IMAGE_PREFIX}/node",
			want:    "node",
			changed: true,
		},
		{
			name:    "brace syntax direct group prefix",
			input:   "${CI_DEPENDENCY_PROXY_DIRECT_GROUP_IMAGE_PREFIX}/alpine",
			want:    "alpine",
			changed: true,
		},
		{
			name:    "bare dollar syntax",
			input:   "$CI_DEPENDENCY_PROXY_GROUP_IMAGE_PREFIX/python",
			want:    "python",
			changed: true,
		},
		{
			name:    "no proxy prefix",
			input:   "node",
			want:    "node",
			changed: false,
		},
		{
			name:    "unrelated variable",
			input:   "${SOME_OTHER_VAR}/node",
			want:    "${SOME_OTHER_VAR}/node",
			changed: false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, changed := stripDependencyProxyPrefix(tc.input)
			if got != tc.want {
				t.Errorf("content: got %q, want %q", got, tc.want)
			}
			if changed != tc.changed {
				t.Errorf("changed: got %v, want %v", changed, tc.changed)
			}
		})
	}
}

// ── doWithRetry ───────────────────────────────────────────────────────────────

func TestDoWithRetryOn429(t *testing.T) {
	attempts := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts++
		if attempts < 3 {
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	req, _ := http.NewRequest("GET", srv.URL, nil)
	resp, err := doWithRetry(&http.Client{}, req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Errorf("expected 200, got %d", resp.StatusCode)
	}
	if attempts != 3 {
		t.Errorf("expected 3 attempts, got %d", attempts)
	}
}

func TestDoWithRetryExhausted(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "0")
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer srv.Close()

	req, _ := http.NewRequest("GET", srv.URL, nil)
	_, err := doWithRetry(&http.Client{}, req)
	if err == nil {
		t.Error("expected error after exhausting retries")
	}
}

// ── Woodpecker CI ─────────────────────────────────────────────────────────────

func TestIsWoodpeckerCI(t *testing.T) {
	p := NewWoodpeckerResolver()
	cases := []struct {
		path string
		want bool
	}{
		{".woodpecker.yml", true},
		{".woodpecker.yaml", true},
		{".woodpecker/build.yml", true},
		{".woodpecker/deploy.yaml", true},
		{".woodpecker/sub/pipeline.yml", true},
		{".woodpecker-other.yml", false},
		{ghWorkflowCI, false},
		{gitlabCIYML, false},
	}
	for _, c := range cases {
		if got := p.IsMatch(c.path); got != c.want {
			t.Errorf("Woodpecker IsMatch(%q) = %v, want %v", c.path, got, c.want)
		}
	}
}

func TestWoodpeckerPinsImages(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, manifestsPath) {
			w.Header().Set(dockerDigestHeader, "sha256:5670220ce1e982a5f1bbcdc84ef0d9fdebe4bcf3c00915e3efb0bbbaa1303abf")
			w.WriteHeader(http.StatusOK)
			return
		}
		json.NewEncoder(w).Encode(map[string]string{"token": "fake"})
	}))
	defer srv.Close()

	p := NewWoodpeckerResolver()
	p.setClient(&http.Client{Transport: rewriteHost(srv.URL)})

	content := "      image: myregistry.example.com/myimage:1.5.0\n"
	got, _, err := p.Resolve(content, false, true)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got, "sha256:5670220ce1e982a5f1bbcdc84ef0d9fdebe4bcf3c00915e3efb0bbbaa1303abf") {
		t.Errorf(wantDigestInOutput, got)
	}
	if !strings.Contains(got, "# myregistry.example.com/myimage:1.5.0") {
		t.Errorf(wantTagAsComment, got)
	}
}

func TestWoodpeckerSkipsWhenPinImagesFalse(t *testing.T) {
	p := NewWoodpeckerResolver()
	content := "      image: myregistry.example.com/myimage:1.5.0\n"
	got, _, err := p.Resolve(content, false, false)
	if err != nil {
		t.Fatal(err)
	}
	if got != content {
		t.Errorf(wantContentUnchanged, got)
	}
}

// ── Dockerfile ────────────────────────────────────────────────────────────────

func TestIsDockerfile(t *testing.T) {
	p := NewDockerfileResolver()
	cases := []struct {
		path string
		want bool
	}{
		{"Dockerfile", true},
		{"Dockerfile.prod", true},
		{"service.dockerfile", true},
		{"service.Dockerfile", true},
		{"services/app/Dockerfile", true},
		{"infra/docker/Dockerfile.prod", true},
		{"a/b/c/Dockerfile", true},
		{"docker-compose.yml", false},
		{ghWorkflowCI, false},
	}
	for _, c := range cases {
		if got := p.IsMatch(c.path); got != c.want {
			t.Errorf("Dockerfile IsMatch(%q) = %v, want %v", c.path, got, c.want)
		}
	}
}

func TestDockerfilePinsFrom(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, manifestsPath) {
			w.Header().Set(dockerDigestHeader, "sha256:25c9661319775853ee92ba2eb781de3135e14b16a784b8215025d5089765ce38")
			w.WriteHeader(http.StatusOK)
			return
		}
		json.NewEncoder(w).Encode(map[string]string{"token": "fake"})
	}))
	defer srv.Close()

	p := NewDockerfileResolver()
	p.setClient(&http.Client{Transport: rewriteHost(srv.URL)})

	content := "FROM myregistry.example.com/myimage:1.0.0 AS builder\n"
	got, _, err := p.Resolve(content, false, true)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got, "sha256:25c9661319775853ee92ba2eb781de3135e14b16a784b8215025d5089765ce38") {
		t.Errorf(wantDigestInOutput, got)
	}
	// Comment must appear on the line above FROM, not inline.
	if !strings.Contains(got, "# myregistry.example.com/myimage:1.0.0\n") {
		t.Errorf("expected image:tag comment on line above FROM, got:\n%s", got)
	}
	if strings.Contains(got, "sha256:dockerfile01 #") {
		t.Errorf("expected no inline comment after digest, got:\n%s", got)
	}
	// AS alias must be preserved
	if !strings.Contains(got, "AS builder") {
		t.Errorf("expected AS alias to be preserved, got:\n%s", got)
	}
}

func TestDockerfileSkipsFromScratch(t *testing.T) {
	p := NewDockerfileResolver()
	content := "FROM scratch\n"
	got, _, err := p.Resolve(content, false, true)
	if err != nil {
		t.Fatal(err)
	}
	if got != content {
		t.Errorf("expected FROM scratch to be skipped, got:\n%s", got)
	}
}

func TestDockerfileSkipsWhenPinImagesFalse(t *testing.T) {
	p := NewDockerfileResolver()
	content := "FROM myregistry.example.com/myimage:1.0.0\n"
	got, _, err := p.Resolve(content, false, false)
	if err != nil {
		t.Fatal(err)
	}
	if got != content {
		t.Errorf(wantContentUnchanged, got)
	}
}

// ── Docker Compose ────────────────────────────────────────────────────────────

func TestIsDockerCompose(t *testing.T) {
	p := NewComposeResolver()
	cases := []struct {
		path string
		want bool
	}{
		{"docker-compose.yml", true},
		{"docker-compose.yaml", true},
		{"docker-compose.prod.yml", true},
		{"compose.yml", true},
		{"compose.yaml", true},
		{"infra/docker-compose.yml", true},
		{"deploy/prod/docker-compose.override.yml", true},
		{"services/compose.yaml", true},
		{"docker-compose-other.yml", false},
		{ghWorkflowCI, false},
		{"Dockerfile", false},
	}
	for _, c := range cases {
		if got := p.IsMatch(c.path); got != c.want {
			t.Errorf("Compose IsMatch(%q) = %v, want %v", c.path, got, c.want)
		}
	}
}

func TestComposePinsImages(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, manifestsPath) {
			w.Header().Set(dockerDigestHeader, "sha256:b6293daaed0b8bcc514642f983761600073a3dc0e4281bae119c83e61e906ffa")
			w.WriteHeader(http.StatusOK)
			return
		}
		json.NewEncoder(w).Encode(map[string]string{"token": "fake"})
	}))
	defer srv.Close()

	p := NewComposeResolver()
	p.setClient(&http.Client{Transport: rewriteHost(srv.URL)})

	content := "    image: myregistry.example.com/myimage:2.0.0\n"
	got, _, err := p.Resolve(content, false, true)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got, "sha256:b6293daaed0b8bcc514642f983761600073a3dc0e4281bae119c83e61e906ffa") {
		t.Errorf(wantDigestInOutput, got)
	}
	if !strings.Contains(got, "# myregistry.example.com/myimage:2.0.0") {
		t.Errorf(wantTagAsComment, got)
	}
}

func TestComposeSkipsWhenPinImagesFalse(t *testing.T) {
	p := NewComposeResolver()
	content := "    image: myregistry.example.com/myimage:2.0.0\n"
	got, _, err := p.Resolve(content, false, false)
	if err != nil {
		t.Fatal(err)
	}
	if got != content {
		t.Errorf(wantContentUnchanged, got)
	}
}

// ── helpers ──────────────────────────────────────────────────────────────────

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
}

// Composite action metadata (action.yml) is pinned like a workflow; local
// actions, docker:// references and the Dockerfile image are left alone.
func TestGitHubResolverCompositeAction(t *testing.T) {
	srv := newFakeGitHubServer(map[string]string{"v4": testFakeSHA})
	defer srv.Close()
	r := NewGitHubResolverWithClient("", &http.Client{Transport: rewriteHost(srv.URL)})

	content := `name: Setup
description: Composite action
runs:
  using: composite
  steps:
    - uses: actions/checkout@v4
    - uses: ./.github/actions/local
    - uses: docker://alpine:3.20
    - run: echo hi
      shell: bash
`
	got, _, err := r.Resolve(content, true, false)
	if err != nil {
		t.Fatal(err)
	}
	want := strings.Replace(content, "actions/checkout@v4", "actions/checkout@"+testFakeSHA+" # v4", 1)
	if got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}
