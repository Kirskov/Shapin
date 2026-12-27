package providers

import (
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"strings"
)

const (
	githubAPIBase      = "https://api.github.com"
	githubJSONAccept   = "application/vnd.github+json"
	githubWorkflowsDir = ".github/workflows"
)

// githubActionRegex matches `uses: owner/repo@ref` or `uses: owner/repo/subdir@ref`
// and captures: full match, owner/repo[/subdir], ref
var githubActionRegex = regexp.MustCompile(patternGHAction)

// githubPinnedRegex matches already-pinned refs: `uses: action@sha # tag`
var githubPinnedRegex = regexp.MustCompile(patternGHPinned)

type githubResolver struct {
	token   string
	client  *http.Client
	cache   *syncCache
	docker  *dockerResolver
	update  *UpdatePolicy // nil: updates disabled
	aliases bool          // report refs on tags that move (--fail-on-alias)

	// Set when the resolver serves another CI system whose actions come from
	// github.com (Gitea Actions): provider name and file matcher.
	name  string
	match func(relPath string) bool
}

func NewGitHubResolver(token string) *githubResolver {
	return NewGitHubResolverWithClient(token, newHTTPClient())
}

func NewGitHubResolverWithClient(token string, client *http.Client) *githubResolver {
	return &githubResolver{
		token:  token,
		client: client,
		cache:  newSyncCachePtr(),
		docker: newDockerResolver(),
	}
}

func (r *githubResolver) Name() string {
	if r.name != "" {
		return r.name
	}
	return "GitHub Actions"
}

// IsMatch matches workflow files and action metadata files (action.yml /
// action.yaml at any depth, e.g. composite actions in .github/actions/ or at
// the repository root). Action files under .forgejo/ and .gitea/ are left to
// Forgejo and Gitea: their `uses:` may refer to another actions source.
func (r *githubResolver) IsMatch(relPath string) bool {
	if r.match != nil {
		return r.match(relPath)
	}
	dir := slashDir(relPath)
	base := slashBase(relPath)
	if dir == githubWorkflowsDir || strings.HasPrefix(dir, githubWorkflowsDir+"/") {
		return isYAML(base)
	}
	if base != "action.yml" && base != "action.yaml" {
		return false
	}
	return !underDir(relPath, ".forgejo") && !underDir(relPath, ".gitea")
}

// Resolve replaces `uses: action@tag` and/or `image: name:tag` with pinned SHAs.
func (r *githubResolver) Resolve(content string, pinActions, pinImages bool) (string, []string, error) {
	var warns []string
	if pinImages {
		content = r.docker.resolveImages(content, &warns)
		content = r.docker.resolveWorkflowImages(content, &warns)
		content = r.docker.updateImages(content, &warns)
	}
	if !pinActions {
		return content, warns, nil
	}
	r.warnIfDrifted(content, &warns)
	result, err := r.pinActions(content, &warns)
	if err == nil && r.update != nil {
		result = r.update.updatePinned(result, githubPinnedRegex, r.updateSource(), &warns)
	}
	return result, warns, err
}

// warnIfDrifted scans for already-pinned refs and warns if the SHA no longer
// matches the tag. The file is never modified — the user must fix it manually.
func (r *githubResolver) warnIfDrifted(content string, warns *[]string) {
	(&driftChecker{
		pinnedRegex: githubPinnedRegex,
		kind:        "tag",
		resolve:     cachedResolver(r.cache, "", r.fetchSHA),
		repoPath:    actionRepoPath,
		moves:       isGitAlias,
		visit:       gitAliasReporter(&r.aliases, r.cache, "", actionRepoPath, r.updateSource().list, warns),
	}).checkAll(content, warns)
}

// pinActions pins floating `uses: action@tag` refs to their SHAs.
func (r *githubResolver) pinActions(content string, warns *[]string) (string, error) {
	return (&actionPinner{name: "GitHub", cache: r.cache, resolve: r.fetchSHA, list: r.updateSource().list, aliases: r.aliases}).pin(content, warns)
}

// fetchSHA returns the commit SHA for a ref, validated so that a malicious or
// broken server cannot get arbitrary text written into the scanned files.
func (r *githubResolver) fetchSHA(repo, ref string) (string, error) {
	return checkedCommitSHA(r.fetchSHAUnchecked(repo, ref))
}

func (r *githubResolver) fetchSHAUnchecked(repo, ref string) (string, error) {
	// Try as a tag first (most common case in CI), then as a branch/commit.
	sha, err := r.fetchTagSHA(repo, ref)
	if err == nil {
		return sha, nil
	}

	// Fall back to branch or commit SHA
	url := fmt.Sprintf("%s/repos/%s/commits/%s", githubAPIBase, repo, ref)
	req, err := http.NewRequest("GET", url, nil)
	if err != nil {
		return "", err
	}
	// application/vnd.github+json returns a full commit object with a "sha" field
	req.Header.Set("Accept", githubJSONAccept)
	if r.token != "" {
		req.Header.Set("Authorization", bearerPrefix+r.token)
	}

	resp, err := doWithRetry(r.client, req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("HTTP %d for ref %s", resp.StatusCode, ref)
	}

	var result struct {
		SHA string `json:"sha"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return "", err
	}
	if result.SHA == "" {
		return "", fmt.Errorf("empty SHA returned")
	}
	return result.SHA, nil
}

func (r *githubResolver) fetchTagSHA(repo, tag string) (string, error) {
	url := fmt.Sprintf("%s/repos/%s/git/refs/tags/%s", githubAPIBase, repo, tag)
	req, err := http.NewRequest("GET", url, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Accept", githubJSONAccept)
	if r.token != "" {
		req.Header.Set("Authorization", bearerPrefix+r.token)
	}

	resp, err := doWithRetry(r.client, req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("HTTP %d for tag %s", resp.StatusCode, tag)
	}

	var result struct {
		Object struct {
			SHA  string `json:"sha"`
			Type string `json:"type"`
			URL  string `json:"url"`
		} `json:"object"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return "", err
	}

	// Annotated tags point to a tag object, not the commit — dereference it
	if result.Object.Type == "tag" {
		// Require the trailing slash: a bare prefix check would accept
		// e.g. https://api.github.com.attacker.example and leak the token.
		if !strings.HasPrefix(result.Object.URL, githubAPIBase+"/") {
			return "", fmt.Errorf("unexpected tag object URL: %s", result.Object.URL)
		}
		return r.fetchTagObjectSHA(result.Object.URL)
	}

	return result.Object.SHA, nil
}

func (r *githubResolver) fetchTagObjectSHA(url string) (string, error) {
	req, err := http.NewRequest("GET", url, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Accept", githubJSONAccept)
	if r.token != "" {
		req.Header.Set("Authorization", bearerPrefix+r.token)
	}

	resp, err := doWithRetry(r.client, req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("HTTP %d for tag object", resp.StatusCode)
	}

	var result struct {
		Object struct {
			SHA string `json:"sha"`
		} `json:"object"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return "", err
	}
	if result.Object.SHA == "" {
		return "", fmt.Errorf("empty SHA returned for tag object")
	}
	return result.Object.SHA, nil
}
