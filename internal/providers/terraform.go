package providers

import (
	"bufio"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
)

const (
	terraformExt = ".tf"
	// maxRefsAdvertisement caps how much of a ref advertisement is read.
	maxRefsAdvertisement = 64 << 20
	gitUploadPackService = "git-upload-pack"
)

// hclLinePrefix matches what may precede `source =` on a line: plain text
// and complete quoted strings (e.g. `module "x" {`), but no `#`, `//` or
// `/*` comment marker outside a string.
const hclLinePrefix = `(?:[^"#/\n]|"[^"\n]*")*?`

var (
	// terraformSourceRegex matches a module `source = "..."` attribute and
	// captures (prefix, source, closing quote, rest of line). The attribute may follow other
	// text on the line (single-line blocks: `module "x" { source = "..." }`),
	// but not a comment marker or a string, so commented-out lines (`#`, `//`)
	// are never rewritten.
	terraformSourceRegex = regexp.MustCompile(`(?m)^(` + hclLinePrefix + `\bsource[ \t]*=[ \t]*")([^"\n]+)(")([^\n]*)`)
	// terraformPinnedRegex matches an already-pinned source followed by its
	// tag comment, either `# tag` / `// tag` or `/* tag */`, and captures
	// (source, line-comment tag, block-comment tag).
	terraformPinnedRegex = regexp.MustCompile(`(?m)^` + hclLinePrefix + `\bsource[ \t]*=[ \t]*"([^"\n]+)"[ \t]*(?:(?:#|//)[ \t]*(\S+)|/\*[ \t]*(\S+?)[ \t]*\*/)`)
)

// gitCredential is HTTP basic auth used for one git host.
type gitCredential struct {
	user, token string
}

type terraformResolver struct {
	client      *http.Client
	credentials map[string]gitCredential // host → credential
	cache       *syncCache               // "<repoURL>@<ref>" → sha
	refsMu      sync.Mutex
	refs        map[string]map[string]string // repoURL → advertised refs
	update      *UpdatePolicy                // nil: updates disabled
	aliases     bool                         // report refs on tags that move (--fail-on-alias)
}

// NewTerraformResolver returns a provider that pins Git module sources in
// Terraform files (`source = "git::https://...?ref=v1.2.0"`) to commit SHAs.
// Tokens are only sent to their own host: the GitHub token to github.com, the
// GitLab token to the GitLab host and the Forgejo token to the Forgejo host.
func NewTerraformResolver(githubToken, gitlabHost, gitlabToken, forgejoHost, forgejoToken string) *terraformResolver {
	if gitlabHost == "" {
		gitlabHost = defaultGitLabHost
	}
	if forgejoHost == "" {
		forgejoHost = DefaultForgejoHost
	}
	creds := make(map[string]gitCredential)
	addCredential(creds, "https://github.com", "x-access-token", githubToken)
	addCredential(creds, gitlabHost, "oauth2", gitlabToken)
	addCredential(creds, forgejoHost, "oauth2", forgejoToken)
	return &terraformResolver{
		client:      newHTTPClient(),
		credentials: creds,
		cache:       newSyncCachePtr(),
		refs:        make(map[string]map[string]string),
	}
}

func addCredential(creds map[string]gitCredential, hostURL, user, token string) {
	if token == "" || hostURL == "" {
		return
	}
	u, err := url.Parse(hostURL)
	if err != nil || u.Hostname() == "" {
		return
	}
	creds[strings.ToLower(u.Hostname())] = gitCredential{user: user, token: token}
}

func (r *terraformResolver) Name() string { return "Terraform" }

func (r *terraformResolver) IsMatch(relPath string) bool {
	if strings.HasPrefix(relPath, ".terraform/") || strings.Contains(relPath, "/.terraform/") {
		return false // downloaded module copies, not user code
	}
	return strings.HasSuffix(slashBase(relPath), terraformExt)
}

// Resolve pins Git module sources. Module refs are refs, so they follow
// pinActions; Terraform files contain no Docker image references.
func (r *terraformResolver) Resolve(content string, pinActions, _ bool) (string, []string, error) {
	if !pinActions {
		return content, nil, nil
	}
	var warns []string
	r.warnIfDrifted(content, &warns)
	content = r.pinSources(content, &warns)
	if r.update != nil {
		content = r.updateSources(content, &warns)
	}
	return content, warns, nil
}

