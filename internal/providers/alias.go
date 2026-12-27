package providers

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
)

// Aliases are tags that move to new releases: a release series (`v4`,
// `node:20`), a channel (`stable`, `lts`) or a base image (`node:alpine`).
// With --fail-on-alias they are reported, so that a CI can require release
// tags.

// movingWords are tag words that follow releases rather than name one:
// channels, and the base images that official images are built on.
var movingWords = map[string]bool{
	"latest": true, "stable": true, "lts": true, "current": true, "edge": true, "nightly": true,
	"next": true, "canary": true, "mainline": true, "rolling": true,
	"alpine": true, "slim": true, "bookworm": true, "bullseye": true, "buster": true, "trixie": true,
	"sid": true, "jammy": true, "noble": true, "focal": true, "bionic": true,
}

// alpineWordRegex matches a base image word that names an Alpine series
// (`alpine3.20`): the image built on it still moves.
var alpineWordRegex = regexp.MustCompile(`^alpine\d+(?:\.\d+)*$`)

// isGitAlias reports whether a Git ref moves: a release series (`v4`,
// `v4.1`), a branch, or a channel name (`stable`, `nightly`).
func isGitAlias(ref string) bool {
	return isVersionAlias(ref) || isUnstableBranch(ref) || movingWords[strings.ToLower(ref)]
}

// imageAlias classifies an image tag. alias: it moves for sure (no number,
// or a single one: `alpine`, `lts-slim`, `20-alpine`). maybe: it has two
// numbers, a series for golang (`1.23`) but a release for postgres
// (`16.4`); the manifest decides. `latest` has its own warning and is
// neither.
func imageAlias(tag string) (alias, maybe bool) {
	if tag == "latest" {
		return false, false
	}
	if v, ok := parseImageVersion(tag); ok {
		switch len(v.nums) {
		case 1:
			return true, false
		case 2:
			return false, true
		default:
			return false, false
		}
	}
	for _, w := range strings.Split(strings.ToLower(tag), "-") {
		if !movingWords[w] && !alpineWordRegex.MatchString(w) {
			return false, false // e.g. sha-1a2b3c, 20240110: assumed fixed
		}
	}
	return true, false
}

// releaseOf returns the version recorded in an image manifest when it names
// a more precise release than tag: `1.23.12-bookworm` for `golang:1.23`,
// `3.15.3-slim-trixie` for `python:slim`. A version that is itself a series
// (`26-alpine` for `node:alpine`) is not a release.
func releaseOf(tag, annotated string) (string, bool) {
	v, ok := parseImageVersion(annotated)
	if !ok || len(v.nums) < 2 {
		return "", false
	}
	if t, ok := parseImageVersion(tag); ok && (len(v.nums) <= len(t.nums) || !inSeries(v, t)) {
		return "", false
	}
	return annotated, true
}

// ReportAliases makes the provider report the aliases it reads (--fail-on-alias).
func (r *githubResolver) ReportAliases()     { r.aliases, r.docker.aliases = true, true }
func (r *forgejoResolver) ReportAliases()    { r.aliases, r.docker.aliases = true, true }
func (r *gitlabResolver) ReportAliases()     { r.aliases, r.docker.aliases = true, true }
func (r *terraformResolver) ReportAliases()  { r.aliases = true }
func (r *imageOnlyResolver) ReportAliases()  { r.docker.aliases = true }
func (r *dockerfileResolver) ReportAliases() { r.docker.aliases = true }
func (r *patternResolver) ReportAliases()    { r.docker.aliases = true }

// gitAliasReporter returns the drift checker visit function that reports a
// pinned Git ref whose version comment is an alias, suggesting the release
// on the pinned commit when the tag listing has one.
func gitAliasReporter(enabled *bool, cache *syncCache, kind string, name func(ref string) string,
	list func(name string) ([]remoteTag, error), warns *[]string) func(ref, tag, pinned string) {
	return func(ref, tag, pinned string) {
		if !*enabled || !isGitAlias(tag) {
			return
		}
		n := name(ref)
		key := n // same cache keys as the pinning code
		if kind != "" {
			key = kind + ":" + n
		}
		release := versionComment(cache, key, tag, pinned, func() ([]remoteTag, error) { return list(n) })
		if release == tag {
			release = ""
		}
		warnAlias(warns, ref+"@"+tag, release)
	}
}

// reportImageAlias reports image:tag when it is an alias (--fail-on-alias),
// suggesting the release recorded in its manifest when there is one.
func (d *dockerResolver) reportImageAlias(image, tag string, warns *[]string) {
	if !d.aliases {
		return
	}
	alias, maybe := imageAlias(tag)
	if !alias && !maybe {
		return
	}
	annotated, _ := d.cachedImageVersion(image, tag) // no version: no suggestion
	release, ok := releaseOf(tag, annotated)
	if maybe && !ok {
		return // two numbers and nothing more precise: a release (postgres:16.4)
	}
	suggestion := ""
	if ok {
		suggestion = image + ":" + release
	}
	warnAlias(warns, "docker image "+image+":"+tag, suggestion)
}

// imageVersionAnnotation is the OCI annotation holding the version of an image.
const imageVersionAnnotation = "org.opencontainers.image.version"

// safeVersionRegex bounds what a registry may make Shapin print.
var safeVersionRegex = regexp.MustCompile(`^[A-Za-z0-9._-]{1,128}$`)

// cachedImageVersion is imageVersion deduplicated through the cache.
func (d *dockerResolver) cachedImageVersion(image, tag string) (string, error) {
	return d.cache.getOrSet("version:"+image+":"+tag, func() (string, error) {
		return d.imageVersion(image, tag)
	})
}

// imageVersion returns the org.opencontainers.image.version annotation of
// image:tag, read on its index or on its first platform manifest, or "" when
// there is none. The manifest is fetched with GET, which Docker Hub counts as
// a pull: it is only done for tags that may be aliases.
func (d *dockerResolver) imageVersion(image, tag string) (string, error) {
	registryHost, repoPath := splitRegistryAndRepo(image)
	manifestURL := fmt.Sprintf("https://%s/v2/%s/manifests/%s", registryHost, repoPath, url.PathEscape(tag))
	if u, err := url.Parse(manifestURL); err != nil || u.Host != registryHost {
		return "", fmt.Errorf("invalid registry host %q", registryHost)
	}
	auth, err := d.registryAuthFor(registryHost)
	if err != nil {
		return "", fmt.Errorf("auth: %w", err)
	}
	token, err := d.fetchAuthToken(registryHost, repoPath, auth)
	if err != nil {
		return "", fmt.Errorf("auth: %w", err)
	}
	resp, _, err := d.manifestResponse(http.MethodGet, manifestURL, token, auth)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	const maxManifest = 4 << 20
	var m struct {
		Annotations map[string]string `json:"annotations"`
		Manifests   []struct {
			Annotations map[string]string `json:"annotations"`
			Platform    struct {
				OS string `json:"os"`
			} `json:"platform"`
		} `json:"manifests"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxManifest)).Decode(&m); err != nil {
		return "", err
	}
	annotated := m.Annotations[imageVersionAnnotation]
	for _, pm := range m.Manifests {
		if annotated != "" {
			break
		}
		if pm.Platform.OS != "unknown" { // attestation manifests
			annotated = pm.Annotations[imageVersionAnnotation]
		}
	}
	if !safeVersionRegex.MatchString(annotated) {
		return "", nil
	}
	return annotated, nil
}
