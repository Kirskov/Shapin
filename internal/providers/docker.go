package providers

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
)

const (
	dockerHubRegistry   = "registry-1.docker.io"
	dockerHubAuthURL    = "https://auth.docker.io/token?service=registry.docker.io&scope=repository:%s:pull"
	ghcrAuthURL         = "https://ghcr.io/token?scope=repository:%s:pull"
	genericAuthURL      = "https://%s/v2/token?scope=repository:%s:pull&service=%s"
	dockerContentDigest = "Docker-Content-Digest"
)

// dockerImageRegex is shared between GitHub and GitLab scanners.
// Matches `image: registry/name:tag` (with optional quotes).
// Does not match digest refs (image@sha256:...) — those are already pinned.
var dockerImageRegex = regexp.MustCompile(patternDockerImage)

// dockerNameRegex matches `name: registry/name:tag` — used by GitLab CI's
// extended image syntax where `image:` is a mapping with a `name:` sub-key.
var dockerNameRegex = regexp.MustCompile(patternDockerName)

// dockerServiceRegex matches bare list items like `  - postgres:15` inside
// GitLab CI services: blocks.
var dockerServiceRegex = regexp.MustCompile(patternGLService)

// dockerPinnedRegex matches already-pinned `image: name@sha256:digest # tag`
// (and the `container:` and `uses: docker://` forms of GitHub workflows).
var dockerPinnedRegex = regexp.MustCompile(patternDockerPinned)

// gitlabPinnedNameRegex matches the pinned images of GitLab that are not on
// an `image:` key: `services:` list items and `name:` keys.
var gitlabPinnedNameRegex = regexp.MustCompile(`(?m)^[ \t]*(?:-[ \t]+(?:name:[ \t]+)?|name:[ \t]+)['"]?(` +
	patternImageName + `)@(sha256:[0-9a-f]+)['"]?[ \t]+#[ \t]+(\S+)`)

// Images named outside an `image:` key in GitHub, Forgejo and Gitea
// workflows: `container: node:20` and `uses: docker://alpine:3.20`.
var (
	workflowContainerRegex = regexp.MustCompile(patternGHContainer)
	workflowDockerUseRegex = regexp.MustCompile(patternGHDockerAction)
	workflowUntaggedRegex  = regexp.MustCompile(patternGHUntagged)
)

// resolveWorkflowImages pins the images of a GitHub-style workflow that are
// not under an `image:` key: the short form of a job container and Docker
// Hub actions. Those with no tag are reported, as they follow `latest`.
func (d *dockerResolver) resolveWorkflowImages(content string, warns *[]string) string {
	for _, m := range workflowUntaggedRegex.FindAllStringSubmatch(content, -1) {
		warnNoTag(warns, "docker image "+m[1])
	}
	content = d.pinImageRefs(workflowContainerRegex, content, warns)
	return d.pinImageRefs(workflowDockerUseRegex, content, warns)
}

// dockerResolver resolves image tags to digests. Registry access is
// anonymous unless registry credentials were provided (--registry-auth); see
// registry_auth.go for the rules on where credentials may be sent.
type dockerResolver struct {
	client  *http.Client
	cache   syncCache
	creds   *RegistryCredentials // nil: anonymous access only
	update  *UpdatePolicy        // nil: updates disabled
	aliases bool                 // report images on tags that move (--fail-on-alias)
}

// registryAuth carries the credentials available for one registry.
type registryAuth struct {
	host string      // registry host[:port] the credentials belong to
	cred *credential // nil when anonymous
}

// registryAuthFor looks up the credentials stored for registryHost.
func (d *dockerResolver) registryAuthFor(registryHost string) (registryAuth, error) {
	cred, ok, err := d.creds.lookup(registryHost)
	if err != nil || !ok {
		return registryAuth{host: registryHost}, err
	}
	return registryAuth{host: registryHost, cred: &cred}, nil
}

// basicAuthHeader returns the Authorization header value for HTTP Basic auth.
func basicAuthHeader(c *credential) string {
	return "Basic " + base64.StdEncoding.EncodeToString([]byte(c.username+":"+c.password))
}

// clientFor returns the HTTP client to use for a request made on behalf of
// auth. Requests carrying credentials never follow redirects, so a
// credential can only reach the host it was addressed to.
func (d *dockerResolver) clientFor(auth registryAuth) *http.Client {
	if auth.cred == nil {
		return d.client
	}
	c := *d.client
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &c
}