func (r *terraformResolver) pinSources(content string, warns *[]string) string {
	return replaceMatches(terraformSourceRegex, content, func(parts []string) (string, bool) {
		prefix, source, quote, rest := parts[1], parts[2], parts[3], parts[4]
		src, ok := parseGitModuleSource(source)
		if !ok || src.ref == "" || shaRegex.MatchString(src.ref) {
			return "", false
		}
		if isUnstableBranch(src.ref) {
			warnBranchRef("Terraform", src.repoURL, src.ref)
		}
		sha, err := r.resolveRef(src.repoURL, src.ref)
		if err != nil {
			*warns = append(*warns, fmt.Sprintf("terraform module %s?ref=%s: %v", src.repoURL, src.ref, err))
			return "", false
		}
		pinned := source[:src.refStart] + sha + source[src.refEnd:]
		tag := versionComment(r.cache, "module:"+src.repoURL, src.ref, sha, func() ([]remoteTag, error) {
			return r.terraformTags(src.repoURL)
		})
		if r.aliases && isGitAlias(tag) {
			warnAlias(warns, terraformModuleName(src.repoURL)+"?ref="+src.ref, "")
		}
		return prefix + pinned + quote + refComment(tag, rest) + rest, true
	})
}

// refComment returns the comment recording ref after a pinned source. A `#`
// comment runs to the end of the line, so when code follows the attribute on
// the same line (e.g. `module "x" { source = "..." }`) a `/* */` block
// comment is used instead to keep the closing brace.
func refComment(ref, rest string) string {
	trimmed := strings.TrimSpace(rest)
	if trimmed == "" || strings.HasPrefix(trimmed, "#") || strings.HasPrefix(trimmed, "//") {
		return " # " + ref
	}
	return " /* " + ref + " */"
}

// warnIfDrifted re-resolves the tag recorded next to already-pinned sources
// and warns when it no longer points to the pinned SHA.
func (r *terraformResolver) warnIfDrifted(content string, warns *[]string) {
	for _, parts := range terraformPinnedRegex.FindAllStringSubmatch(content, -1) {
		src, ok := parseGitModuleSource(parts[1])
		tag := parts[2]
		if tag == "" {
			tag = parts[3]
		}
		if !ok || !shaRegex.MatchString(src.ref) {
			continue
		}
		if isGitAlias(tag) {
			if r.aliases {
				release := versionComment(r.cache, "module:"+src.repoURL, tag, src.ref, func() ([]remoteTag, error) {
					return r.terraformTags(src.repoURL)
				})
				if release == tag {
					release = ""
				}
				warnAlias(warns, terraformModuleName(src.repoURL)+"?ref="+tag, release)
			}
			continue // moves to new releases: not drift
		}
		current, err := r.resolveRef(src.repoURL, tag)
		if err != nil {
			continue
		}
		if current != src.ref {
			warnDrift("tag", src.repoURL, tag, src.ref, current, warns)
		}
	}
}

func (r *terraformResolver) resolveRef(repoURL, ref string) (string, error) {
	return r.cache.getOrSet(repoURL+"@"+ref, func() (string, error) {
		refs, err := r.advertisedRefs(repoURL)
		if err != nil {
			return "", err
		}
		// Peeled annotated tags first, then lightweight tags, then branches.
		for _, name := range []string{"refs/tags/" + ref + "^{}", "refs/tags/" + ref, "refs/heads/" + ref} {
			if sha, ok := refs[name]; ok {
				return checkedCommitSHA(sha, nil)
			}
		}
		return "", fmt.Errorf("ref %q not found", ref)
	})
}

