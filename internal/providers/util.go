package providers

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	AnsiReset  = "\033[0m"
	AnsiRed    = "\033[31m"
	AnsiGreen  = "\033[32m"
	AnsiYellow = "\033[33m"
	AnsiCyan   = "\033[36m"
	AnsiBold   = "\033[1m"
)

// IsTTY reports whether stdout is an interactive terminal.
func IsTTY() bool {
	fi, err := os.Stdout.Stat()
	if err != nil {
		return false
	}
	return fi.Mode()&os.ModeCharDevice != 0
}

// Ansi returns the ANSI escape code when stdout is a TTY, otherwise "".
func Ansi(code string) string {
	if IsTTY() {
		return code
	}
	return ""
}

// gitlabDependencyProxyVars are the predefined GitLab CI variables that expand
// to a dependency proxy image prefix (e.g. "gitlab.example.com/group/dependency_proxy/containers").
// When used as `image: ${VAR}/alpine:3.20`, the actual image pulled is `alpine:3.20`
// from Docker Hub. Shapin strips these prefixes before resolving the image.
var gitlabDependencyProxyVars = []string{
	"${CI_DEPENDENCY_PROXY_GROUP_IMAGE_PREFIX}",
	"${CI_DEPENDENCY_PROXY_DIRECT_GROUP_IMAGE_PREFIX}",
	"$CI_DEPENDENCY_PROXY_GROUP_IMAGE_PREFIX",
	"$CI_DEPENDENCY_PROXY_DIRECT_GROUP_IMAGE_PREFIX",
}

// stripDependencyProxyPrefix removes a known GitLab dependency proxy variable
// prefix (e.g. "${CI_DEPENDENCY_PROXY_GROUP_IMAGE_PREFIX}/") from a single
// image reference string (not the whole file), returning the stripped value
// and whether a substitution occurred.
func stripDependencyProxyPrefix(imageRef string) (string, bool) {
	for _, v := range gitlabDependencyProxyVars {
		prefix := v + "/"
		if strings.HasPrefix(imageRef, prefix) {
			return imageRef[len(prefix):], true
		}
	}
	return imageRef, false
}