func newDockerResolver() *dockerResolver {
	return &dockerResolver{
		client: newHTTPClient(),
		cache:  newSyncCache(),
	}
}

// resolveImages replaces `image: name:tag` with `image: name@sha256:xxx # tag`
// in the given content. Non-fatal: leaves unresolvable images untouched.
func (d *dockerResolver) resolveImages(content string, warns *[]string) string {
	d.warnIfDrifted(content, warns)
	warnUntaggedImages(content, warns)
	return d.pinImageRefs(dockerImageRegex, content, warns)
}

// resolveImageNames replaces `name: name:tag` with `name: name@sha256:xxx # tag`
// for GitLab CI's extended image syntax (image: {name: ..., entrypoint: ...}).
// Only `name:` keys of an `image:` mapping or of a `services:` entry are
// images: `artifacts: name: coverage:report` is not.
func (d *dockerResolver) resolveImageNames(content string, warns *[]string) string {
	return d.pinImageRefsWhere(dockerNameRegex, content, warns, func(start int) bool {
		return isImageNameKey(content, start)
	})
}

// resolveServices pins bare list items in GitLab CI services: blocks,
// e.g. `  - postgres:15` → `  - postgres@sha256:... # 15`.
// It only processes lines nested under a `services:` key; the block ends at
// the next key whose indentation is not deeper than `services:` itself.
func (d *dockerResolver) resolveServices(content string, warns *[]string) string {
	lines := strings.Split(content, "\n")
	inServices := false
	servicesIndent := 0
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		indent := len(line) - len(strings.TrimLeft(line, " \t"))
		if isServicesKey(trimmed) {
			inServices = true
			servicesIndent = indent
			continue
		}
		if inServices {
			// A sequence may sit at the same indent as its key (`services:\n- x`),
			// anything else at or above the key's indent closes the block.
			isItem := strings.HasPrefix(trimmed, "-")
			if indent < servicesIndent || (indent == servicesIndent && !isItem) {
				inServices = false
			}
		}
		if !inServices {
			continue
		}
		// Only process bare list items: `  - image:tag`
		if !dockerServiceRegex.MatchString(line) {
			continue
		}
		lines[i] = dockerServiceRegex.ReplaceAllStringFunc(line, func(match string) string {
			parts := dockerServiceRegex.FindStringSubmatch(match)
			if len(parts) < 6 {
				return match
			}
			if pinned, comment, ok := d.pinImage(parts, warns); ok {
				return pinned + " # " + comment
			}
			return match
		})
	}
	return strings.Join(lines, "\n")
}

// isServicesKey reports whether a trimmed line is a `services:` mapping key
// (optionally written as a list item, e.g. `- services:`).
func isServicesKey(trimmed string) bool {
	trimmed = strings.TrimSpace(strings.TrimPrefix(trimmed, "-"))
	if i := strings.Index(trimmed, " #"); i >= 0 {
		trimmed = strings.TrimSpace(trimmed[:i])
	}
	return trimmed == "services:"
}

// pinImageRefs pins all image references matched by re in content.
//
// A match immediately followed by '@', ':' or '/' is only a fragment of a
// longer reference — e.g. `node:20@sha256:...` (already pinned) — and is left
// untouched rather than being rewritten into a broken reference.
func (d *dockerResolver) pinImageRefs(re *regexp.Regexp, content string, warns *[]string) string {
	return d.pinImageRefsWhere(re, content, warns, nil)
}

// pinImageRefsWhere is pinImageRefs restricted to the matches, given by their
// start offset, that keep accepts (all of them when keep is nil).
func (d *dockerResolver) pinImageRefsWhere(re *regexp.Regexp, content string, warns *[]string, keep func(start int) bool) string {
	var edits []edit
	for _, loc := range re.FindAllStringSubmatchIndex(content, -1) {
		start, end := loc[0], loc[1]
		if end < len(content) && strings.IndexByte("@:/", content[end]) >= 0 {
			continue
		}
		if keep != nil && !keep(start) {
			continue
		}
		parts := submatches(content, loc)
		if len(parts) < 6 {
			continue
		}
		if pinned, comment, ok := d.pinImage(parts, warns); ok {
			edits = append(edits, pinEdits(content, start, end, pinned, comment)...)
		}
	}
	return applyEdits(content, edits)
}

