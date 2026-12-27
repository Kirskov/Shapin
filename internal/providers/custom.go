package providers

import (
	"fmt"
	"net/http"
	"regexp"
	"strings"

	"github.com/Kirskov/Shapin/internal/contract"
)

// User-defined providers configured in .shapin.json:
//   - custom-files read extra files with a built-in format;
//   - custom-patterns pin images captured by a user regex in any file.

const (
	// imageGroup is the named group a custom pattern must define.
	imageGroup = "image"
	// maxImageNameLength is the Docker limit on the length of an image name.
	maxImageNameLength = 255
)

// A user regex can capture anything, so captured values are validated
// against the Docker reference grammar (github.com/distribution/reference):
// optional domain[:port], lowercase path components, and a tag.
const (
	refDomainComponent = `(?:[a-zA-Z0-9]|[a-zA-Z0-9][a-zA-Z0-9-]*[a-zA-Z0-9])`
	refDomain          = refDomainComponent + `(?:\.` + refDomainComponent + `)*(?::[0-9]+)?`
	refPathComponent   = `[a-z0-9]+(?:(?:[._]|__|-+)[a-z0-9]+)*`
)

var (
	customImageNameRegex = regexp.MustCompile(`^(?:` + refDomain + `/)?` + refPathComponent + `(?:/` + refPathComponent + `)*$`)
	customTagRegex       = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9_.-]{0,127}$`)
)

// CompileGlob turns a file glob into a regexp matched against slash-separated
// paths relative to the scan root:
//   - `*` matches within a path segment, `?` one character, `**` any number
//     of segments (`ci/**/*.yml` matches ci/a.yml and ci/x/y/a.yml);
//   - a glob without `/` matches the file name at any depth (`Makefile`).
func CompileGlob(glob string) (*regexp.Regexp, error) {
	if glob == "" {
		return nil, fmt.Errorf("empty glob")
	}
	if strings.HasPrefix(glob, "/") {
		return nil, fmt.Errorf("glob %q must be relative to the scan root", glob)
	}
	var b strings.Builder
	b.WriteString("^")
	if !strings.Contains(glob, "/") {
		b.WriteString("(?:.*/)?")
	}
	for i := 0; i < len(glob); i++ {
		switch c := glob[i]; {
		case strings.HasPrefix(glob[i:], "**/"):
			b.WriteString("(?:.*/)?")
			i += 2
		case strings.HasPrefix(glob[i:], "**"):
			b.WriteString(".*")
			i++
		case c == '*':
			b.WriteString("[^/]*")
		case c == '?':
			b.WriteString("[^/]")
		default:
			b.WriteString(regexp.QuoteMeta(string(c)))
		}
	}
	b.WriteString("$")
	return regexp.Compile(b.String())
}

// customFileProvider reads the files matching a glob with a built-in provider.
type customFileProvider struct {
	glob  *regexp.Regexp
	inner contract.Provider
}

// NewCustomFileProvider returns a provider handling the files that match glob
// with the given built-in provider.
func NewCustomFileProvider(glob string, inner contract.Provider) (contract.Provider, error) {
	re, err := CompileGlob(glob)
	if err != nil {
		return nil, err
	}
	return &customFileProvider{glob: re, inner: inner}, nil
}

func (p *customFileProvider) Name() string                { return p.inner.Name() }
func (p *customFileProvider) IsMatch(relPath string) bool { return p.glob.MatchString(relPath) }
func (p *customFileProvider) Resolve(content string, pinActions, pinImages bool) (string, []string, error) {
	return p.inner.Resolve(content, pinActions, pinImages)
}

// patternResolver pins the images captured by user regexes in the files that
// match a glob. An image `name:tag` is rewritten to `name:tag@sha256:...`:
// a valid reference everywhere Docker references are accepted, which needs
// no comment (not every file format has one) and keeps the tag readable.
type patternResolver struct {
	glob     *regexp.Regexp
	patterns []*regexp.Regexp
	docker   *dockerResolver
}

// NewPatternResolver returns a provider for the given file glob and image
// regexes. Each regex must define a named group `(?P<image>...)`.
func NewPatternResolver(glob string, patterns []string) (*patternResolver, error) {
	g, err := CompileGlob(glob)
	if err != nil {
		return nil, err
	}
	r := &patternResolver{glob: g, docker: newDockerResolver()}
	for _, p := range patterns {
		re, err := regexp.Compile(p)
		if err != nil {
			return nil, fmt.Errorf("invalid image pattern %q: %w", p, err)
		}
		if re.SubexpIndex(imageGroup) < 0 {
			return nil, fmt.Errorf("image pattern %q has no (?P<%s>...) group", p, imageGroup)
		}
		r.patterns = append(r.patterns, re)
	}
	return r, nil
}

func (r *patternResolver) Name() string                { return "Custom pattern" }
func (r *patternResolver) IsMatch(relPath string) bool { return r.glob.MatchString(relPath) }

// UseRegistryCredentials enables authenticated registry access.
func (r *patternResolver) UseRegistryCredentials(c *RegistryCredentials) { r.docker.creds = c }

func (r *patternResolver) setClient(c *http.Client) { r.docker.client = c }

func (r *patternResolver) Resolve(content string, _, pinImages bool) (string, []string, error) {
	if !pinImages {
		return content, nil, nil
	}
	var warns []string
	for _, re := range r.patterns {
		content = r.pinMatches(re, content, &warns)
	}
	return content, warns, nil
}

// pinMatches rewrites the image group of every match of re.
func (r *patternResolver) pinMatches(re *regexp.Regexp, content string, warns *[]string) string {
	group := re.SubexpIndex(imageGroup)
	var b strings.Builder
	last := 0
	for _, loc := range re.FindAllStringSubmatchIndex(content, -1) {
		start, end := loc[2*group], loc[2*group+1]
		if start < 0 || start < last {
			continue // group did not participate, or overlaps a previous rewrite
		}
		b.WriteString(content[last:start])
		b.WriteString(r.pinRef(content[start:end], warns))
		last = end
	}
	b.WriteString(content[last:])
	return b.String()
}

// pinRef returns the pinned form of an image reference, or ref unchanged
// (with a warning when something needs attention).
func (r *patternResolver) pinRef(ref string, warns *[]string) string {
	if strings.ContainsAny(ref, "${}") {
		return ref // variable: resolved at runtime, nothing to pin
	}
	nameTag, pinned, isPinned := strings.Cut(ref, "@")
	name, tag := splitImageTag(nameTag)
	// The captured value comes from the scanned file: validate every part
	// before using it in a request, a warning or the rewritten file.
	if len(name) > maxImageNameLength || !customImageNameRegex.MatchString(name) || (tag != "" && !customTagRegex.MatchString(tag)) ||
		(isPinned && !imageDigestRegex.MatchString(pinned)) {
		*warns = append(*warns, fmt.Sprintf("custom pattern: %s is not an image reference", quoteUntrusted(ref)))
		return ref
	}
	switch {
	case tag == "" && isPinned:
		return ref // name@digest: pinned, no tag to check drift against
	case tag == "":
		warnNoTag(warns, "docker image "+name)
		return ref
	case tag == "latest":
		warnLatest(warns, "docker image "+name+":"+tag)
		return ref
	}

	r.docker.reportImageAlias(name, tag, warns)
	if isPinned && isImageAlias(tag) {
		return ref // rebuilt on every release of the series: no drift check
	}
	digest, err := r.docker.cachedDigest(name, tag)
	if err != nil {
		*warns = append(*warns, fmt.Sprintf("docker image %s:%s: %v", name, tag, err))
		return ref
	}
	if isPinned {
		if pinned != digest {
			noteRebuilt(name, tag, pinned, digest)
		}
		return ref
	}
	return name + ":" + tag + "@" + digest
}

// splitImageTag splits "host:5000/team/app:1.0" into ("host:5000/team/app", "1.0").
// The tag is after the last ':' that follows the last '/'.
func splitImageTag(ref string) (name, tag string) {
	slash := strings.LastIndex(ref, "/")
	if colon := strings.LastIndex(ref, ":"); colon > slash {
		return ref[:colon], ref[colon+1:]
	}
	return ref, ""
}