// Regex pattern constants — centralised so no pattern is duplicated across files.
const (
	patternSHA          = `^[0-9a-f]{40}$`
	patternDockerImage  = `(?m)^(` + patternLineBody + `image:\s+['"]?)(\$\{[A-Z0-9_]+\}/|\$[A-Z0-9_]+/)?(` + patternImageName + `):([a-zA-Z0-9_.\-]+)(['"]?)`
	patternDockerName   = `(?m)^(` + patternLineBody + `name:\s+['"]?)(\$\{[A-Z0-9_]+\}/|\$[A-Z0-9_]+/)?(` + patternImageName + `):([a-zA-Z0-9_.\-]+)(['"]?)`
	patternGLService    = `(?m)^([\t ]*-[\t ]+['"]?)()(` + patternImageName + `):([a-zA-Z0-9_.\-]+)(['"]?[\t ]*)$`
	patternDockerPinned = patternLinePrefix + `(?:(?:image|container):\s+['"]?|uses:[ \t]+['"]?docker://)(` + patternImageName + `)@(sha256:[0-9a-f]+)['"]?` + patternFlowEnd + `\s+#\s+(\S+)`
	// patternGHContainer matches the short form of a GitHub Actions job
	// container, `container: node:20` (same groups as patternDockerImage).
	patternGHContainer = `(?m)^(` + patternLineBody + `container:[ \t]+['"]?)()(` + patternImageName + `):([a-zA-Z0-9_.\-]+)(['"]?)`
	// patternGHDockerAction matches a Docker Hub action, `uses: docker://alpine:3.20`.
	patternGHDockerAction = `(?m)^(` + patternLineBody + `uses:[ \t]+['"]?docker://)()(` + patternImageName + `):([a-zA-Z0-9_.\-]+)(['"]?)`
	// patternGHUntagged matches those two forms when they name no tag nor
	// digest: they follow `latest`.
	patternGHUntagged = `(?m)^` + patternLineBody + `(?:container:[ \t]+['"]?|uses:[ \t]+['"]?docker://)(` + patternImageName + `)['"]?[ \t]*(?:#.*)?$`
	patternFromLine   = `(?m)^((?i:FROM)[ \t]+` + patternFromFlags + `)(` + patternImageName + `):([a-zA-Z0-9_.\-]+)((?:[ \t][^\n]*)?\r?(?:\n|$))`
	patternFromPinned = `(?m)^#\s+(` + patternImageName + `):([a-zA-Z0-9_.\-]+)\r?\n(?i:FROM)[ \t]+` + patternFromFlags + patternImageName + `@(sha256:[0-9a-f]+)`
	// patternImageName matches an image name, optionally prefixed by a
	// registry with a port (`registry.local:5000/app`). The port is only
	// consumed when followed by `/`, so `node:20` still splits into name/tag.
	patternImageName = `(?:[a-zA-Z0-9.\-]+:[0-9]+/)?[a-zA-Z0-9_.\-/]+`
	// patternFromFlags matches FROM flags such as `--platform=$BUILDPLATFORM `.
	patternFromFlags = `(?:--[a-zA-Z-]+=\S+[ \t]+)*`
	// patternLinePrefix matches the start of a YAML line up to a key, outside
	// any comment: a `#` is only allowed inside quotes (`name: "step #1"`) or
	// right after a non-space character (`C#`), where it starts no comment.
	// The `uses:` and `component:` patterns start with it, so commented-out
	// refs are left alone: a dead ref in a comment must not block pinning the
	// rest of the file.
	patternLineBody   = `(?:[^#"'\n]|[^\s#"'\n]#|"[^"\n]*"|'[^'\n]*'|["'])*?`
	patternLinePrefix = `(?m)^` + patternLineBody
	// patternRef matches a Git ref: it ends at a space, a comment, a closing
	// quote or the end of a flow collection (`{ uses: a/b@v4 }`).
	patternRef = `[^\s#'"{}\[\],]+`
	// patternFlowEnd matches the rest of a flow collection between a pinned
	// ref and its version comment, which Shapin writes at the end of the line
	// (`{ uses: a/b@sha, with: { x: y } } # v4.2.2`). It must start with `,`,
	// `}` or `]`, so that in block style only spaces come before the comment.
	patternFlowEnd = `(?:[ \t]*[,}\]][^#\n]*?)?`
	// The action and component patterns capture (prefix, path, ref, closing
	// quote); the prefix ends with the opening quote, if any.
	patternGHAction        = `(?m)^(` + patternLineBody + `uses:\s+['"]?)([a-zA-Z0-9_.-]+/[a-zA-Z0-9_./%-]+)@(` + patternRef + `)(['"]?)`
	patternGHPinned        = patternLinePrefix + `uses:\s+['"]?([a-zA-Z0-9_.-]+/[a-zA-Z0-9_./%-]+)@([0-9a-f]{40})['"]?` + patternFlowEnd + `\s+#\s+(\S+)`
	patternGLComponent     = `(?m)^(` + patternLineBody + `component:\s+['"]?)(\$?[a-zA-Z0-9_.\-/]+)@(` + patternRef + `)(['"]?)`
	patternGLPinned        = patternLinePrefix + `component:\s+['"]?((?:\$CI_SERVER_(?:FQDN|HOST)/)?[a-zA-Z0-9_.\-/]+)@([0-9a-f]{40})['"]?` + patternFlowEnd + `\s+#\s+(\S+)`
	patternGLInputTag      = `(?m)^(\s+[A-Z0-9_]*TAG[A-Z0-9_]*:\s+['"]?)(` + patternImageName + `):([a-zA-Z0-9_.\-]+)(['"]?\s*)$`
	patternGLMappedVersion = `(?m)^(\s*)([A-Z0-9_]+):\s+(['"]?)([A-Za-z0-9][A-Za-z0-9._\-]*)(['"]?)[^\S\n]*$`

	bearerPrefix = "Bearer "
	maxRetries   = 3
	httpTimeout  = 30 * time.Second
)

