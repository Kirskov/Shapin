package providers

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"
)

// Docker image updates for --update. Pinned images move to the newest allowed
// tag; the digest of that tag is then resolved like any other pin.

const (
	imageTagsPageSize = 1000
	maxImageTagPages  = 20
)

var (
	// pinnedImageRegex matches a pinned YAML image written by Shapin:
	// `name@sha256:… # name:tag` (image:, name: and services: entries).
	// Groups: (image, digest, comment image, tag).
	pinnedImageRegex = regexp.MustCompile(patternLinePrefix + `(?:docker://)?(` + patternImageName + `)@(sha256:[0-9a-f]{64})['"]?` + patternFlowEnd + `[ \t]+#[ \t]+(` + patternImageName + `):([a-zA-Z0-9_.\-]+)`)

	// linkNextRegex extracts the next page URL of a registry tag listing.
	linkNextRegex = regexp.MustCompile(`<([^>]+)>\s*;\s*rel="?next"?`)
)

// updateSource lists the tags of an image on its registry.
func (d *dockerResolver) updateSource() refSource {
	return refSource{
		kind:  "image",
		name:  func(image string) string { return image },
		list:  d.listImageTags,
		parse: parseImageVersion,
		resolve: func(image string, t remoteTag) (string, error) {
			return d.cachedDigest(image, t.name)
		},
		// Registries do not date tags: no cooldown for images.
	}
}

// updateImages moves pinned images to the newest allowed tag. A no-op when
// updates are disabled.
func (d *dockerResolver) updateImages(content string, warns *[]string) string {
	if d.update == nil {
		return content
	}
	return d.updateMatches(content, pinnedImageRegex, func(content string, loc []int) (imageSpans, bool) {
		image, comment := content[loc[2]:loc[3]], content[loc[6]:loc[7]]
		if image != comment {
			// Dependency proxy prefix: `${PREFIX}/node@… # node:22` or
			// `$PREFIX/node@… # node:22` — the name lies after the variable.
			before := byte(0)
			if loc[2] > 0 {
				before = content[loc[2]-1]
			}
			if !strings.HasSuffix(image, "/"+comment) || (before != '$' && before != '}') {
				return imageSpans{}, false
			}
		}
		return imageSpans{name: comment, tag: [2]int{loc[8], loc[9]}, digest: [2]int{loc[4], loc[5]}}, true
	}, warns)
}

// updateFromLines moves pinned Dockerfile FROM lines (`# name:tag` above
// `FROM name@sha256:…`) to the newest allowed tag.
func (d *dockerResolver) updateFromLines(content string, warns *[]string) string {
	if d.update == nil {
		return content
	}
	return d.updateMatches(content, dockerfileFromPinned, func(content string, loc []int) (imageSpans, bool) {
		return imageSpans{name: content[loc[2]:loc[3]], tag: [2]int{loc[4], loc[5]}, digest: [2]int{loc[6], loc[7]}}, true
	}, warns)
}

// imageSpans locates the parts of a pinned image to rewrite.
type imageSpans struct {
	name   string
	tag    [2]int // start, end of the tag in the version comment
	digest [2]int // start, end of the sha256 digest
}

func (d *dockerResolver) updateMatches(content string, re *regexp.Regexp, spans func(string, []int) (imageSpans, bool), warns *[]string) string {
	src := d.updateSource()
	var b strings.Builder
	last := 0
	for _, loc := range re.FindAllStringSubmatchIndex(content, -1) {
		s, ok := spans(content, loc)
		if !ok {
			continue
		}
		tag := content[s.tag[0]:s.tag[1]]
		next, ok := d.update.next(src, s.name, tag, warns)
		if !ok {
			// No newer release allowed: the tag itself may have been
			// rebuilt (base image fixes). Release dates are unknown for
			// images, so a cooldown leaves it alone.
			pinned := content[s.digest[0]:s.digest[1]]
			if d.update.ignored(s.name) || d.update.cooldown > 0 {
				continue
			}
			current, err := d.cachedDigest(s.name, tag)
			if err != nil || current == pinned {
				continue
			}
			next = remoteTag{name: tag, sha: current}
		}
		if next.name == tag && next.sha == content[s.digest[0]:s.digest[1]] {
			continue
		}
		edits := []struct {
			span [2]int
			text string
		}{{s.tag, next.name}, {s.digest, next.sha}}
		sort.Slice(edits, func(i, j int) bool { return edits[i].span[0] < edits[j].span[0] })
		for _, e := range edits {
			b.WriteString(content[last:e.span[0]])
			b.WriteString(e.text)
			last = e.span[1]
		}
	}
	b.WriteString(content[last:])
	return b.String()
}

