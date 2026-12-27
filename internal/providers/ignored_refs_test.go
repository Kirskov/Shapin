package providers

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

const (
	refSHA   = "cccccccccccccccccccccccccccccccccccccccc"
	stale40  = "dddddddddddddddddddddddddddddddddddddddd"
	glHost   = "gitlab.example.com"
	glPrefix = "include:\n  - "
)

// mustBeYAML fails the test when s is not valid YAML: a pinned file must
// still parse.
func mustBeYAML(t *testing.T, s string) {
	t.Helper()
	var v any
	if err := yaml.Unmarshal([]byte(s), &v); err != nil {
		t.Errorf("not valid YAML (%v):\n%s", err, s)
	}
}

func TestCommentOffset(t *testing.T) {
	cases := []struct {
		line, ref, want string // want: the line with "|" where the comment goes
	}{
		{"uses: a/b@v4\n", "uses: a/b@v4", "uses: a/b@v4|\n"},
		{"uses: a/b@v4   # note\n", "uses: a/b@v4", "uses: a/b@v4|   # note\n"},
		{"- { uses: a/b@v4 }\n", "uses: a/b@v4", "- { uses: a/b@v4 }|\n"},
		{"- { uses: a/b@v4, name: x }   # note\n", "uses: a/b@v4", "- { uses: a/b@v4, name: x }|   # note\n"},
		{`- { uses: a/b@v4, name: "lint #1" }` + "\n", "uses: a/b@v4", `- { uses: a/b@v4, name: "lint #1" }|` + "\n"},
		{"- {uses: a/b@v4}\r\n", "uses: a/b@v4", "- {uses: a/b@v4}|\r\n"},
		{"- { uses: a/b@v4 }", "uses: a/b@v4", "- { uses: a/b@v4 }|"},
		{"uses: a/b@v4", "uses: a/b@v4", "uses: a/b@v4|"},
	}
	for _, c := range cases {
		end := strings.Index(c.line, c.ref) + len(c.ref)
		at := commentOffset(c.line, end)
		if got := c.line[:at] + "|" + c.line[at:]; got != c.want {
			t.Errorf("%q: comment at %q, want %q", c.line, got, c.want)
		}
	}
}

func TestApplyEdits(t *testing.T) {
	got := applyEdits("abcdef", []edit{{4, 4, "+"}, {0, 1, "A"}, {2, 3, "C"}, {2, 4, "overlap"}, {4, 4, "!"}})
	if got != "AbCd+!ef" {
		t.Errorf("got %q, want %q", got, "AbCd+!ef")
	}
}

// fakeV4TagAPI answers the GitHub and GitLab tag lookups of v4 with refSHA.
func fakeV4TagAPI(t *testing.T) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch p := r.URL.EscapedPath(); {
		case strings.HasSuffix(p, "/git/refs/tags/v4"), strings.HasSuffix(p, "/git/refs/tags/v4.2.2"):
			fmt.Fprintf(w, `{"object":{"sha":%q,"type":"commit"}}`, refSHA)
		case strings.HasSuffix(p, "/repository/tags/v4"):
			fmt.Fprintf(w, `{"name":"v4","commit":{"id":%q}}`, refSHA)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
}

func TestGitHubPinsQuotedAndFlowRefs(t *testing.T) {
	srv := fakeV4TagAPI(t)
	defer srv.Close()
	r := NewGitHubResolverWithClient("", &http.Client{Transport: rewriteHost(srv.URL)})

	pinned := "octo/act@" + refSHA
	cases := []struct{ in, want string }{
		{`- uses: "octo/act@v4"`, `- uses: "` + pinned + `" # v4`},
		{`- uses: 'octo/act@v4'`, `- uses: '` + pinned + `' # v4`},
		{`- uses: octo/act@v4  # note`, `- uses: ` + pinned + ` # v4  # note`},
		{`- { name: "lint #1", uses: octo/act@v4 }`, `- { name: "lint #1", uses: ` + pinned + ` } # v4`},
		{`- { uses: octo/act@v4, name: x }   # note`, `- { uses: ` + pinned + `, name: x } # v4   # note`},
		{`- {uses: octo/act@v4}`, `- {uses: ` + pinned + `} # v4`},
		// Left alone:
		{`- uses: "octo/act@v4'`, `- uses: "octo/act@v4'`}, // quotes do not match
		{`# - uses: octo/act@v4`, `# - uses: octo/act@v4`}, // commented out
	}
	for _, c := range cases {
		in := "steps:\n  " + c.in + "\n"
		got, warns, err := r.Resolve(in, true, false)
		if err != nil || len(warns) != 0 {
			t.Errorf("%s: err=%v warns=%v", c.in, err, warns)
			continue
		}
		if want := "steps:\n  " + c.want + "\n"; got != want {
			t.Errorf("%s:\n got  %q\n want %q", c.in, got, want)
		}
		if got != in {
			mustBeYAML(t, got)
		}
		// Pinning again changes nothing.
		if again, _, _ := r.Resolve(got, true, false); again != got {
			t.Errorf("%s: second run changed %q into %q", c.in, got, again)
		}
	}
}