var shaRegex = regexp.MustCompile(patternSHA)

// builtinStemMappings maps common CI variable stems to their Docker Hub image.
// A stem is the variable name with a _TAG / _VERSION / _DIGEST suffix stripped,
// e.g. TF_VERSION → stem "TF" → "hashicorp/terraform".
// User-supplied tag-mappings in .shapin.json extend or override these.
var builtinStemMappings = map[string]string{
	"TF":            "hashicorp/terraform",
	"TERRAFORM":     "hashicorp/terraform",
	"NODE":          "node",
	"NODEJS":        "node",
	"TRIVY":         "aquasec/trivy",
	"JAVA":          "eclipse-temurin",
	"ALPINE":        "alpine",
	"PYTHON":        "python",
	"GO":            "golang",
	"GOLANG":        "golang",
	"RUBY":          "ruby",
	"RUST":          "rust",
	"DOTNET":        "mcr.microsoft.com/dotnet/sdk",
	"KUBECTL":       "bitnami/kubectl",
	"HELM":          "alpine/helm",
	"POSTGRES":      "postgres",
	"MYSQL":         "mysql",
	"REDIS":         "redis",
	"NGINX":         "nginx",
	"SONARQUBE":     "sonarsource/sonar-scanner-cli",
	"SONAR":         "sonarsource/sonar-scanner-cli",
	"AWS_CLI":       "amazon/aws-cli",
	"AWSCLI":        "amazon/aws-cli",
	"CURL":          "curlimages/curl",
	"GIT_CLIFF":     "orhunp/git-cliff",
	"DOCKER":        "docker",
	"DIND":          "docker",
	"KANIKO":        "gcr.io/kaniko-project/executor",
	"GRADLE":        "gradle",
	"MAVEN":         "maven",
	"MVN":           "maven",
	"PHP":           "php",
	"ELASTICSEARCH": "elasticsearch",
	"ES":            "elasticsearch",
	"MONGO":         "mongo",
	"MONGODB":       "mongo",
	"RABBITMQ":      "rabbitmq",
	"GRYPE":         "anchore/grype",
	"SEMGREP":       "semgrep/semgrep",
	"COSIGN":        "cgr.dev/chainguard/cosign",
	"PACKER":        "hashicorp/packer",
	"VAULT":         "hashicorp/vault",
	"GOLANGCI":      "golangci/golangci-lint",
	"GOLANGCI_LINT": "golangci/golangci-lint",
	"OPENTOFU":      "ghcr.io/opentofu/opentofu",
	"TOFU":          "ghcr.io/opentofu/opentofu",
	"VALKEY":        "valkey/valkey",
	"GRAFANA":       "grafana/grafana",
	"PROMETHEUS":    "prom/prometheus",
	"ALERTMANAGER":  "prom/alertmanager",
	"TRAEFIK":       "traefik",
	"CADDY":         "caddy",
	"TELEGRAF":      "telegraf",
	"BASH":          "bash",
	"SELENIUM":      "selenium/standalone-chrome",
	"SYFT":          "anchore/syft",
}

// versionMarkers are the tokens that may appear as a prefix or suffix
// (with underscore separator) in a variable name to indicate a version value.
// e.g. TF_VERSION, VERSION_TF, TF_TAG, TAG_TF → stem "TF"
var versionMarkers = []string{"VERSION", "TAG", "DIGEST"}

// extractStem strips a version marker prefix or suffix from a variable name
// and returns the upper-case stem, or "" if no marker is present.
func extractStem(key string) string {
	upper := strings.ToUpper(key)
	for _, marker := range versionMarkers {
		if strings.HasSuffix(upper, "_"+marker) {
			return upper[:len(upper)-len("_"+marker)]
		}
		if strings.HasPrefix(upper, marker+"_") {
			return upper[len(marker+"_"):]
		}
	}
	return ""
}

