package scanner

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	sha40  = "3d3c42e5aac5ba805825da76410c181273ba90b1"
	dig64  = "sha256:f70850ef6ce341e8b6427f677049145d63c0b7ce002d4d7e3d464828b1b96dcd"
	short  = "3d3c42e5aac5…"
	dshort = "sha256:f70850ef6ce3…"
)

func TestFindPinned(t *testing.T) {
	content := strings.Join([]string{
		"steps:",
		"  - uses: actions/checkout@" + sha40 + " # v7.0.1", // 2
		"  - uses: actions/setup-go@v5",                     // unpinned
		"    image: node@" + dig64 + " # node:20",           // 4
		"# golang:1.27.4-alpine",
		"FROM golang@" + dig64 + " AS builder",                                   // 6: tag on previous line
		`  source = "git::https://example.com/m.git?ref=` + sha40 + `" # v1.2.0`, // 7
		"IMAGE ?= alpine:3.20@" + dig64,                                          // 8: custom pattern form
		"# uses: x/y@" + sha40,                                                   // comment: ignored
		"  TF_DIGEST: \"" + dig64 + " # hashicorp/terraform:1.14.8\"",            // 10
	}, "\n")
	got := findPinned(content)
	want := []pinnedRef{
		{2, "uses: actions/checkout@" + short + " # v7.0.1", false},
		{4, "image: node@" + dshort + " # node:20", true},
		{6, "FROM golang@" + dshort + " AS builder  # golang:1.27.4-alpine", true},
		{7, `source = "git::https://example.com/m.git?ref=` + short + `" # v1.2.0`, false},
		{8, "IMAGE ?= alpine:3.20@" + dshort, true},
		{10, `TF_DIGEST: "` + dshort + ` # hashicorp/terraform:1.14.8"`, true},
	}
	if len(got) != len(want) {
		t.Fatalf("got %d refs, want %d:\n%+v", len(got), len(want), got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("ref %d:\n got %+v\nwant %+v", i, got[i], want[i])
		}
	}
	if refs := onlyChecked(findPinned(content), true, false); len(refs) != 2 || refs[0].line != 2 || refs[1].line != 7 {
		t.Errorf("refs only: %+v", refs)
	}
	if imgs := onlyChecked(findPinned(content), false, true); len(imgs) != 4 {
		t.Errorf("images only: %+v", imgs)
	}
}

// Lines come from scanned files: control characters must not reach the terminal.
func TestFindPinnedSanitizes(t *testing.T) {
	got := findPinned("uses: a/b@" + sha40 + " # \x1b]0;pwned\x07v1\r\n" + "x: y@" + sha40 + strings.Repeat("z", 500))
	for _, r := range got {
		if strings.ContainsAny(r.text, "\x1b\x07\r") {
			t.Errorf("control characters in %q", r.text)
		}
		if len([]rune(r.text)) > maxDisplayLine+1 {
			t.Errorf("line not truncated: %d runes", len([]rune(r.text)))
		}
	}
}

func TestPinnedSummary(t *testing.T) {
	for _, c := range []struct {
		refs, files int
		verbose     bool
		want        string
	}{
		{0, 3, false, "Nothing to pin — no refs found in 3 file(s)."},
		{5, 2, false, "Everything already pinned — 5 ref(s) in 2 file(s). Run with --verbose to list them."},
		{5, 2, true, "Everything already pinned — 5 ref(s) in 2 file(s)."},
	} {
		if got := pinnedSummary(c.refs, c.files, c.verbose); got != c.want {
			t.Errorf("pinnedSummary(%d, %d, %v) = %q, want %q", c.refs, c.files, c.verbose, got, c.want)
		}
	}
}

// End to end, offline: already pinned files are listed with --verbose only,
// and the summary counts them. With --pin-images=false, pinned images are not
// counted nor listed: they were not checked.
func TestRunVerbose(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "Dockerfile"), []byte("# golang:1.27.4-alpine\nFROM golang@"+dig64+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	workflow := filepath.Join(root, ".github", "workflows", "ci.yml")
	if err := os.MkdirAll(filepath.Dir(workflow), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(workflow, []byte("steps:\n  - uses: a/b@"+sha40+" # v1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	run := func(verbose bool) string {
		out := filepath.Join(t.TempDir(), "out.txt")
		// pin-images=false: no registry request. The drift check of the action
		// fails offline and is skipped.
		if err := Run(Config{Path: root, DryRun: true, PinActions: true, Format: FormatText, Output: out, Verbose: verbose}); err != nil {
			t.Fatal(err)
		}
		b, _ := os.ReadFile(out)
		return string(b)
	}
	quiet := run(false)
	if strings.Contains(quiet, "Already pinned:") || !strings.Contains(quiet, "Everything already pinned — 1 ref(s) in 2 file(s). Run with --verbose to list them. Images were not checked (--pin-images=false).") {
		t.Errorf("default output:\n%s", quiet)
	}
	verbose := run(true)
	if !strings.Contains(verbose, "Already pinned:\n  "+workflow+"\n       2  uses: a/b@") || strings.Contains(verbose, "FROM golang") {
		t.Errorf("verbose output:\n%s", verbose)
	}

	var buf bytes.Buffer
	printPinned(&buf, []string{"a", "b"}, [][]pinnedRef{nil, nil})
	if buf.Len() != 0 {
		t.Error("nothing must be printed when no ref is pinned")
	}
}

func TestChangeLabel(t *testing.T) {
	sha1 := strings.Repeat("a", 40)
	sha2 := strings.Repeat("b", 40)
	dig1 := "sha256:" + strings.Repeat("1", 64)
	dig2 := "sha256:" + strings.Repeat("2", 64)
	cases := []struct {
		name, original, updated, want string
	}{
		{"pin action", "- uses: a/b@v4\n", "- uses: a/b@" + sha1 + " # v4\n", "pinned"},
		{"update action", "- uses: a/b@" + sha1 + " # v4.1\n", "- uses: a/b@" + sha2 + " # v4.2\n", "updated"},
		{"both", "- uses: a/b@v4\n- uses: c/d@" + sha1 + " # v1.0\n",
			"- uses: a/b@" + sha1 + " # v4\n- uses: c/d@" + sha2 + " # v1.1\n", "pinned, updated"},
		{"pin Dockerfile", "FROM node:22\n", "# node:22\nFROM node@" + dig1 + "\n", "pinned"},
		{"update Dockerfile", "# node:22\nFROM node@" + dig1 + "\n", "# node:24\nFROM node@" + dig2 + "\n", "updated"},
		{"update Terraform", `source = "git::https://h/r.git?ref=` + sha1 + `" # v1.0.0`,
			`source = "git::https://h/r.git?ref=` + sha2 + `" # v1.1.0`, "updated"},
	}
	for _, c := range cases {
		if got := changeLabel(c.original, c.updated); got != c.want {
			t.Errorf("%s: changeLabel = %q, want %q", c.name, got, c.want)
		}
	}
}
