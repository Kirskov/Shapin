package providers

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
)

const (
	DefaultForgejoHost  = "https://codeberg.org"
	forgejoActionsHost  = "https://code.forgejo.org"
	forgejoWorkflowsDir = ".forgejo/workflows"
)

type forgejoResolver struct {
	host    string
	token   string
	client  *http.Client
	cache   *syncCache
	docker  *dockerResolver
	update  *UpdatePolicy // nil: updates disabled
	aliases bool          // report refs on tags that move (--fail-on-alias)

	// Set when the resolver serves Gitea Actions on a Gitea/Forgejo
	// instance: provider name, file matcher, and no code.forgejo.org
	// fallback (the runner only downloads from the configured instance).
	name       string
	match      func(relPath string) bool
	noFallback bool
}

func NewForgejoResolver(host, token string) *forgejoResolver {
	if host == "" {
		host = DefaultForgejoHost
	}
	host = strings.TrimRight(host, "/")
	return &forgejoResolver{
		host:   host,
		token:  token,
		client: newHTTPClient(),
		cache:  newSyncCachePtr(),
		docker: newDockerResolver(),
	}
}

func (r *forgejoResolver) Name() string {
	if r.name != "" {
		return r.name
	}
	return "Forgejo Actions"
}

func (r *forgejoResolver) IsMatch(relPath string) bool {
	if r.match != nil {
		return r.match(relPath)
	}
	dir := slashDir(relPath)
	return (dir == forgejoWorkflowsDir || strings.HasPrefix(dir, forgejoWorkflowsDir+"/")) &&
		isYAML(slashBase(relPath))
}

// Resolve pins `uses: owner/repo@tag` refs and Docker image: tags.
func (r *forgejoResolver) Resolve(content string, pinActions, pinImages bool) (string, []string, error) {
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

// warnIfDrifted checks already-pinned refs and warns if the SHA has changed.
// The file is never modified — the user must fix it manually.
func (r *forgejoResolver) warnIfDrifted(content string, warns *[]string) {
	(&driftChecker{
		pinnedRegex: githubPinnedRegex,
		kind:        "tag",
		resolve:     cachedResolver(r.cache, "", r.fetchSHA),
		repoPath:    actionRepoPath,
		moves:       isGitAlias,
		visit:       gitAliasReporter(&r.aliases, r.cache, "", actionRepoPath, r.updateSource().list, warns),
	}).checkAll(content, warns)
}

func (r *forgejoResolver) pinActions(content string, warns *[]string) (string, error) {
	return (&actionPinner{name: strings.TrimSuffix(r.Name(), " Actions"), cache: r.cache, resolve: r.fetchSHA, list: r.updateSource().list, aliases: r.aliases}).pin(content, warns)
}

// fetchSHA tries the configured host first, then falls back to data.forgejo.org
// (the default Forgejo actions registry) for short refs like actions/checkout.
// fetchSHA returns the commit SHA for a ref, validated so that a malicious or
// broken server cannot get arbitrary text written into the scanned files.
func (r *forgejoResolver) fetchSHA(repo, ref string) (string, error) {
	return checkedCommitSHA(r.fetchSHAUnchecked(repo, ref))
}

func (r *forgejoResolver) fetchSHAUnchecked(repo, ref string) (string, error) {
	sha, err := r.fetchTagSHA(r.host, repo, ref)
	if err == nil {
		return sha, nil
	}
	// Fall back to the Forgejo actions registry for community actions.
	if r.host != forgejoActionsHost && !r.noFallback {
		if sha, err2 := r.fetchTagSHA(forgejoActionsHost, repo, ref); err2 == nil {
			return sha, nil
		}
	}
	url := fmt.Sprintf("%s/api/v1/repos/%s/commits/%s", r.host, repo, ref)
	var result struct {
		SHA string `json:"sha"`
	}
	if err := r.getJSON(r.host, url, &result); err != nil {
		return "", fmt.Errorf("ref %s: %w", ref, err)
	}
	if result.SHA == "" {
		return "", fmt.Errorf("empty SHA returned")
	}
	return result.SHA, nil
}

// authorize adds the configured token to req, but only when the request
// targets the configured host: the token must never be sent to the public
// code.forgejo.org fallback.
func (r *forgejoResolver) authorize(req *http.Request, host string) {
	if r.token != "" && host == r.host {
		req.Header.Set("Authorization", bearerPrefix+r.token)
	}
}

func (r *forgejoResolver) getJSON(host, url string, out any) error {
	req, err := http.NewRequest("GET", url, nil)
	if err != nil {
		return err
	}
	r.authorize(req, host)
	resp, err := doWithRetry(r.client, req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

func (r *forgejoResolver) fetchTagSHA(host, repo, tag string) (string, error) {
	url := fmt.Sprintf("%s/api/v1/repos/%s/git/refs/tags/%s", host, repo, tag)
	// Gitea/Forgejo returns an array of refs whose name *starts with* the
	// requested one (e.g. v1 → v1, v1.0.0, v1.2.3), so pick the exact match.
	var refs []struct {
		Ref    string `json:"ref"`
		Object struct {
			SHA  string `json:"sha"`
			Type string `json:"type"`
		} `json:"object"`
	}
	if err := r.getJSON(host, url, &refs); err != nil {
		return "", fmt.Errorf("tag %s: %w", tag, err)
	}
	want := "refs/tags/" + tag
	for _, ref := range refs {
		if ref.Ref != want || ref.Object.SHA == "" {
			continue
		}
		if ref.Object.Type == "tag" {
			// Annotated tag: dereference the tag object to its commit.
			return r.fetchTagObjectSHA(host, repo, ref.Object.SHA)
		}
		return ref.Object.SHA, nil
	}
	return "", fmt.Errorf("no ref found for tag %s", tag)
}

func (r *forgejoResolver) fetchTagObjectSHA(host, repo, sha string) (string, error) {
	url := fmt.Sprintf("%s/api/v1/repos/%s/git/tags/%s", host, repo, sha)
	var tag struct {
		Object struct {
			SHA string `json:"sha"`
		} `json:"object"`
	}
	if err := r.getJSON(host, url, &tag); err != nil {
		return "", fmt.Errorf("tag object %s: %w", sha, err)
	}
	if tag.Object.SHA == "" {
		return "", fmt.Errorf("empty SHA returned for tag object")
	}
	return tag.Object.SHA, nil
}