// toDigestKey renames a version marker in a variable name to DIGEST,
// matching the case of the original marker.
// e.g. TF_VERSION → TF_DIGEST, version_tf → digest_tf, TF_TAG → TF_DIGEST
func toDigestKey(key string) string {
	upper := strings.ToUpper(key)
	for _, marker := range versionMarkers {
		if marker == "DIGEST" {
			continue
		}
		if strings.HasSuffix(upper, "_"+marker) {
			original := key[len(key)-len(marker):]
			replacement := matchCase("DIGEST", original)
			return key[:len(key)-len(marker)] + replacement
		}
		if strings.HasPrefix(upper, marker+"_") {
			original := key[:len(marker)]
			replacement := matchCase("DIGEST", original)
			return replacement + key[len(marker):]
		}
	}
	return key
}

// matchCase returns s in lowercase if ref is all lowercase, otherwise uppercase.
func matchCase(s, ref string) string {
	if ref == strings.ToLower(ref) {
		return strings.ToLower(s)
	}
	return s
}

// isSHA returns true if the string looks like a full git SHA or docker digest.
func isSHA(s string) bool {
	return shaRegex.MatchString(s) || strings.HasPrefix(s, "sha256:")
}

// syncCache is a thread-safe string→string cache.
type syncCache struct {
	mutex sync.Mutex
	items map[string]string
}

func newSyncCache() syncCache {
	return syncCache{items: make(map[string]string)}
}

func newSyncCachePtr() *syncCache {
	c := newSyncCache()
	return &c
}

func (cache *syncCache) getOrSet(key string, fetch func() (string, error)) (string, error) {
	cache.mutex.Lock()
	cached, ok := cache.items[key]
	cache.mutex.Unlock()
	if ok {
		return cached, nil
	}
	value, err := fetch()
	if err != nil {
		return "", err
	}
	cache.mutex.Lock()
	// Check again under lock in case another goroutine raced us.
	if existing, ok := cache.items[key]; ok {
		cache.mutex.Unlock()
		return existing, nil
	}
	cache.items[key] = value
	cache.mutex.Unlock()
	return value, nil
}

// replaceMatches calls fn for each non-overlapping match of re in content.
// fn receives the submatches slice; if it returns ("", false) the original match is kept.
func replaceMatches(re *regexp.Regexp, content string, fn func(parts []string) (string, bool)) string {
	return re.ReplaceAllStringFunc(content, func(match string) string {
		parts := re.FindStringSubmatch(match)
		if len(parts) == 0 {
			return match
		}
		if replacement, ok := fn(parts); ok {
			return replacement
		}
		return match
	})
}

// unstableBranchExact are well-known branch names matched exactly.
var unstableBranchExact = map[string]bool{
	"main": true, "master": true, "develop": true, "development": true,
}

// unstableBranchPrefixes are branch prefixes matched with a slash separator,
// e.g. "feat/my-feature", "fix/issue-123", "hotfix/urgent".
var unstableBranchPrefixes = []string{"feat/", "fix/", "bug/", "hotfix/", "feature/", "bugfix/", "release/"}

// isUnstableBranch returns true if ref looks like a mutable branch name.
func isUnstableBranch(ref string) bool {
	lower := strings.ToLower(ref)
	if unstableBranchExact[lower] {
		return true
	}
	for _, prefix := range unstableBranchPrefixes {
		if strings.HasPrefix(lower, prefix) {
			return true
		}
	}
	return false
}

// warnBranchRef prints a red warning when a ref resolves to a known branch name.
func warnBranchRef(provider, action, ref string) {
	fmt.Fprintf(os.Stderr, "%s%sWARNING: %s@%s is a branch ref — the pinned SHA will become stale. Use a tag instead.%s\n",
		Ansi(AnsiBold), Ansi(AnsiRed), action, ref, Ansi(AnsiReset))
}

// warnDrift appends a drift warning to warns.
func warnDrift(kind, ref, tag, pinnedSHA, currentSHA string, warns *[]string) {
	*warns = append(*warns, fmt.Sprintf("%s%sWARNING: %s@%s has drifted — %s was mutated!%s\n  pinned:  %s\n  current: %s\n  → update this ref manually",
		Ansi(AnsiBold), Ansi(AnsiYellow), ref, tag, kind, Ansi(AnsiReset), pinnedSHA, currentSHA))
}

