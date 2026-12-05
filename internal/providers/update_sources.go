package providers

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Tag listings used by --update. Each provider lists tags with the same host
// and token scoping as its ref resolution.

// maxTagPages bounds the pages read when listing the tags of a repository.
const maxTagPages = 10

// listPaged calls fetch for pages 1, 2, … until a page has fewer than size
// entries or maxTagPages is reached.
func listPaged(size int, fetch func(page int) ([]remoteTag, error)) ([]remoteTag, error) {
	var all []remoteTag
	for page := 1; page <= maxTagPages; page++ {
		tags, err := fetch(page)
		if err != nil {
			return nil, err
		}
		all = append(all, tags...)
		if len(tags) < size {
			break
		}
	}
	return all, nil
}

// ── GitHub ──────────────────────────────────────────────────────────────────

func (r *githubResolver) getJSON(u string, out any) error {
	req, err := http.NewRequest("GET", u, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", githubJSONAccept)
	if r.token != "" {
		req.Header.Set("Authorization", bearerPrefix+r.token)
	}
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

func (r *githubResolver) updateSource() refSource {
	return refSource{
		kind: "action",
		name: actionRepoPath,
		list: func(repo string) ([]remoteTag, error) {
			const size = 100
			return listPaged(size, func(page int) ([]remoteTag, error) {
				var res []struct {
					Name   string `json:"name"`
					Commit struct {
						SHA string `json:"sha"`
					} `json:"commit"`
				}
				u := fmt.Sprintf("%s/repos/%s/tags?per_page=%d&page=%d", githubAPIBase, repo, size, page)
				if err := r.getJSON(u, &res); err != nil {
					return nil, err
				}
				tags := make([]remoteTag, 0, len(res))
				for _, t := range res {
					tags = append(tags, remoteTag{name: t.Name, sha: t.Commit.SHA})
				}
				return tags, nil
			})
		},
		dateOf: func(repo string, t remoteTag) (time.Time, error) {
			var res struct {
				Commit struct {
					Committer struct {
						Date time.Time `json:"date"`
					} `json:"committer"`
				} `json:"commit"`
			}
			u := fmt.Sprintf("%s/repos/%s/commits/%s", githubAPIBase, repo, t.sha)
			if err := r.getJSON(u, &res); err != nil {
				return time.Time{}, fmt.Errorf("commit date of %s: %w", t.name, err)
			}
			return res.Commit.Committer.Date, nil
		},
	}
}

// ── Forgejo ─────────────────────────────────────────────────────────────────

func (r *forgejoResolver) updateSource() refSource {
	listOn := func(host, repo string) ([]remoteTag, error) {
		const size = 50
		return listPaged(size, func(page int) ([]remoteTag, error) {
			var res []struct {
				Name   string `json:"name"`
				Commit struct {
					SHA     string    `json:"sha"`
					Created time.Time `json:"created"`
				} `json:"commit"`
			}
			u := fmt.Sprintf("%s/api/v1/repos/%s/tags?page=%d&limit=%d", host, repo, page, size)
			if err := r.getJSON(host, u, &res); err != nil {
				return nil, err
			}
			tags := make([]remoteTag, 0, len(res))
			for _, t := range res {
				tags = append(tags, remoteTag{name: t.Name, sha: t.Commit.SHA, date: t.Commit.Created})
			}
			return tags, nil
		})
	}
	return refSource{
		kind: "action",
		name: actionRepoPath,
		list: func(repo string) ([]remoteTag, error) {
			// Same lookup order as fetchSHA: the configured host, then the
			// public actions registry (which never receives the token),
			// unless the resolver serves an instance without fallback (Gitea).
			tags, err := listOn(r.host, repo)
			if err != nil && r.host != forgejoActionsHost && !r.noFallback {
				if fallback, err2 := listOn(forgejoActionsHost, repo); err2 == nil {
					return fallback, nil
				}
			}
			return tags, err
		},
		// Forgejo tag listings include the commit date.
	}
}

// ── GitLab ──────────────────────────────────────────────────────────────────

func (r *gitlabResolver) updateSource() refSource {
	return refSource{
		kind: "component",
		name: func(component string) string { return component },
		list: func(component string) ([]remoteTag, error) {
			projectPath, err := extractProjectPath(r.resolveHostVar(component))
			if err != nil {
				return nil, err
			}
			const size = 100
			return listPaged(size, func(page int) ([]remoteTag, error) {
				var res []struct {
					Name   string `json:"name"`
					Commit struct {
						ID            string    `json:"id"`
						CommittedDate time.Time `json:"committed_date"`
					} `json:"commit"`
				}
				u := fmt.Sprintf("%s/api/v4/projects/%s/repository/tags?per_page=%d&page=%d",
					r.host, url.PathEscape(projectPath), size, page)
				if err := r.gitlabGet(u, &res); err != nil {
					return nil, err
				}
				tags := make([]remoteTag, 0, len(res))
				for _, t := range res {
					tags = append(tags, remoteTag{name: t.Name, sha: t.Commit.ID, date: t.Commit.CommittedDate})
				}
				return tags, nil
			})
		},
	}
}

// ── Terraform ───────────────────────────────────────────────────────────────

// terraformModuleName is the dependency name of a module source, used by
// update-ignore: host and path without scheme or ".git", e.g.
// "github.com/org/module".
func terraformModuleName(repoURL string) string {
	name := strings.TrimPrefix(repoURL, "https://")
	return strings.TrimSuffix(name, ".git")
}

// terraformTags lists the tags advertised by a Git repository (peeled to the
// commit for annotated tags). The Git protocol carries no commit dates.
func (r *terraformResolver) terraformTags(repoURL string) ([]remoteTag, error) {
	refs, err := r.advertisedRefs(repoURL)
	if err != nil {
		return nil, err
	}
	var tags []remoteTag
	for ref, sha := range refs {
		name, ok := strings.CutPrefix(ref, "refs/tags/")
		if !ok || strings.HasSuffix(name, "^{}") {
			continue
		}
		if peeled, ok := refs[ref+"^{}"]; ok {
			sha = peeled
		}
		tags = append(tags, remoteTag{name: name, sha: sha})
	}
	return tags, nil
}

// updateSources moves pinned module sources to the newest allowed tag.
func (r *terraformResolver) updateSources(content string, warns *[]string) string {
	src := refSource{kind: "module"} // list is set per source below; no commit dates
	var b strings.Builder
	last := 0
	for _, loc := range terraformPinnedRegex.FindAllStringSubmatchIndex(content, -1) {
		source := content[loc[2]:loc[3]]
		tagStart, tagEnd := loc[4], loc[5]
		if tagStart < 0 {
			tagStart, tagEnd = loc[6], loc[7]
		}
		mod, ok := parseGitModuleSource(source)
		if !ok || !shaRegex.MatchString(mod.ref) {
			continue
		}
		tag := content[tagStart:tagEnd]
		src.list = func(string) ([]remoteTag, error) { return r.terraformTags(mod.repoURL) }
		next, ok := r.update.next(src, terraformModuleName(mod.repoURL), tag, warns)
		if !ok || next.sha == mod.ref && next.name == tag {
			continue
		}
		refStart := loc[2] + mod.refStart
		b.WriteString(content[last:refStart])
		b.WriteString(next.sha)
		b.WriteString(content[loc[2]+mod.refEnd : tagStart])
		b.WriteString(next.name)
		last = tagEnd
	}
	b.WriteString(content[last:])
	return b.String()
}
