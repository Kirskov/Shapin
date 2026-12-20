package scanner

import (
	"fmt"
	"io"
	"regexp"
	"strings"
	"unicode"
)

// pinnedRef is a line of a scanned file that is already pinned.
type pinnedRef struct {
	line  int    // 1-based line number
	text  string // display text: trimmed line, hashes shortened, sanitized
	image bool   // an image digest (sha256:…), not a commit SHA
}

var (
	// pinnedLineRegex matches a commit SHA used as a ref (`@sha`, `ref=sha`)
	// or a sha256 image digest — the forms every provider writes.
	pinnedLineRegex = regexp.MustCompile(`(?:@|ref=)[0-9a-f]{40}(?:[0-9a-f]{24})?\b|sha256:[0-9a-f]{64}`)
	longHashRegex   = regexp.MustCompile(`[0-9a-f]{40,64}`)
)

const (
	shortHashLen   = 12
	maxDisplayLine = 160
)

// findPinned returns the lines of content that are already pinned.
func findPinned(content string) []pinnedRef {
	var refs []pinnedRef
	lines := strings.Split(content, "\n")
	for i, raw := range lines {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, "//") {
			continue
		}
		if !pinnedLineRegex.MatchString(line) {
			continue
		}
		text := strings.TrimSpace(strings.TrimPrefix(line, "- "))
		// Dockerfile style: the original tag is a comment on the previous line.
		if !strings.Contains(text, "#") && !strings.Contains(text, "/*") && i > 0 {
			if prev := strings.TrimSpace(lines[i-1]); strings.HasPrefix(prev, "# ") {
				text += "  " + prev
			}
		}
		refs = append(refs, pinnedRef{line: i + 1, text: displaySafe(shortenHashes(text)), image: strings.Contains(line, "sha256:")})
	}
	return refs
}

// onlyChecked keeps the pinned refs of the kinds a run checks: with
// --pin-images=false, images are not reported as checked, and the same for
// refs with --pin-refs=false.
func onlyChecked(refs []pinnedRef, pinActions, pinImages bool) []pinnedRef {
	kept := refs[:0]
	for _, r := range refs {
		if (r.image && pinImages) || (!r.image && pinActions) {
			kept = append(kept, r)
		}
	}
	return kept
}

// changeLabel describes the changes from original to updated, for the diff
// header: "pinned" when unpinned refs were pinned, "updated" when pinned refs
// moved to another version, or both. A replaced line that was already pinned
// is an update; comment lines (the Dockerfile tag comment) are not counted.
func changeLabel(original, updated string) string {
	pinned, upd := false, false
	diffLines(original, updated, func(_ int, o, _ string) {
		line := strings.TrimSpace(o)
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, "//") {
			return
		}
		if pinnedLineRegex.MatchString(line) {
			upd = true
		} else {
			pinned = true
		}
	})
	switch {
	case pinned && upd:
		return "pinned, updated"
	case upd:
		return "updated"
	default:
		return "pinned"
	}
}

// shortenHashes abbreviates commit SHAs and digests for display.
func shortenHashes(s string) string {
	return longHashRegex.ReplaceAllStringFunc(s, func(h string) string {
		return h[:shortHashLen] + "…"
	})
}

// displaySafe makes text taken from a scanned file safe to print: control
// characters (terminal escape sequences included) are replaced, and long
// lines are truncated.
func displaySafe(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return '?'
		}
		return r
	}, s)
	if r := []rune(s); len(r) > maxDisplayLine {
		s = string(r[:maxDisplayLine]) + "…"
	}
	return s
}

// printPinned lists the already pinned refs of each file.
func printPinned(out io.Writer, files []string, pinned [][]pinnedRef) {
	header := false
	for i, refs := range pinned {
		if len(refs) == 0 {
			continue
		}
		if !header {
			fmt.Fprintln(out, "\nAlready pinned:")
			header = true
		}
		fmt.Fprintf(out, "  %s\n", files[i])
		for _, r := range refs {
			fmt.Fprintf(out, "    %4d  %s\n", r.line, r.text)
		}
	}
}