// tagOnlyActions lists repositories whose actions/reusable workflows must be
// referenced by their semver tag and break when pinned to a commit SHA.
// slsa-github-generator uses the ref to fetch and verify its own builder;
// OpenSSF Scorecard's Pinned-Dependencies check exempts it for this reason.
var tagOnlyActions = map[string]bool{
	"slsa-framework/slsa-github-generator": true,
}

// isTagOnlyAction reports whether repoPath ("owner/repo") must keep a tag ref.
func isTagOnlyAction(repoPath string) bool {
	return tagOnlyActions[strings.ToLower(repoPath)]
}

// isVersionAlias reports whether tag names a release series rather than one
// release: `v4` or `v4.1`. Such a tag moves on every release of the series,
// so a pinned SHA that no longer matches it has not drifted.
func isVersionAlias(tag string) bool {
	v, ok := parseVersion(tag)
	return ok && len(v.nums) < 3
}

// preciseTag returns the full version tag (`v4.2.2`) of the release that the
// alias (`v4`) points to: the highest `vX.Y.Z` of that series on commit sha.
// The alias itself is returned when it is not an alias or no listed tag
// matches, so that the version comment stays what the user wrote.
func preciseTag(alias, sha string, tags []remoteTag) string {
	series, ok := parseVersion(alias)
	if !ok || len(series.nums) == 3 {
		return alias
	}
	best, bestV := alias, version{}
	for _, t := range tags {
		v, ok := parseVersion(t.name)
		if !ok || t.sha != sha || len(v.nums) != 3 || v.prefix != series.prefix || !inSeries(v, series) {
			continue
		}
		if best == alias || bestV.less(v) {
			best, bestV = t.name, v
		}
	}
	return best
}

// inSeries reports whether v belongs to the series s (v4.2.2 to v4 or v4.2).
func inSeries(v, s version) bool {
	for i, n := range s.nums {
		if v.nums[i] != n {
			return false
		}
	}
	return true
}

// versionComment returns the tag written after a newly pinned SHA: the full
// version behind an alias when the tag listing shows it, so that drift
// checks compare against a release that is not meant to move. The result is
// cached per ref; a listing that fails leaves the alias.
func versionComment(cache *syncCache, key, ref, sha string, list func() ([]remoteTag, error)) string {
	if list == nil || !isVersionAlias(ref) {
		return ref
	}
	tag, err := cache.getOrSet("precise:"+key+"@"+ref, func() (string, error) {
		tags, err := list()
		if err != nil {
			return "", err
		}
		return preciseTag(ref, sha, tags), nil
	})
	if err != nil {
		return ref
	}
	return tag
}

// quotesMatch reports whether a match opened and closed with the same quote
// (or none): prefix ends with the opening quote, if any.
func quotesMatch(prefix, closing string) bool {
	opening := ""
	if n := len(prefix); n > 0 && (prefix[n-1] == '"' || prefix[n-1] == '\'') {
		opening = prefix[n-1:]
	}
	return opening == closing
}

// commentOffset returns where the version comment of a ref ending at end
// goes. A YAML comment runs to the end of the line, so when the line goes on
// after the ref (`{ uses: a/b@v4, name: x }`), the comment is placed at the
// end of that content, before any comment already there, instead of right
// after the ref where it would swallow the rest of the line.
func commentOffset(content string, end int) int {
	lineEnd := strings.IndexByte(content[end:], '\n')
	if lineEnd < 0 {
		lineEnd = len(content) - end
	}
	rest := strings.TrimSuffix(content[end:end+lineEnd], "\r")
	code := rest
	var quote byte
	for i := 0; i < len(rest); i++ {
		switch c := rest[i]; {
		case quote != 0:
			if c == quote {
				quote = 0
			}
		case c == '"' || c == '\'':
			quote = c
		case c == '#' && (i == 0 || rest[i-1] == ' ' || rest[i-1] == '\t'):
			code = rest[:i]
			i = len(rest)
		}
	}
	code = strings.TrimRight(code, " \t")
	return end + len(code)
}