// warnIfDrifted checks already-pinned image digests and warns if the tag now
// resolves to a different digest. The file is never modified.
func (d *dockerResolver) warnIfDrifted(content string, warns *[]string) {
	d.warnIfDriftedWhere(dockerPinnedRegex, content, warns)
}

// warnIfDriftedWhere is warnIfDrifted on the pinned images matched by re.
func (d *dockerResolver) warnIfDriftedWhere(re *regexp.Regexp, content string, warns *[]string) {
	(&driftChecker{
		pinnedRegex: re,
		kind:        "image",
		resolve:     d.cachedDigest,
		// The version comment names the image too (`# node:22`): only the
		// part after "<image>:" is the tag.
		tagOf: func(image, comment string) string {
			tag, _ := strings.CutPrefix(comment, image+":")
			return tag
		},
		moves:   isImageAlias,
		visit:   func(image, tag, _ string) { d.reportImageAlias(image, tag, warns) },
		rebuilt: true,
	}).checkAll(content, warns)
}

// isImageAlias reports whether an image tag surely moves to new builds of
// new releases (`3`, `20-alpine`, `lts-slim`): a changed digest is expected
// and not even worth a notice.
func isImageAlias(tag string) bool {
	alias, _ := imageAlias(tag)
	return alias
}

// pinImage resolves one image match: it returns the pinned text and the
// version comment (`name:tag`), or ok=false to leave the match as is.
func (d *dockerResolver) pinImage(parts []string, warns *[]string) (pinned, comment string, ok bool) {
	// parts[1]=prefix (e.g. "  image: "), parts[2]=optional proxy var prefix,
	// parts[3]=image name, parts[4]=tag, parts[5]=closing quote
	prefix, proxyVar, image, tag, suffix := parts[1], parts[2], parts[3], parts[4], parts[5]

	// proxyVar already contains the trailing "/", so strip it before checking.
	// Only known dependency proxy variables are stripped; other $VAR/ prefixes are kept.
	proxyVarName := strings.TrimSuffix(proxyVar, "/")
	strippedImage := image
	isProxy := false
	if proxyVarName != "" {
		if _, ok := stripDependencyProxyPrefix(proxyVarName + "/" + image); ok {
			strippedImage = image
			isProxy = true
		}
	}
	if !isProxy {
		// Unknown variable prefix — include it in the image name as-is.
		strippedImage = proxyVar + image
	}

	if isSHA(tag) {
		return "", "", false
	}
	if tag == "latest" {
		warnLatest(warns, "docker image "+strippedImage+":"+tag)
		return "", "", false
	}
	digest, err := d.cache.getOrSet(strippedImage+":"+tag, func() (string, error) {
		return d.fetchDigest(strippedImage, tag)
	})
	if err != nil {
		*warns = append(*warns, fmt.Sprintf("docker image %s:%s: %v", strippedImage, tag, err))
		return "", "", false
	}
	// Preserve the dependency proxy variable prefix in the output so the
	// pipeline continues to pull through the proxy.
	outputImage := strippedImage
	if isProxy {
		outputImage = proxyVar + strippedImage
	}
	d.reportImageAlias(strippedImage, tag, warns)
	return prefix + outputImage + "@" + digest + suffix, strippedImage + ":" + tag, true
}

// cachedDigest is fetchDigest deduplicated through the resolver's cache.
func (d *dockerResolver) cachedDigest(image, tag string) (string, error) {
	return d.cache.getOrSet(image+":"+tag, func() (string, error) {
		return d.fetchDigest(image, tag)
	})
}

// fetchDigest fetches the docker content digest for image:tag.
func (d *dockerResolver) fetchDigest(image, tag string) (string, error) {
	registryHost, repoPath := splitRegistryAndRepo(image)
	manifestURL := fmt.Sprintf("https://%s/v2/%s/manifests/%s", registryHost, repoPath, tag)
	// Defense in depth: the request must go to the registry the credentials
	// are looked up for.
	if u, err := url.Parse(manifestURL); err != nil || u.Host != registryHost {
		return "", fmt.Errorf("invalid registry host %q", registryHost)
	}

	auth, err := d.registryAuthFor(registryHost)
	if err != nil {
		return "", fmt.Errorf("auth: %w", err)
	}

	// Fetch an auth token for this registry/repo
	token, err := d.fetchAuthToken(registryHost, repoPath, auth)
	if err != nil {
		return "", fmt.Errorf("auth: %w", err)
	}

	digest, err := d.manifestDigest(http.MethodHead, manifestURL, token, auth)
	if err != nil && errors.Is(err, errNoDigest) {
		// A few registries omit the digest header on HEAD — retry with GET.
		digest, err = d.manifestDigest(http.MethodGet, manifestURL, token, auth)
	}
	return digest, err
}