func TestDriftOnQuotedAndFlowPins(t *testing.T) {
	srv := fakeV4TagAPI(t)
	defer srv.Close()
	r := NewGitHubResolverWithClient("", &http.Client{Transport: rewriteHost(srv.URL)})

	for _, form := range []string{
		`- uses: "octo/act@%s" # %s`,
		`- { name: x, uses: octo/act@%s } # %s`,
		`- { uses: octo/act@%s, with: { a: b } } # %s`,
	} {
		for _, c := range []struct {
			sha, tag string
			drift    bool
		}{
			{stale40, "v4.2.2", true},
			{refSHA, "v4.2.2", false},
			{stale40, "v4", false}, // series tag: moving is expected
		} {
			sha, drift := c.sha, c.drift
			in := "steps:\n  " + fmt.Sprintf(form, sha, c.tag) + "\n"
			_, warns, err := r.Resolve(in, true, false)
			if err != nil {
				t.Fatal(err)
			}
			if got := strings.Contains(strings.Join(warns, "\n"), "has drifted"); got != drift {
				t.Errorf("%s with %.7s: drift reported = %v, want %v", form, sha, got, drift)
			}
		}
	}
}

func TestGitLabPinsQuotedAndFlowComponents(t *testing.T) {
	srv := fakeV4TagAPI(t)
	defer srv.Close()
	r := NewGitLabResolver("https://"+glHost, "", nil)
	r.client = &http.Client{Transport: rewriteHost(srv.URL)}

	comp := glHost + "/grp/proj/c"
	cases := []struct{ in, want string }{
		{`component: "` + comp + `@v4"`, `component: "` + comp + "@" + refSHA + `" # v4`},
		{`{ component: ` + comp + `@v4, inputs: { stage: test } }`, `{ component: ` + comp + "@" + refSHA + `, inputs: { stage: test } } # v4`},
		{`component: "` + comp + `@v4'`, `component: "` + comp + `@v4'`}, // quotes do not match
	}
	for _, c := range cases {
		got, warns, err := r.Resolve(glPrefix+c.in+"\n", true, false)
		if err != nil || len(warns) != 0 {
			t.Errorf("%s: err=%v warns=%v", c.in, err, warns)
			continue
		}
		if want := glPrefix + c.want + "\n"; got != want {
			t.Errorf("%s:\n got  %q\n want %q", c.in, got, want)
		}
		if got != glPrefix+c.in+"\n" {
			mustBeYAML(t, got)
		}
	}
}

func TestWorkflowImageForms(t *testing.T) {
	r := NewGitHubResolverWithClient("", &http.Client{Transport: rewriteHost("http://127.0.0.1:9")})
	r.docker.client = &http.Client{Transport: fakeRegistries()}

	cases := []struct {
		in, want, warn string
	}{
		{"jobs:\n  a:\n    container: node:20\n", "jobs:\n  a:\n    container: node@" + customDigest + " # node:20\n", ""},
		{"jobs:\n  a:\n    container: 'node:20'\n", "jobs:\n  a:\n    container: 'node@" + customDigest + "' # node:20\n", ""},
		{"steps:\n  - uses: docker://alpine:3.20\n", "steps:\n  - uses: docker://alpine@" + customDigest + " # alpine:3.20\n", ""},
		{"steps:\n  - { uses: docker://alpine:3.20, with: { args: x } }\n", "steps:\n  - { uses: docker://alpine@" + customDigest + ", with: { args: x } } # alpine:3.20\n", ""},
		// Mapping form: pinned once, through its image: key.
		{"jobs:\n  a:\n    container:\n      image: node:20\n", "jobs:\n  a:\n    container:\n      image: node@" + customDigest + " # node:20\n", ""},
		// No tag: reported, left alone.
		{"jobs:\n  a:\n    container: node\n", "", adviceNoTag},
		{"steps:\n  - uses: docker://alpine\n", "", adviceNoTag},
		// Expressions and already pinned images: left alone, no warning.
		{"jobs:\n  a:\n    container: ${{ matrix.image }}\n", "", ""},
		{"jobs:\n  a:\n    container: node@" + customDigest + " # node:20\n", "", ""},
	}
	for _, c := range cases {
		got, warns, err := r.Resolve(c.in, false, true)
		if err != nil {
			t.Fatalf("%q: %v", c.in, err)
		}
		want := c.want
		if want == "" {
			want = c.in
		}
		if got != want {
			t.Errorf("%q:\n got  %q\n want %q", c.in, got, want)
		}
		mustBeYAML(t, got)
		joined := strings.Join(warns, "\n")
		if (c.warn == "") != (joined == "") || !strings.Contains(joined, c.warn) {
			t.Errorf("%q: warnings %q, want %q", c.in, joined, c.warn)
		}
	}
}