// edit replaces content[start:end] with text; start == end inserts text.
type edit struct {
	start, end int
	text       string
}

// applyEdits applies non-overlapping edits, given in any order. Insertions
// at the same offset keep their order.
func applyEdits(content string, edits []edit) string {
	sort.SliceStable(edits, func(i, j int) bool { return edits[i].start < edits[j].start })
	var b strings.Builder
	last := 0
	for _, e := range edits {
		if e.start < last {
			continue // overlaps a previous edit
		}
		b.WriteString(content[last:e.start])
		b.WriteString(e.text)
		last = e.end
	}
	b.WriteString(content[last:])
	return b.String()
}

// pinEdits returns the edits pinning a ref that ends at end: replacement
// replaces content[start:end], and the version comment is added where
// commentOffset puts it.
func pinEdits(content string, start, end int, replacement, comment string) []edit {
	at := commentOffset(content, end)
	if at == end {
		return []edit{{start, end, replacement + " # " + comment}}
	}
	return []edit{{start, end, replacement}, {at, at, " # " + comment}}
}

// actionPinner pins `uses: owner/repo@tag` refs to their SHAs using a shared cache.
// It is used by both the GitHub and Forgejo resolvers which share the same regex and
// output format, differing only in their fetch function and error prefix.
type actionPinner struct {
	name    string // used in error messages, e.g. "GitHub", "Forgejo"
	cache   *syncCache
	resolve func(repo, ref string) (string, error)
	list    func(repo string) ([]remoteTag, error) // tags of a repository; nil: comments keep the ref
	aliases bool                                   // report refs left on a tag that moves
}

// A branch ref that cannot be resolved is not fatal (the branch may simply
// not exist on that repository), but it is reported in warns: the ref stays
// unpinned, and --check must not pass it as if it were.
func (ap *actionPinner) pin(content string, warns *[]string) (string, error) {
	var (
		resolveErr error
		edits      []edit
	)
	for _, loc := range githubActionRegex.FindAllStringSubmatchIndex(content, -1) {
		parts := submatches(content, loc)
		replacement, comment, ok := ap.pinMatch(parts, warns, &resolveErr)
		if resolveErr != nil {
			return content, resolveErr
		}
		if ok {
			edits = append(edits, pinEdits(content, loc[0], loc[1], replacement, comment)...)
		}
	}
	return applyEdits(content, edits), nil
}

// submatches returns the groups of a match given by its indices ("" for a
// group that did not participate).
func submatches(content string, loc []int) []string {
	parts := make([]string, len(loc)/2)
	for i := range parts {
		if loc[2*i] >= 0 {
			parts[i] = content[loc[2*i]:loc[2*i+1]]
		}
	}
	return parts
}

// pinMatch resolves one `uses:` match: it returns the pinned text and the
// version comment, or ok=false to leave the match as is. A fatal resolution
// error is stored in resolveErr.
func (ap *actionPinner) pinMatch(parts []string, warns *[]string, resolveErr *error) (replacement, comment string, ok bool) {
	prefix, action, ref, closing := parts[1], parts[2], parts[3], parts[4]
	if !quotesMatch(prefix, closing) || isSHA(ref) || isTagOnlyAction(actionRepoPath(action)) {
		return "", "", false
	}
	if isUnstableBranch(ref) {
		warnBranchRef(ap.name, action, ref)
	}
	repoPath := actionRepoPath(action)
	sha, err := ap.cache.getOrSet(repoPath+"@"+ref, func() (string, error) {
		return ap.resolve(repoPath, ref)
	})
	if err != nil {
		if isUnstableBranch(ref) {
			*warns = append(*warns, notPinnedMessage(fmt.Sprintf("%s: %s@%s", ap.name, repoPath, ref), err))
			return "", "", false
		}
		*resolveErr = fmt.Errorf("%s: %s@%s: %w", ap.name, repoPath, ref, err)
		return "", "", false
	}
	var list func() ([]remoteTag, error)
	if ap.list != nil {
		list = func() ([]remoteTag, error) { return ap.list(repoPath) }
	}
	comment = versionComment(ap.cache, repoPath, ref, sha, list)
	if ap.aliases && isGitAlias(comment) {
		warnAlias(warns, repoPath+"@"+ref, "")
	}
	return prefix + action + "@" + sha + closing, comment, true
}