// errNoDigest is returned when a registry answers without a usable digest header.
var errNoDigest = errors.New("no " + dockerContentDigest + " header in response")

// manifestDigest requests the manifest with the given method and returns the
// Docker-Content-Digest header.
func (d *dockerResolver) manifestDigest(method, manifestURL, token string, auth registryAuth) (string, error) {
	resp, withheldFrom, err := d.manifestResponse(method, manifestURL, token, auth)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusMethodNotAllowed {
		return "", errNoDigest
	}
	if resp.StatusCode != http.StatusOK {
		if withheldFrom != "" {
			return "", fmt.Errorf("HTTP %d (credentials for %s were not sent to its token service on %s: different host)",
				resp.StatusCode, auth.host, withheldFrom)
		}
		return "", fmt.Errorf("HTTP %d", resp.StatusCode)
	}

	digest := resp.Header.Get(dockerContentDigest)
	if digest == "" {
		return "", errNoDigest
	}
	// The digest is written into the scanned files: accept nothing but a
	// well-formed sha256 digest from the registry.
	if !imageDigestRegex.MatchString(digest) {
		return "", fmt.Errorf("registry returned an invalid digest %s", quoteUntrusted(digest))
	}
	return digest, nil
}

// manifestResponse requests a manifest with the registry token, following
// the registry's Www-Authenticate challenge once when the pre-guessed token
// endpoint does not apply. withheldFrom names the token service that
// credentials were not sent to, if any, to explain a later failure.
func (d *dockerResolver) manifestResponse(method, manifestURL, token string, auth registryAuth) (resp *http.Response, withheldFrom string, err error) {
	authz := ""
	if token != "" {
		authz = bearerPrefix + token
	}
	resp, err = d.getManifest(method, manifestURL, authz, auth)
	if err != nil {
		return nil, "", err
	}
	if resp.StatusCode == http.StatusUnauthorized {
		challenge := resp.Header.Get("Www-Authenticate")
		if err := resp.Body.Close(); err != nil {
			return nil, "", fmt.Errorf("closing response body: %w", err)
		}
		authz, withheldFrom, err = d.answerChallenge(challenge, auth)
		if err != nil {
			return nil, "", fmt.Errorf("auth: %w", err)
		}
		if resp, err = d.getManifest(method, manifestURL, authz, auth); err != nil {
			return nil, "", err
		}
	}
	return resp, withheldFrom, nil
}

// manifestAccept lists the manifest media types we accept. Index / manifest
// list types come first so that multi-arch images are pinned to their index
// digest (valid on every platform) rather than to a single-arch manifest.
var manifestAccept = []string{
	"application/vnd.oci.image.index.v1+json",
	"application/vnd.docker.distribution.manifest.list.v2+json",
	"application/vnd.docker.distribution.manifest.v2+json",
	"application/vnd.oci.image.manifest.v1+json",
}

// getManifest issues a manifest request. HEAD is preferred: the digest is in
// the Docker-Content-Digest header and HEAD requests do not count against
// Docker Hub pull rate limits.
func (d *dockerResolver) getManifest(method, manifestURL, authz string, auth registryAuth) (*http.Response, error) {
	req, err := http.NewRequest(method, manifestURL, nil)
	if err != nil {
		return nil, err
	}
	for _, a := range manifestAccept {
		req.Header.Add("Accept", a)
	}
	if authz != "" {
		req.Header.Set("Authorization", authz)
	}
	return doWithRetry(d.clientFor(auth), req)
}

