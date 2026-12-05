package providers

import (
	"os"
	"regexp"
	"strings"
	"testing"

	yaml "go.yaml.in/yaml/v3"
)

// TestPreCommitFilesPattern checks that the `files` filter of the pre-commit
// hooks selects exactly the files a provider handles, so the hook runs when
// (and only when) a scanned file changes.
func TestPreCommitFilesPattern(t *testing.T) {
	raw, err := os.ReadFile("../../.pre-commit-hooks.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var hooks []struct {
		ID    string `yaml:"id"`
		Files string `yaml:"files"`
	}
	if err := yaml.Unmarshal(raw, &hooks); err != nil {
		t.Fatal(err)
	}
	if len(hooks) == 0 {
		t.Fatal("no hooks found")
	}

	all := []interface{ IsMatch(string) bool }{
		NewGitHubResolver(""),
		NewGitLabResolver("https://gitlab.com", "", nil),
		NewForgejoResolver("", ""),
		NewGiteaResolver("", "", ""),
		NewCircleCIResolver(),
		NewBitbucketResolver(),
		NewWoodpeckerResolver(),
		NewDockerfileResolver(),
		NewComposeResolver(),
		NewTerraformResolver("", "", "", "", ""),
	}
	handled := func(p string) bool {
		for _, r := range all {
			if r.IsMatch(p) {
				return true
			}
		}
		return false
	}

	paths := []string{
		// handled
		".github/workflows/ci.yml", ".github/workflows/sub/deploy.yaml",
		".forgejo/workflows/ci.yml",
		".gitea/workflows/ci.yml", ".gitea/actions/setup/action.yml",
		"action.yml", ".github/actions/setup/action.yaml", "init/action.yml",
		".gitlab-ci.yml", "svc/.gitlab-ci.yaml", ".gitlab-ci-deploy.yml", ".gitlab/ci/build.yml", "svc/.gitlab/jobs.yaml",
		".circleci/config.yml", "bitbucket-pipelines.yml", "app/bitbucket-pipelines.yaml",
		".woodpecker.yml", ".woodpecker/build.yaml",
		"Dockerfile", "build/Dockerfile.prod", "api.dockerfile", "web/api.Dockerfile",
		"docker-compose.yml", "compose.yaml", "deploy/docker-compose.override.yml",
		"main.tf", "modules/vpc/main.tf",
		// not handled
		"README.md", ".github/dependabot.yml", ".github/workflows/README.md", "action.yml",
		".circleci/other.yml", "go.mod", "my-action.yml", "main.tf.json", "Dockerfiles/readme.txt", "compose.json",
		"notes/.gitlab-ci.txt", "terraform.tfvars",
	}

	for _, h := range hooks {
		// pre-commit uses Python's re with (?x); emulate verbose mode by
		// dropping the flag and all whitespace (the pattern has no literal spaces).
		pattern := strings.Join(strings.Fields(strings.Replace(h.Files, "(?x)", "", 1)), "")
		re, err := regexp.Compile(pattern)
		if err != nil {
			t.Fatalf("%s: invalid files pattern: %v", h.ID, err)
		}
		for _, p := range paths {
			if got, want := re.MatchString(p), handled(p); got != want {
				t.Errorf("%s: files pattern matches %q = %v, providers handle it = %v", h.ID, p, got, want)
			}
		}
	}
}
