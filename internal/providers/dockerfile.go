package providers

import (
	"fmt"
	"net/http"
	"regexp"
	"strings"
)

var (
	dockerfileFromRegex  = regexp.MustCompile(patternFromLine)
	dockerfileFromPinned = regexp.MustCompile(patternFromPinned)
)

type dockerfileResolver struct {
	docker *dockerResolver
}

// NewDockerfileResolver returns a provider that pins FROM lines in Dockerfiles.
func NewDockerfileResolver() *dockerfileResolver {
	return &dockerfileResolver{docker: newDockerResolver()}
}

func (r *dockerfileResolver) Name() string { return "Dockerfile" }

func (r *dockerfileResolver) IsMatch(relPath string) bool {
	base := slashBase(relPath)
	// Dockerfile, Dockerfile.prod, service.dockerfile, etc.
	return base == "Dockerfile" ||
		strings.HasPrefix(base, "Dockerfile.") ||
		strings.HasSuffix(base, ".dockerfile") ||
		strings.HasSuffix(base, ".Dockerfile")
}

func (r *dockerfileResolver) Resolve(content string, _, pinImages bool) (string, []string, error) {
	if !pinImages {
		return content, nil, nil
	}
	var warns []string
	r.warnIfDrifted(content, &warns)
	warnUntaggedFrom(content, &warns)
	content = r.pinFrom(content, &warns)
	content = r.docker.updateFromLines(content, &warns)
	return r.pinBuildArgs(content, &warns), warns, nil
}

func (r *dockerfileResolver) warnIfDrifted(content string, warns *[]string) {
	// patternFromPinned captures (image, tag, sha) — different order from the
	// generic driftChecker convention — so we handle it inline.
	for _, parts := range dockerfileFromPinned.FindAllStringSubmatch(content, -1) {
		image, tag, pinnedSHA := parts[1], parts[2], parts[3]
		r.docker.reportImageAlias(image, tag, warns)
		if isImageAlias(tag) {
			continue // rebuilt on every release of the series
		}
		currentSHA, err := r.docker.cachedDigest(image, tag)
		if err != nil {
			continue
		}
		if currentSHA != pinnedSHA {
			noteRebuilt(image, tag, pinnedSHA, currentSHA)
		}
	}
}

func (r *dockerfileResolver) pinFrom(content string, warns *[]string) string {
	return dockerfileFromRegex.ReplaceAllStringFunc(content, func(match string) string {
		parts := dockerfileFromRegex.FindStringSubmatch(match)
		if len(parts) < 5 {
			return match
		}
		prefix, image, tag, trailing := parts[1], parts[2], parts[3], parts[4]

		if isSHA(tag) {
			return match
		}
		if tag == "latest" {
			warnLatest(warns, "Dockerfile FROM "+image+":"+tag)
			return match
		}
		digest, err := r.docker.cache.getOrSet(image+":"+tag, func() (string, error) {
			return r.docker.fetchDigest(image, tag)
		})
		if err != nil {
			*warns = append(*warns, fmt.Sprintf("Dockerfile FROM %s:%s: %v", image, tag, err))
			return match
		}
		// trailing is either " " (before AS alias) or "\n" (end of line).
		// Preserve it exactly so the remainder of the line (e.g. "AS builder") stays intact.
		// The image:tag comment goes on the line above to keep the FROM line valid.
		r.docker.reportImageAlias(image, tag, warns)
		eol := "\n"
		if strings.HasSuffix(trailing, "\r\n") {
			eol = "\r\n" // keep CRLF files consistent
		}
		return fmt.Sprintf("# %s:%s%s%s%s@%s%s", image, tag, eol, prefix, image, digest, trailing)
	})
}

var (
	// dockerfileArgRegex matches a single `ARG NAME=value` declaration
	// (optionally quoted) and captures (prefix, name, quote, value, quote, eol).
	dockerfileArgRegex = regexp.MustCompile(`^(ARG[ \t]+)([A-Za-z_][A-Za-z0-9_]*)=(["']?)([^"'\s]+)(["']?)([ \t]*\r?)$`)
	// dockerfileFromOperandRegex captures the image operand of a FROM line,
	// after any --flag=value options.
	dockerfileFromOperandRegex = regexp.MustCompile(`^(?i:FROM)[ \t]+` + patternFromFlags + `(\S+)`)
	// buildArgRefRegex matches $NAME and ${NAME...} references.
	buildArgRefRegex = regexp.MustCompile(`\$\{?([A-Za-z_][A-Za-z0-9_]*)`)
	// imageTagVarRegex matches an operand `image:${VAR}` / `image:$VAR`.
	imageTagVarRegex = regexp.MustCompile(`^(` + patternImageName + `):\$\{?([A-Za-z_][A-Za-z0-9_]*)\}?$`)
	// wholeVarRegex matches an operand that is exactly `${VAR}` / `$VAR`.
	wholeVarRegex = regexp.MustCompile(`^\$\{?([A-Za-z_][A-Za-z0-9_]*)\}?$`)
)

// argUsage describes how a build arg is used as a FROM operand.
type argUsage struct {
	image string // "" when the arg holds the whole image reference
	count int    // FROM lines using it in that exact form
	mixed bool   // used in more than one form / with different images
}