// answerChallenge returns the Authorization header to retry a manifest
// request with, from its `Www-Authenticate` challenge:
//   - Basic: the registry itself checks the credentials (only possible when
//     some are stored for it);
//   - Bearer: a token from the advertised realm, requested with the stored
//     credentials only if the realm may receive them (mayReceiveCredentials).
//     Otherwise the token is requested anonymously and withheldFrom names the
//     realm host, so that a later failure can explain why.
func (d *dockerResolver) answerChallenge(challenge string, auth registryAuth) (authz, withheldFrom string, err error) {
	if scheme, _, _ := strings.Cut(strings.TrimSpace(challenge), " "); strings.EqualFold(scheme, "Basic") {
		if auth.cred == nil {
			return "", "", fmt.Errorf("registry requires authentication")
		}
		return basicAuthHeader(auth.cred), "", nil
	}
	params, ok := parseBearerChallenge(challenge)
	if !ok || params["realm"] == "" {
		return "", "", fmt.Errorf("registry requires authentication")
	}
	u, err := url.Parse(params["realm"])
	if err != nil {
		return "", "", fmt.Errorf("invalid auth realm: %w", err)
	}
	q := u.Query()
	for _, k := range []string{"service", "scope"} {
		if v := params[k]; v != "" {
			q.Set(k, v)
		}
	}
	u.RawQuery = q.Encode()

	tokenAuth := auth
	if auth.cred != nil && (u.Scheme != "https" || !mayReceiveCredentials(auth.host, u.Host)) {
		tokenAuth = registryAuth{host: auth.host}
		withheldFrom = u.Host
	}
	token, err := d.requestToken(u.String(), tokenAuth)
	if err != nil || token == "" {
		return "", withheldFrom, err
	}
	return bearerPrefix + token, withheldFrom, nil
}

// parseBearerChallenge parses the parameters of a Bearer Www-Authenticate header.
func parseBearerChallenge(h string) (map[string]string, bool) {
	scheme, rest, found := strings.Cut(strings.TrimSpace(h), " ")
	if !found || !strings.EqualFold(scheme, "Bearer") {
		return nil, false
	}
	params := make(map[string]string)
	for rest != "" {
		rest = strings.TrimLeft(rest, " ,")
		key, after, ok := strings.Cut(rest, "=")
		if !ok {
			break
		}
		var val string
		if strings.HasPrefix(after, `"`) {
			end := strings.Index(after[1:], `"`)
			if end < 0 {
				return nil, false
			}
			val, rest = after[1:end+1], after[end+2:]
		} else {
			val, rest, _ = strings.Cut(after, ",")
		}
		params[strings.ToLower(strings.TrimSpace(key))] = val
	}
	return params, true
}

// fetchAuthToken gets a Bearer token from the registry's auth service, with
// the registry's credentials when there are some.
func (d *dockerResolver) fetchAuthToken(registryHost, repoPath string, auth registryAuth) (string, error) {
	// Determine auth URL based on registry
	var authURL string
	switch registryHost {
	case dockerHubRegistry:
		authURL = fmt.Sprintf(dockerHubAuthURL, repoPath)
	case "ghcr.io":
		authURL = fmt.Sprintf(ghcrAuthURL, repoPath)
	default:
		// Try standard OAuth2 token endpoint (works for most OCI registries)
		authURL = fmt.Sprintf(genericAuthURL, registryHost, repoPath, registryHost)
	}

	return d.requestToken(authURL, auth)
}