func TestFlowImageMappingStaysValidYAML(t *testing.T) {
	r := NewGitLabResolver("https://"+glHost, "", nil)
	r.docker.client = &http.Client{Transport: fakeRegistries()}

	in := "job:\n  image: { name: alpine:3.20, entrypoint: [\"\"] }\n  script: [echo]\n"
	want := "job:\n  image: { name: alpine@" + customDigest + ", entrypoint: [\"\"] } # alpine:3.20\n  script: [echo]\n"
	got, _, err := r.Resolve(in, false, true)
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Errorf("got  %q\nwant %q", got, want)
	}
	mustBeYAML(t, got)
}

func TestWorkflowImageFormsUpdate(t *testing.T) {
	r := NewGitHubResolverWithClient("", &http.Client{Transport: rewriteHost("http://127.0.0.1:9")})
	r.docker.client = &http.Client{Transport: fakeRegistry(t, []string{"1.2.0", "1.3.0", "1.4.1"})}

	in := "jobs:\n  a:\n    container: reg.example/app@" + imageDigest("1.2.0") + " # reg.example/app:1.2.0\n" +
		"    steps:\n      - uses: docker://reg.example/app@" + imageDigest("1.2.0") + " # reg.example/app:1.2.0\n" +
		"      - { uses: docker://reg.example/app@" + imageDigest("1.2.0") + ", with: { a: b } } # reg.example/app:1.2.0\n"

	// Without a policy, nothing moves.
	if out, _, _ := r.Resolve(in, false, true); out != in {
		t.Fatalf("updated without a policy:\n%s", out)
	}
	r.UseUpdatePolicy(mustPolicy(t, UpdateMinor, 0))
	out, warns, err := r.Resolve(in, false, true)
	if err != nil || len(warns) != 0 {
		t.Fatalf("err=%v warns=%v", err, warns)
	}
	want := strings.ReplaceAll(strings.ReplaceAll(in, imageDigest("1.2.0"), imageDigest("1.4.1")), "app:1.2.0", "app:1.4.1")
	if out != want {
		t.Errorf("got\n%s\nwant\n%s", out, want)
	}
	mustBeYAML(t, out)
}

// The forms pinned since quoted and docker:// refs are read go through
// --fail-on-alias and the rebuilt image notice like the others.
func TestNewFormsReportAliases(t *testing.T) {
	notes := captureNotices(t)
	srv := fakeV4TagAPI(t) // no tag listing: no release to suggest
	defer srv.Close()
	d := imageDigest
	cases := []struct {
		name, in, warn, notice string
	}{
		{"quoted uses on a series", `      - uses: "octo/act@v4"`, "octo/act@v4 is an alias that moves to new releases: use a release tag", ""},
		{"pinned flow uses on a series", `      - { uses: octo/act@` + refSHA + `, name: x } # v4`, "octo/act@v4 is an alias", ""},
		{"short container on an alias", `    container: reg.example/app:alpine`, "docker image reg.example/app:alpine is an alias", ""},
		{"pinned docker:// on an alias", `      - uses: docker://reg.example/app@` + d("alpine") + ` # reg.example/app:alpine`, "docker image reg.example/app:alpine is an alias", ""},
		{"pinned docker:// rebuilt", `      - uses: docker://reg.example/app@` + d("old") + ` # reg.example/app:1.2.0`, "", "reg.example/app:1.2.0 was rebuilt"},
		{"pinned container release", `    container: reg.example/app@` + d("1.2.0") + ` # reg.example/app:1.2.0`, "", ""},
	}
	for _, report := range []bool{true, false} {
		for _, c := range cases {
			notes.Reset()
			r := NewGitHubResolverWithClient("", &http.Client{Transport: rewriteHost(srv.URL)})
			r.docker.client = &http.Client{Transport: annotatedRegistry(map[string]string{"alpine": "26-alpine"})}
			if report {
				r.ReportAliases()
			}
			_, warns, err := r.Resolve("jobs:\n  a:\n"+c.in+"\n", true, true)
			if err != nil {
				t.Fatalf("%s: %v", c.name, err)
			}
			joined := strings.Join(warns, "\n")
			want := c.warn
			if !report {
				want = ""
			}
			if (want == "") != (joined == "") || !strings.Contains(joined, want) {
				t.Errorf("report=%v %s: warnings %q, want %q", report, c.name, joined, want)
			}
			if (c.notice == "") != (notes.Len() == 0) || !strings.Contains(notes.String(), c.notice) {
				t.Errorf("report=%v %s: notices %q, want %q", report, c.name, notes.String(), c.notice)
			}
		}
	}
}
