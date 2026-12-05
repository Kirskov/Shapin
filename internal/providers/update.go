package providers

import (
	"fmt"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Opt-in updates of pinned Git refs (actions, GitLab components, Terraform
// modules) to newer tags, within a semver level. Disabled unless a policy is
// set (--update / "update" in .shapin.json).

// Update levels: the largest version bump allowed.
const (
	UpdateNone  = "none"
	UpdatePatch = "patch"
	UpdateMinor = "minor"
	UpdateMajor = "major"

	// maxDateLookups bounds the commit date requests made per dependency when
	// a cooldown is set (candidates are tried newest first).
	maxDateLookups = 10
)

// UpdatePolicy decides which newer tag a pinned ref may move to.
type UpdatePolicy struct {
	level    string
	cooldown time.Duration
	ignore   []string // path.Match patterns on dependency names
	now      func() time.Time

	mu   sync.Mutex
	tags map[string]tagListing // listed tags, by provider-prefixed name
}

type tagListing struct {
	tags []remoteTag
	err  error
}

// remoteTag is a tag of a remote repository and the commit it points to.
type remoteTag struct {
	name string
	sha  string
	date time.Time // commit date; zero when the listing does not provide it
}

// NewUpdatePolicy returns the policy for level, or nil when updates are
// disabled ("none" or ""). ignore lists dependency names or path.Match
// patterns (e.g. "actions/checkout", "my-org/*") that are never updated.
func NewUpdatePolicy(level string, cooldownDays int, ignore []string) (*UpdatePolicy, error) {
	switch level {
	case "", UpdateNone:
		return nil, nil
	case UpdatePatch, UpdateMinor, UpdateMajor:
	default:
		return nil, fmt.Errorf("invalid update level %q: must be none, patch, minor or major", level)
	}
	if cooldownDays < 0 {
		return nil, fmt.Errorf("update-cooldown-days must not be negative")
	}
	for _, p := range ignore {
		if _, err := path.Match(p, ""); err != nil {
			return nil, fmt.Errorf("invalid update-ignore pattern %q: %w", p, err)
		}
	}
	return &UpdatePolicy{
		level:    level,
		cooldown: time.Duration(cooldownDays) * 24 * time.Hour,
		ignore:   ignore,
		now:      time.Now,
		tags:     make(map[string]tagListing),
	}, nil
}

// ignored reports whether the dependency name is excluded from updates.
func (p *UpdatePolicy) ignored(name string) bool {
	for _, pattern := range p.ignore {
		if ok, _ := path.Match(pattern, name); ok {
			return true
		}
	}
	return false
}

// listTags returns the tags of a dependency, listed once per run.
func (p *UpdatePolicy) listTags(key string, list func() ([]remoteTag, error)) ([]remoteTag, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if l, ok := p.tags[key]; ok {
		return l.tags, l.err
	}
	tags, err := list()
	p.tags[key] = tagListing{tags, err}
	return tags, err
}

// version is a release tag: an optional "v" prefix and 1 to 3 numbers.
// Pre-releases and suffixed tags (v1.2.3-rc1, 1.2-alpine) are not versions.
type version struct {
	prefix string
	nums   []int
}

var versionRegex = regexp.MustCompile(`^(v?)(\d+)(?:\.(\d+))?(?:\.(\d+))?$`)

func parseVersion(tag string) (version, bool) {
	m := versionRegex.FindStringSubmatch(tag)
	if m == nil {
		return version{}, false
	}
	v := version{prefix: m[1]}
	for _, s := range m[2:] {
		if s == "" {
			break
		}
		n, err := strconv.Atoi(s)
		if err != nil {
			return version{}, false
		}
		v.nums = append(v.nums, n)
	}
	return v, true
}

// less compares two versions of the same precision.
func (v version) less(o version) bool {
	for i := range v.nums {
		if v.nums[i] != o.nums[i] {
			return v.nums[i] < o.nums[i]
		}
	}
	return false
}

// allows reports whether moving from cur to next stays within the level.
// The precision of the current tag is kept: `v4` only moves to `v5` (a
// major bump), `v4.1` to `v4.2`, `v4.1.2` to `v4.1.3`.
func (p *UpdatePolicy) allows(cur, next version) bool {
	if next.prefix != cur.prefix || len(next.nums) != len(cur.nums) || !cur.less(next) {
		return false
	}
	switch p.level {
	case UpdatePatch:
		return len(cur.nums) == 3 && next.nums[0] == cur.nums[0] && next.nums[1] == cur.nums[1]
	case UpdateMinor:
		return len(cur.nums) >= 2 && next.nums[0] == cur.nums[0]
	default:
		return true
	}
}

// errNoCommitDates is returned when a cooldown is set but the source cannot
// tell when a commit was made.
var errNoCommitDates = fmt.Errorf("the cooldown cannot be checked: commit dates are not available for this source")

// pick returns the newest tag allowed by the policy, or ok=false when the
// current tag is already the newest allowed (or is not a version).
// dateOf fetches a commit date when the listing did not include it; nil when
// the source cannot provide dates.
func (p *UpdatePolicy) pick(current string, tags []remoteTag, dateOf func(remoteTag) (time.Time, error)) (remoteTag, bool, error) {
	cur, ok := parseVersion(current)
	if !ok {
		return remoteTag{}, false, nil
	}
	type candidate struct {
		tag remoteTag
		v   version
	}
	var cands []candidate
	for _, t := range tags {
		if v, ok := parseVersion(t.name); ok && p.allows(cur, v) && commitSHARegex.MatchString(t.sha) {
			cands = append(cands, candidate{t, v})
		}
	}
	if len(cands) == 0 {
		return remoteTag{}, false, nil
	}
	sort.Slice(cands, func(i, j int) bool { return cands[j].v.less(cands[i].v) })
	if p.cooldown == 0 {
		return cands[0].tag, true, nil
	}

	for i, c := range cands {
		if i == maxDateLookups {
			break
		}
		date := c.tag.date
		if date.IsZero() {
			if dateOf == nil {
				return remoteTag{}, false, errNoCommitDates
			}
			d, err := dateOf(c.tag)
			if err != nil {
				return remoteTag{}, false, err
			}
			date = d
		}
		if p.now().Sub(date) >= p.cooldown {
			return c.tag, true, nil
		}
	}
	return remoteTag{}, false, nil // newer tags exist but are all too recent
}

// refSource lists the tags of a dependency for the generic updater.
type refSource struct {
	kind   string                                            // label for warnings and cache keys
	name   func(ref string) string                           // dependency name (for update-ignore and listing)
	list   func(name string) ([]remoteTag, error)            // all tags of the dependency
	dateOf func(name string, t remoteTag) (time.Time, error) // nil if unavailable
}

// updatePinned moves the refs matched by re — 3 groups: (ref, sha, tag), as
// in the pinned patterns used for drift detection — to the newest allowed tag.
func (p *UpdatePolicy) updatePinned(content string, re *regexp.Regexp, src refSource, warns *[]string) string {
	var b strings.Builder
	last := 0
	for _, loc := range re.FindAllStringSubmatchIndex(content, -1) {
		ref := content[loc[2]:loc[3]]
		shaStart, shaEnd := loc[4], loc[5]
		tagStart, tagEnd := loc[6], loc[7]
		tag := content[tagStart:tagEnd]

		name := src.name(ref)
		next, ok := p.next(src, name, tag, warns)
		if !ok || next.sha == content[shaStart:shaEnd] && next.name == tag {
			continue
		}
		b.WriteString(content[last:shaStart])
		b.WriteString(next.sha)
		b.WriteString(content[shaEnd:tagStart])
		b.WriteString(next.name)
		last = tagEnd
	}
	b.WriteString(content[last:])
	return b.String()
}

// next returns the tag a dependency should move to, if any.
func (p *UpdatePolicy) next(src refSource, name, tag string, warns *[]string) (remoteTag, bool) {
	if p.ignored(name) {
		return remoteTag{}, false
	}
	if _, ok := parseVersion(tag); !ok {
		return remoteTag{}, false
	}
	tags, err := p.listTags(src.kind+":"+name, func() ([]remoteTag, error) { return src.list(name) })
	if err != nil {
		*warns = append(*warns, fmt.Sprintf("update %s %s: listing tags: %v", src.kind, name, err))
		return remoteTag{}, false
	}
	var dateOf func(remoteTag) (time.Time, error)
	if src.dateOf != nil {
		dateOf = func(t remoteTag) (time.Time, error) { return src.dateOf(name, t) }
	}
	next, ok, err := p.pick(tag, tags, dateOf)
	if err != nil {
		*warns = append(*warns, fmt.Sprintf("update %s %s: %v — not updated", src.kind, name, err))
		return remoteTag{}, false
	}
	return next, ok
}

// UseUpdatePolicy enables updates of pinned refs. A nil policy disables them.
func (r *githubResolver) UseUpdatePolicy(p *UpdatePolicy)    { r.update = p }
func (r *forgejoResolver) UseUpdatePolicy(p *UpdatePolicy)   { r.update = p }
func (r *gitlabResolver) UseUpdatePolicy(p *UpdatePolicy)    { r.update = p }
func (r *terraformResolver) UseUpdatePolicy(p *UpdatePolicy) { r.update = p }