// driftChecker checks already-pinned refs for SHA drift.
// Use checkAll to scan content for all matches of pinnedRegex and warn for any
// whose current SHA no longer matches the pinned one.
type driftChecker struct {
	// pinnedRegex must have 3 capture groups: (ref, pinnedSHA, tag)
	pinnedRegex *regexp.Regexp
	// kind is a human-readable label used in the warning message (e.g. "tag", "image")
	kind string
	// resolve fetches the current SHA for the given ref and tag
	resolve func(ref, tag string) (string, error)
	// repoPath optionally transforms the ref before passing it to resolve
	repoPath func(ref string) string
	// tagOf optionally extracts the tag from the version comment
	tagOf func(ref, comment string) string
	// moves optionally reports tags that are expected to point to new
	// commits or digests over time (`v4`, `alpine:3`): they are not checked.
	moves func(tag string) bool
	// visit, if set, is called for every pinned ref (alias reports).
	visit func(ref, tag, pinned string)
	// rebuilt reports a changed image digest as a notice, not a warning:
	// image tags are rebuilt under the same name.
	rebuilt bool
}

// checkAll scans content for pinned refs and warns about any that have drifted.
func (d *driftChecker) checkAll(content string, warns *[]string) {
	for _, parts := range d.pinnedRegex.FindAllStringSubmatch(content, -1) {
		ref, pinnedSHA, tag := parts[1], parts[2], parts[3]
		if d.tagOf != nil {
			tag = d.tagOf(ref, tag)
		}
		if d.visit != nil {
			d.visit(ref, tag, pinnedSHA)
		}
		if d.moves != nil && d.moves(tag) {
			continue
		}
		lookupRef := ref
		if d.repoPath != nil {
			lookupRef = d.repoPath(ref)
		}
		currentSHA, err := d.resolve(lookupRef, tag)
		if err != nil {
			continue
		}
		switch {
		case currentSHA == pinnedSHA:
		case d.rebuilt:
			noteRebuilt(ref, tag, pinnedSHA, currentSHA)
		default:
			warnDrift(d.kind, ref, tag, pinnedSHA, currentSHA, warns)
		}
	}
}

// cachedResolver wraps a (ref, tag) resolver so that lookups share the given
// cache, using the same "<prefix><ref>@<tag>" keys as the pinning code. This
// lets drift checks of already-pinned refs reuse (and populate) the cache
// instead of issuing one uncached API call per pinned ref.
func cachedResolver(cache *syncCache, prefix string, fetch func(ref, tag string) (string, error)) func(ref, tag string) (string, error) {
	return func(ref, tag string) (string, error) {
		return cache.getOrSet(prefix+ref+"@"+tag, func() (string, error) {
			return fetch(ref, tag)
		})
	}
}

// actionRepoPath extracts "owner/repo" from an action path like "owner/repo/subdir".
func actionRepoPath(action string) string {
	return strings.Join(strings.SplitN(action, "/", 3)[:2], "/")
}

// newHTTPClient returns an http.Client with a sensible default timeout.
func newHTTPClient() *http.Client {
	return &http.Client{Timeout: httpTimeout}
}

// matchesAny returns true if s equals any element in the list.
func matchesAny(s string, list []string) bool {
	for _, v := range list {
		if s == v {
			return true
		}
	}
	return false
}

func isYAML(name string) bool {
	return strings.HasSuffix(name, ".yml") || strings.HasSuffix(name, ".yaml")
}

func slashDir(path string) string {
	return filepath.ToSlash(filepath.Dir(path))
}