// pinBuildArgs pins images whose reference comes from a build arg, e.g.
//
//	ARG GO_VERSION=1.27.4          →  ARG GO_VERSION=1.27.4@sha256:…
//	FROM golang:${GO_VERSION}          (FROM unchanged)
//
// The FROM line then expands to `golang:1.27.4@sha256:…`, and overriding the
// arg with --build-arg still replaces the whole value. This is only done when
// the arg is declared with a default before the first FROM and is used nowhere
// else than as a FROM tag (or whole image): appending a digest would break any
// other use (`${GO_VERSION}-alpine`, `RUN echo $GO_VERSION`). Otherwise a
// warning is emitted, so --check reports the unpinned image.
func (r *dockerfileResolver) pinBuildArgs(content string, warns *[]string) string {
	lines := strings.Split(content, "\n")

	firstFrom := len(lines)
	usages := make(map[string]*argUsage)
	for i, line := range lines {
		m := dockerfileFromOperandRegex.FindStringSubmatch(strings.TrimRight(line, "\r"))
		if m == nil {
			continue
		}
		if i < firstFrom {
			firstFrom = i
		}
		operand, image, name := m[1], "", ""
		if t := imageTagVarRegex.FindStringSubmatch(operand); t != nil {
			image, name = t[1], t[2]
		} else if w := wholeVarRegex.FindStringSubmatch(operand); w != nil {
			name = w[1]
		} else {
			if strings.Contains(operand, "$") {
				*warns = append(*warns, fmt.Sprintf("Dockerfile FROM %s: image built from build args in a form Shapin cannot pin", operand))
			}
			continue
		}
		u, ok := usages[name]
		if !ok {
			usages[name] = &argUsage{image: image, count: 1}
			continue
		}
		u.count++
		u.mixed = u.mixed || u.image != image
	}
	if len(usages) == 0 {
		return content
	}

	// Count every reference to each arg in the file (FROM lines included).
	refs := make(map[string]int)
	for _, line := range lines {
		if dockerfileArgRegex.MatchString(line) {
			continue // the declaration itself
		}
		for _, m := range buildArgRefRegex.FindAllStringSubmatch(line, -1) {
			refs[m[1]]++
		}
	}

	declared := make(map[string]bool)
	for i := 0; i < firstFrom; i++ {
		m := dockerfileArgRegex.FindStringSubmatch(lines[i])
		if m == nil {
			continue
		}
		prefix, name, q1, value, q2, eol := m[1], m[2], m[3], m[4], m[5], m[6]
		u, used := usages[name]
		if !used {
			continue
		}
		declared[name] = true
		if u.mixed || refs[name] != u.count {
			*warns = append(*warns, fmt.Sprintf("Dockerfile ARG %s: used outside a FROM image reference — cannot pin it without breaking the other uses", name))
			continue
		}
		if newValue, ok := r.pinArgValue(name, u.image, value, warns); ok {
			lines[i] = prefix + name + "=" + q1 + newValue + q2 + eol
		}
	}
	for name := range usages {
		if !declared[name] {
			*warns = append(*warns, fmt.Sprintf("Dockerfile FROM uses build arg %s with no default before the first FROM — cannot pin it", name))
		}
	}
	return strings.Join(lines, "\n")
}

// pinArgValue returns the pinned value of a build arg holding either a tag
// (image != "") or a whole image reference, and checks already-pinned values
// for drift.
func (r *dockerfileResolver) pinArgValue(name, image, value string, warns *[]string) (string, bool) {
	ref, pinned, _ := strings.Cut(value, "@")
	tag := ref
	if image == "" {
		i := strings.LastIndex(ref, ":")
		if i < 0 || strings.Contains(ref[i:], "/") {
			return "", false // no tag (e.g. a stage name) — nothing to pin
		}
		image, tag = ref[:i], ref[i+1:]
	}
	if tag == "latest" {
		warnLatest(warns, "Dockerfile ARG "+name+"="+value)
		return "", false
	}
	r.docker.reportImageAlias(image, tag, warns)
	if pinned != "" && isImageAlias(tag) {
		return "", false // rebuilt on every release of the series: no drift check
	}
	digest, err := r.docker.cachedDigest(image, tag)
	if err != nil {
		*warns = append(*warns, fmt.Sprintf("Dockerfile ARG %s (%s:%s): %v", name, image, tag, err))
		return "", false
	}
	if pinned != "" {
		if pinned != digest {
			noteRebuilt(image, tag, pinned, digest)
		}
		return "", false
	}
	return ref + "@" + digest, true
}

// untaggedFromOperandRegex matches a FROM image with no tag, digest, registry
// port nor variable: it silently follows `latest`.
var untaggedFromOperandRegex = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.\-/]*$`)

// warnUntaggedFrom warns about FROM images without a tag. `scratch` and the
// names of earlier build stages (`FROM build AS final`) are not images.
func warnUntaggedFrom(content string, warns *[]string) {
	stages := map[string]bool{"scratch": true}
	for _, line := range strings.Split(content, "\n") {
		line = strings.TrimRight(line, "\r")
		m := dockerfileFromOperandRegex.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		operand := m[1]
		if untaggedFromOperandRegex.MatchString(operand) && !stages[strings.ToLower(operand)] {
			warnNoTag(warns, "Dockerfile FROM "+operand)
		}
		if rest := strings.Fields(line[len(m[0]):]); len(rest) >= 2 && strings.EqualFold(rest[0], "AS") {
			stages[strings.ToLower(rest[1])] = true
		}
	}
}

// setClient allows tests to inject a fake HTTP client.
func (r *dockerfileResolver) setClient(c *http.Client) { r.docker.client = c }