// advertisedRefs lists the refs of a remote repository using the Git smart
// HTTP protocol (the request `git ls-remote` makes), so no git binary and no
// forge-specific API is needed.
func (r *terraformResolver) advertisedRefs(repoURL string) (map[string]string, error) {
	r.refsMu.Lock()
	cached, ok := r.refs[repoURL]
	r.refsMu.Unlock()
	if ok {
		return cached, nil
	}

	req, err := http.NewRequest("GET", repoURL+"/info/refs?service="+gitUploadPackService, nil)
	if err != nil {
		return nil, err
	}
	// Some servers only speak the smart protocol to git clients.
	req.Header.Set("User-Agent", "git/2.47.0 (shapin)")
	if cred, ok := r.credentials[strings.ToLower(req.URL.Hostname())]; ok {
		req.SetBasicAuth(cred.user, cred.token)
	}
	resp, err := doWithRetry(r.client, req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	refs, err := parseRefAdvertisement(io.LimitReader(resp.Body, maxRefsAdvertisement))
	if err != nil {
		return nil, err
	}

	r.refsMu.Lock()
	r.refs[repoURL] = refs
	r.refsMu.Unlock()
	return refs, nil
}

// parseRefAdvertisement parses a smart HTTP `info/refs` response (pkt-line
// format) into a ref name → SHA map.
func parseRefAdvertisement(body io.Reader) (map[string]string, error) {
	br := bufio.NewReader(body)
	refs := make(map[string]string)
	sawService := false
	for {
		var lenHex [4]byte
		if _, err := io.ReadFull(br, lenHex[:]); err != nil {
			if err == io.EOF && sawService {
				return refs, nil
			}
			return nil, fmt.Errorf("reading ref advertisement: %w", err)
		}
		n, err := strconv.ParseUint(string(lenHex[:]), 16, 16)
		if err != nil {
			return nil, fmt.Errorf("not a git smart HTTP response")
		}
		if n == 0 { // flush-pkt
			if sawService && len(refs) > 0 {
				return refs, nil
			}
			continue
		}
		if n < 4 {
			return nil, fmt.Errorf("invalid pkt-line length %d", n)
		}
		line := make([]byte, n-4)
		if _, err := io.ReadFull(br, line); err != nil {
			return nil, fmt.Errorf("reading ref advertisement: %w", err)
		}
		text := strings.TrimSuffix(string(line), "\n")
		if strings.HasPrefix(text, "# service=") {
			sawService = true
			continue
		}
		if i := strings.IndexByte(text, 0); i >= 0 {
			text = text[:i] // strip capabilities on the first ref
		}
		sha, name, ok := strings.Cut(text, " ")
		if ok && shaRegex.MatchString(sha) {
			refs[name] = sha
		}
	}
}

// gitModuleSource describes a Git module source address.
type gitModuleSource struct {
	repoURL          string // HTTPS clone URL used for ref lookup
	ref              string // value of the ?ref= query parameter ("" if absent)
	refStart, refEnd int    // byte offsets of the ref value in the source string
}

var scpLikeRegex = regexp.MustCompile(`^([A-Za-z0-9_.\-]+)@([A-Za-z0-9.\-]+):(.+)$`)

// parseGitModuleSource recognises the Terraform module source forms that are
// fetched with Git: `git::<url>`, the `github.com/...` and `bitbucket.org/...`
// shorthands, and scp-like `git@host:path`. Registry addresses, local paths
// and HTTP archives return ok=false.
func parseGitModuleSource(source string) (gitModuleSource, bool) {
	s := source
	offset := 0
	forcedGit := strings.HasPrefix(s, "git::")
	if forcedGit {
		s, offset = s[len("git::"):], len("git::")
	}

	base, query, hasQuery := strings.Cut(s, "?")
	src := gitModuleSource{}
	if hasQuery {
		pos := offset + len(base) + 1
		for _, param := range strings.Split(query, "&") {
			if v, ok := strings.CutPrefix(param, "ref="); ok {
				src.ref, src.refStart, src.refEnd = v, pos+len("ref="), pos+len(param)
			}
			pos += len(param) + 1
		}
	}

	host, path, ok := splitGitAddress(base, forcedGit)
	if !ok {
		return gitModuleSource{}, false
	}
	// Drop a `//subdir` suffix: it selects a directory inside the repository.
	if i := strings.Index(path, "//"); i >= 0 {
		path = path[:i]
	}
	path = strings.Trim(path, "/")
	if path == "" {
		return gitModuleSource{}, false
	}
	if !strings.HasSuffix(path, ".git") {
		path += ".git"
	}
	src.repoURL = "https://" + host + "/" + path
	return src, true
}

// splitGitAddress returns the host and repository path of a Git address.
func splitGitAddress(base string, forcedGit bool) (host, path string, ok bool) {
	if m := scpLikeRegex.FindStringSubmatch(base); m != nil && !strings.Contains(base, "://") {
		return m[2], m[3], true
	}
	if scheme, rest, found := strings.Cut(base, "://"); found {
		if !forcedGit {
			return "", "", false // plain https:// is an HTTP archive, not Git
		}
		hostPart, path, _ := strings.Cut(rest, "/")
		if i := strings.LastIndexByte(hostPart, '@'); i >= 0 {
			hostPart = hostPart[i+1:] // drop user info
		}
		if !strings.EqualFold(scheme, "https") {
			// An ssh port does not apply to the HTTPS lookup; an https one
			// (`git::https://host:8443/…`) is where the server listens.
			if h, _, err := splitHostPort(hostPart); err == nil {
				hostPart = h
			}
		}
		return hostPart, path, hostPart != ""
	}
	for _, shorthand := range []string{"github.com/", "bitbucket.org/"} {
		if strings.HasPrefix(base, shorthand) {
			return strings.TrimSuffix(shorthand, "/"), base[len(shorthand):], true
		}
	}
	return "", "", false
}

func splitHostPort(hostport string) (host, port string, err error) {
	if !strings.Contains(hostport, ":") {
		return hostport, "", nil
	}
	h, p, found := strings.Cut(hostport, ":")
	if !found || h == "" {
		return "", "", fmt.Errorf("invalid host %q", hostport)
	}
	return h, p, nil
}

// setClient allows tests to inject a fake HTTP client.
func (r *terraformResolver) setClient(c *http.Client) { r.client = c }