// listImageTags lists the tags of an image with the registry's tag listing
// API, following pagination. Authentication follows the same rules as
// manifest requests (see fetchDigest).
func (d *dockerResolver) listImageTags(image string) ([]remoteTag, error) {
	registryHost, repoPath := splitRegistryAndRepo(image)
	pageURL := fmt.Sprintf("https://%s/v2/%s/tags/list?n=%d", registryHost, repoPath, imageTagsPageSize)
	if u, err := url.Parse(pageURL); err != nil || u.Host != registryHost {
		return nil, fmt.Errorf("invalid registry host %q", registryHost)
	}
	auth, err := d.registryAuthFor(registryHost)
	if err != nil {
		return nil, fmt.Errorf("auth: %w", err)
	}
	token, err := d.fetchAuthToken(registryHost, repoPath, auth)
	if err != nil {
		return nil, fmt.Errorf("auth: %w", err)
	}
	authz := ""
	if token != "" {
		authz = bearerPrefix + token
	}

	var tags []remoteTag
	for page := 0; page < maxImageTagPages && pageURL != ""; page++ {
		names, next, err := d.tagsPage(pageURL, registryHost, &authz, auth)
		if err != nil {
			return nil, err
		}
		for _, n := range names {
			tags = append(tags, remoteTag{name: n})
		}
		pageURL = next
	}
	return tags, nil
}

// tagsPage fetches one page of a tag listing and returns the tags and the
// next page URL (empty on the last page). On a 401 it answers the registry's
// challenge once and updates authz for the following pages.
func (d *dockerResolver) tagsPage(pageURL, registryHost string, authz *string, auth registryAuth) ([]string, string, error) {
	resp, err := d.registryGet(pageURL, *authz, auth)
	if err != nil {
		return nil, "", err
	}
	if resp.StatusCode == http.StatusUnauthorized {
		challenge := resp.Header.Get("Www-Authenticate")
		if err := resp.Body.Close(); err != nil {
			return nil, "", fmt.Errorf("closing response body: %w", err)
		}
		if *authz, _, err = d.answerChallenge(challenge, auth); err != nil {
			return nil, "", fmt.Errorf("auth: %w", err)
		}
		if resp, err = d.registryGet(pageURL, *authz, auth); err != nil {
			return nil, "", err
		}
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, "", fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	var res struct {
		Tags []string `json:"tags"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&res); err != nil {
		return nil, "", fmt.Errorf("decoding tag list: %w", err)
	}
	return res.Tags, nextPageURL(pageURL, resp.Header.Get("Link"), registryHost), nil
}

// nextPageURL resolves the `rel="next"` Link of a tag listing against the
// current page. Only HTTPS links to the same registry are followed, so the
// token and credentials never leave it.
func nextPageURL(current, link, registryHost string) string {
	m := linkNextRegex.FindStringSubmatch(link)
	if m == nil {
		return ""
	}
	base, err := url.Parse(current)
	if err != nil {
		return ""
	}
	next, err := base.Parse(m[1])
	if err != nil || next.Scheme != "https" || next.Host != registryHost {
		return ""
	}
	return next.String()
}

// registryGet issues a GET on the registry API.
func (d *dockerResolver) registryGet(u, authz string, auth registryAuth) (*http.Response, error) {
	req, err := http.NewRequest(http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	if authz != "" {
		req.Header.Set("Authorization", authz)
	}
	return doWithRetry(d.clientFor(auth), req)
}
