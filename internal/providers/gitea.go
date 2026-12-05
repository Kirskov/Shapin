package providers

import (
	"net/url"
	"strings"

	"github.com/Kirskov/Shapin/internal/contract"
)

// Gitea Actions. Short `uses: owner/repo@ref` refs are fetched by Gitea from
// its DEFAULT_ACTIONS_URL, which is github.com by default: refs must be
// resolved where the runner will download them, so the actions URL decides
// which API is used.
const (
	DefaultGiteaActionsURL = "https://github.com"
	giteaWorkflowsDir      = ".gitea/workflows"
)

const giteaName = "Gitea Actions"

// isGiteaPath reports whether relPath is a Gitea workflow, or an action
// metadata file under a .gitea/ directory (e.g. .gitea/actions/x/action.yml).
func isGiteaPath(relPath string) bool {
	dir := slashDir(relPath)
	if dir == giteaWorkflowsDir || strings.HasPrefix(dir, giteaWorkflowsDir+"/") {
		return isYAML(slashBase(relPath))
	}
	base := slashBase(relPath)
	return (base == "action.yml" || base == "action.yaml") && underDir(relPath, ".gitea")
}

// underDir reports whether relPath lies in a directory named dir, at any depth.
func underDir(relPath, dir string) bool {
	return strings.HasPrefix(relPath, dir+"/") || strings.Contains(relPath, "/"+dir+"/")
}

// NewGiteaResolver returns the Gitea Actions provider. With the default
// actions URL (github.com), refs are resolved with the GitHub API and
// githubToken. Otherwise actionsURL is a Gitea or Forgejo instance, queried
// with token, which is sent to that host only.
func NewGiteaResolver(actionsURL, token, githubToken string) contract.Provider {
	if isGitHubURL(actionsURL) {
		r := NewGitHubResolver(githubToken)
		r.name, r.match = giteaName, isGiteaPath
		return r
	}
	r := NewForgejoResolver(actionsURL, token)
	r.name, r.match = giteaName, isGiteaPath
	r.noFallback = true // the runner only downloads from actionsURL
	return r
}

// isGitHubURL reports whether u is empty or points to github.com.
func isGitHubURL(u string) bool {
	if u == "" {
		return true
	}
	parsed, err := url.Parse(u)
	return err == nil && strings.EqualFold(parsed.Host, "github.com")
}