// requestToken performs a GET on a registry token endpoint. Credentials are
// attached only over HTTPS and to a host allowed to receive them; otherwise
// the request is anonymous.
func (d *dockerResolver) requestToken(authURL string, auth registryAuth) (string, error) {
	authReq, err := http.NewRequest("GET", authURL, nil)
	if err != nil {
		return "", err
	}
	if auth.cred != nil {
		if authReq.URL.Scheme == "https" && mayReceiveCredentials(auth.host, authReq.URL.Host) {
			authReq.Header.Set("Authorization", basicAuthHeader(auth.cred))
		} else {
			auth = registryAuth{host: auth.host}
		}
	}
	resp, err := doWithRetry(d.clientFor(auth), authReq)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	// Some registries have no token endpoint at this URL — proceed without one.
	if resp.StatusCode != http.StatusOK {
		return "", nil
	}

	var result struct {
		Token       string `json:"token"`
		AccessToken string `json:"access_token"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		// Non-fatal: registry may not use a token-based auth flow.
		// Proceed without a token and let the manifest request fail if needed.
		return "", nil
	}
	if result.Token != "" {
		return result.Token, nil
	}
	return result.AccessToken, nil
}

// splitRegistryAndRepo splits "registry.gitlab.com/group/image" into
// ("registry.gitlab.com", "group/image"). Defaults to Docker Hub.
func splitRegistryAndRepo(image string) (registryHost, repoPath string) {
	parts := strings.SplitN(image, "/", 2)
	if len(parts) == 2 && (strings.Contains(parts[0], ".") || strings.Contains(parts[0], ":")) {
		if isDockerHubAlias(parts[0]) {
			// `docker.io/node` is Docker Hub, whose API is not served on
			// docker.io itself (it redirects to www.docker.com).
			if !strings.Contains(parts[1], "/") {
				return dockerHubRegistry, "library/" + parts[1]
			}
			return dockerHubRegistry, parts[1]
		}
		return parts[0], parts[1]
	}
	if !strings.Contains(image, "/") {
		return dockerHubRegistry, "library/" + image
	}
	return dockerHubRegistry, image
}

// isDockerHubAlias reports whether a registry host names Docker Hub.
func isDockerHubAlias(host string) bool {
	return normalizeRegistryHost(host) == dockerHubKey
}

// isImageNameKey reports whether the `name:` key on the line starting at
// lineStart belongs to an image: the value of an `image:` key (block or flow
// mapping) or an entry of a `services:` list.
func isImageNameKey(content string, lineStart int) bool {
	lines := strings.Split(content[:lineStart], "\n")
	lines = lines[:len(lines)-1] // the lines before this one
	line, _, _ := strings.Cut(content[lineStart:], "\n")
	keyCol := strings.Index(line, "name:")
	if keyCol < 0 {
		return false
	}
	if strings.Contains(line[:keyCol], "image:") {
		return true // `image: { name: node:22 }`
	}
	var parent string
	if item := strings.TrimLeft(line, " \t"); strings.HasPrefix(item, "-") {
		parent = sequenceParent(lines, yamlIndent(line))
	} else {
		parent = mappingParent(lines, keyCol)
	}
	if isKeyLine(parent, "image") || isKeyLine(parent, "services") {
		return true
	}
	// `.img: &img` holding `name: alpine:3.20`, used as `image: *img`.
	return anchorUsedAsImage(content, anchorOf(parent))
}

// anchorOf returns the anchor defined on a key line (`.img: &img` → "img").
func anchorOf(keyLine string) string {
	_, rest, ok := strings.Cut(keyLine, ":")
	rest = strings.TrimSpace(rest)
	if !ok || !strings.HasPrefix(rest, "&") {
		return ""
	}
	name, _, _ := strings.Cut(rest[1:], " ")
	return name
}

// anchorUsedAsImage reports whether the alias *anchor is used where an image
// is expected: `image: *anchor`, `<<: *anchor` inside an `image:` mapping, or
// `- *anchor` in a `services:` list.
func anchorUsedAsImage(content, anchor string) bool {
	if anchor == "" {
		return false
	}
	alias := "*" + anchor
	lines := strings.Split(content, "\n")
	for i, line := range lines {
		trimmed, _, ok := yamlLine(line)
		if !ok || !strings.Contains(trimmed, alias) {
			continue
		}
		value := func(prefix string) bool {
			rest, found := strings.CutPrefix(trimmed, prefix)
			return found && yamlKey(strings.TrimSpace(rest)) == alias
		}
		switch {
		case value("image:"):
			return true
		case value("<<:") && isKeyLine(mappingParent(lines[:i], keyColumn(line)), "image"):
			return true
		case value("-") && isKeyLine(sequenceParent(lines[:i], yamlIndent(line)), "services"):
			return true
		}
	}
	return false
}

// isKeyLine reports whether a normalized key line opens the given key, with
// no inline value other than an anchor or a tag (`image: &default`).
func isKeyLine(line, key string) bool {
	rest, ok := strings.CutPrefix(line, key+":")
	rest = strings.TrimSpace(rest)
	return ok && (rest == "" || rest[0] == '&' || rest[0] == '!')
}

// mappingParent returns the key owning a mapping whose keys sit at column
// col, looking up from the end of lines. When the mapping is a list entry
// (`- alias: db` above `  name: x`), the key owning the list is returned.
func mappingParent(lines []string, col int) string {
	for i := len(lines) - 1; i >= 0; i-- {
		trimmed, indent, ok := yamlLine(lines[i])
		if !ok || indent >= col {
			continue
		}
		if strings.HasPrefix(trimmed, "-") {
			return sequenceParent(lines[:i], indent)
		}
		return yamlKey(trimmed)
	}
	return ""
}

// sequenceParent returns the key owning a list whose `-` sit at column col.
// The list may be indented like its key (`services:` then `- x`).
func sequenceParent(lines []string, col int) string {
	for i := len(lines) - 1; i >= 0; i-- {
		trimmed, indent, ok := yamlLine(lines[i])
		if !ok || indent > col || (indent == col && strings.HasPrefix(trimmed, "-")) {
			continue
		}
		return yamlKey(trimmed)
	}
	return ""
}

// yamlLine returns a line without indentation and its indentation; ok is
// false for blank and comment lines.
func yamlLine(line string) (trimmed string, indent int, ok bool) {
	trimmed = strings.TrimSpace(line)
	if trimmed == "" || strings.HasPrefix(trimmed, "#") {
		return "", 0, false
	}
	return trimmed, yamlIndent(line), true
}

func yamlIndent(line string) int { return len(line) - len(strings.TrimLeft(line, " \t")) }

// yamlKey normalizes a key line: `- services:  # db` → `services:`.
func yamlKey(trimmed string) string {
	trimmed = strings.TrimSpace(strings.TrimPrefix(trimmed, "-"))
	if i := strings.Index(trimmed, " #"); i >= 0 {
		trimmed = strings.TrimSpace(trimmed[:i])
	}
	return trimmed
}

// untaggedImageRegex matches `image: name` with no tag nor digest, i.e. the
// moving `latest` tag. Groups: (name).
var untaggedImageRegex = regexp.MustCompile(patternLinePrefix + `image:[ \t]+['"]?([a-zA-Z0-9][a-zA-Z0-9_.\-/]*)['"]?[ \t]*(?:#[^\n]*)?\r?$`)

// warnUntaggedImages warns about images without a tag: they cannot be pinned
// and silently follow `latest`. An image named next to a `build:` key is
// built locally; an `image:` action input (under `with:`) and the `image:` of
// a Docker action (under `runs:`, a Dockerfile path such as `Dockerfile`) are
// not registry images: all are left alone.
func warnUntaggedImages(content string, warns *[]string) {
	var lines []string
	for _, loc := range untaggedImageRegex.FindAllStringSubmatchIndex(content, -1) {
		if lines == nil {
			lines = strings.Split(content, "\n")
		}
		row := strings.Count(content[:loc[0]], "\n")
		line := lines[row]
		col := strings.Index(line, "image:")
		parent := mappingParent(lines[:row], col)
		if isKeyLine(parent, "with") || isKeyLine(parent, "runs") || hasSiblingKey(lines, row, col, "build") {
			continue
		}
		name := content[loc[2]:loc[3]]
		warnNoTag(warns, "docker image "+name)
	}
}

// hasSiblingKey reports whether the mapping holding the key at column col on
// line row also has the given key. A mapping may be a list entry, opened by
// a `- key:` line whose key also sits at column col.
func hasSiblingKey(lines []string, row, col int, key string) bool {
	matches := func(trimmed string) bool {
		return strings.HasPrefix(strings.TrimSpace(strings.TrimPrefix(trimmed, "-")), key+":")
	}
	// Upwards, up to the line opening the mapping.
	if !strings.HasPrefix(strings.TrimSpace(lines[row]), "-") {
		for i := row - 1; i >= 0; i-- {
			trimmed, _, ok := yamlLine(lines[i])
			if !ok || keyColumn(lines[i]) > col {
				continue
			}
			if keyColumn(lines[i]) < col {
				break
			}
			if matches(trimmed) {
				return true
			}
			if strings.HasPrefix(trimmed, "-") {
				break // the entry's first key
			}
		}
	}
	// Downwards, up to the next entry or the end of the mapping.
	for i := row + 1; i < len(lines); i++ {
		trimmed, _, ok := yamlLine(lines[i])
		if !ok || keyColumn(lines[i]) > col {
			continue
		}
		if keyColumn(lines[i]) < col || strings.HasPrefix(trimmed, "-") {
			break
		}
		if matches(trimmed) {
			return true
		}
	}
	return false
}

// keyColumn returns the column of the first key on a line, after any list
// marker (`  - build: .` → 4).
func keyColumn(line string) int { return len(line) - len(strings.TrimLeft(line, " \t-")) }