func slashBase(path string) string {
	return filepath.Base(path)
}

// doWithRetry executes the request, retrying on 429 (rate limited) or 503
// up to maxRetries times, honouring Retry-After and X-RateLimit-Reset headers.
func doWithRetry(client *http.Client, req *http.Request) (*http.Response, error) {
	if req.URL == nil {
		return nil, fmt.Errorf("request URL is nil")
	}
	host := req.URL.Hostname()
	if req.URL.Scheme != "https" && host != "127.0.0.1" && host != "localhost" {
		return nil, fmt.Errorf("only HTTPS requests are allowed, got: %s", req.URL)
	}
	for attempt := range maxRetries + 1 {
		// Clone the request on retries so the body can be re-sent if needed.
		r := req
		if attempt > 0 {
			r = req.Clone(req.Context())
		}

		resp, err := client.Do(r) // #nosec G704 — URL scheme validated above (https only)
		if err != nil {
			return nil, err
		}

		if resp.StatusCode != http.StatusTooManyRequests && resp.StatusCode != http.StatusServiceUnavailable {
			return resp, nil
		}

		if err := resp.Body.Close(); err != nil {
			return nil, fmt.Errorf("closing response body: %w", err)
		}

		if attempt == maxRetries {
			return nil, fmt.Errorf("rate limited after %d retries (HTTP %d)", maxRetries, resp.StatusCode)
		}

		delay := retryDelay(resp)
		time.Sleep(delay)
	}
	// unreachable
	return nil, fmt.Errorf("unexpected retry loop exit")
}

const maxRetryDelay = 10 * time.Minute

// retryDelay returns how long to wait before the next attempt.
// It reads Retry-After (seconds or HTTP-date) and X-RateLimit-Reset (unix timestamp).
func retryDelay(resp *http.Response) time.Duration {
	const fallback = 60 * time.Second
	if d, ok := parseRetryAfter(resp.Header.Get("Retry-After")); ok {
		return d
	}
	if d, ok := parseRateLimitReset(resp.Header.Get("X-RateLimit-Reset")); ok {
		return d
	}
	return fallback
}

func parseRetryAfter(h string) (time.Duration, bool) {
	if h == "" {
		return 0, false
	}
	if secs, err := strconv.Atoi(h); err == nil {
		d := time.Duration(secs) * time.Second
		if d > maxRetryDelay {
			d = maxRetryDelay
		}
		return d, true
	}
	if t, err := http.ParseTime(h); err == nil {
		if d := time.Until(t); d > 0 {
			return min(d, maxRetryDelay), true
		}
	}
	return 0, false
}

func parseRateLimitReset(h string) (time.Duration, bool) {
	if h == "" {
		return 0, false
	}
	if unix, err := strconv.ParseInt(h, 10, 64); err == nil {
		if d := time.Until(time.Unix(unix, 0)); d > 0 {
			return min(d, maxRetryDelay), true
		}
	}
	return 0, false
}

// Values received from remote servers are written into the scanned files, so
// they must match these formats exactly: anything else (quotes, spaces, shell
// syntax, newlines) is rejected.
var (
	commitSHARegex   = regexp.MustCompile(`^[0-9a-f]{40}(?:[0-9a-f]{24})?$`) // SHA-1, or SHA-256 object format
	imageDigestRegex = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
)

// checkedCommitSHA validates a commit SHA returned by a remote server.
func checkedCommitSHA(sha string, err error) (string, error) {
	if err != nil {
		return "", err
	}
	if !commitSHARegex.MatchString(sha) {
		return "", fmt.Errorf("server returned an invalid commit SHA %s", quoteUntrusted(sha))
	}
	return sha, nil
}

// quoteUntrusted quotes (escaping control characters, so terminal escape
// sequences are not interpreted) and truncates a value received from a
// remote server, for use in an error message.
func quoteUntrusted(s string) string {
	const maxLen = 80
	if len(s) > maxLen {
		s = s[:maxLen] + "..."
	}
	return fmt.Sprintf("%q", s)
}
