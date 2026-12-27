package providers

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const (
	preciseSHA = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	olderSHA   = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
)

func TestIsVersionAlias(t *testing.T) {
	for tag, want := range map[string]bool{
		"v4": true, "v4.1": true, "4": true,
		"v4.1.2": false, "4.1.2": false, "main": false, "v4.1.2-rc1": false, "latest": false,
	} {
		if got := isVersionAlias(tag); got != want {
			t.Errorf("isVersionAlias(%q) = %v, want %v", tag, got, want)
		}
	}
}

func TestImageAlias(t *testing.T) {
	cases := []struct {
		tag          string
		alias, maybe bool
	}{
		{"3", true, false}, {"20-alpine", true, false}, {"alpine", true, false}, {"lts-alpine", true, false},
		{"slim", true, false}, {"bookworm", true, false}, {"20-alpine3.20", true, false}, {"alpine3.20", true, false},
		{"1.27", false, true}, {"16.4", false, true}, {"3.12-slim-bookworm", false, true},
		{"1.27.4", false, false}, {"1.27.4-alpine", false, false}, {"latest", false, false},
		{"sha-1a2b3c", false, false}, {"bookworm-20240110", false, false}, {"20-rc1", false, false},
	}
	for _, c := range cases {
		alias, maybe := imageAlias(c.tag)
		if alias != c.alias || maybe != c.maybe {
			t.Errorf("imageAlias(%q) = (%v, %v), want (%v, %v)", c.tag, alias, maybe, c.alias, c.maybe)
		}
		if isImageAlias(c.tag) != c.alias {
			t.Errorf("isImageAlias(%q) = %v, want %v", c.tag, !c.alias, c.alias)
		}
	}
}

func TestPreciseTag(t *testing.T) {
	tags := []remoteTag{
		{name: "v4", sha: preciseSHA},
		{name: "v4.2", sha: preciseSHA},
		{name: "v4.2.1", sha: olderSHA},
		{name: "v4.2.2", sha: preciseSHA},
		{name: "v4.2.3-rc1", sha: preciseSHA}, // pre-release: not a version
		{name: "v5.0.0", sha: preciseSHA},     // other series on the same commit
		{name: "4.9.9", sha: preciseSHA},      // other prefix
		{name: "v4.1.0", sha: olderSHA},
	}
	cases := []struct {
		alias, sha, want string
	}{
		{"v4", preciseSHA, "v4.2.2"},
		{"v4.2", preciseSHA, "v4.2.2"},
		{"v4", olderSHA, "v4.2.1"},       // highest release of the series on that commit
		{"v4.1", preciseSHA, "v4.1"},     // no v4.1.x on this commit: keep the alias
		{"4", preciseSHA, "4.9.9"},       // the prefix must match
		{"v3", preciseSHA, "v3"},         // no release of that series
		{"v4.2.2", preciseSHA, "v4.2.2"}, // already a release
		{"main", preciseSHA, "main"},     // not a version
	}
	for _, c := range cases {
		if got := preciseTag(c.alias, c.sha, tags); got != c.want {
			t.Errorf("preciseTag(%q, %.7s) = %q, want %q", c.alias, c.sha, got, c.want)
		}
	}
}

func TestPreciseTagPrefersHighestRelease(t *testing.T) {
	tags := []remoteTag{{name: "v4.2.2", sha: preciseSHA}, {name: "v4.2.10", sha: preciseSHA}, {name: "v4.2.3", sha: preciseSHA}}
	if got := preciseTag("v4", preciseSHA, tags); got != "v4.2.10" {
		t.Errorf("got %q, want v4.2.10 (compared as numbers, not text)", got)
	}
}

// fakeGitHubTags serves the tag v4 of octo/act on preciseSHA, and a tag
// listing whose status is listStatus.
func fakeGitHubTags(t *testing.T, listStatus int) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/git/refs/tags/v4"), strings.HasSuffix(r.URL.Path, "/git/refs/tags/v4.2.2"):
			fmt.Fprintf(w, `{"object":{"sha":%q,"type":"commit"}}`, preciseSHA)
		case strings.HasSuffix(r.URL.Path, "/repos/octo/act/tags"):
			if listStatus != http.StatusOK {
				w.WriteHeader(listStatus)
				return
			}
			fmt.Fprintf(w, `[{"name":"v4","commit":{"sha":%q}},{"name":"v4.2.2","commit":{"sha":%q}},{"name":"v4.2.1","commit":{"sha":%q}}]`,
				preciseSHA, preciseSHA, olderSHA)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
}

func TestGitHubPinWritesPreciseVersion(t *testing.T) {
	cases := []struct {
		name       string
		listStatus int
		want       string
	}{
		{"listing available", http.StatusOK, "# v4.2.2"},
		{"listing fails: keep the alias", http.StatusInternalServerError, "# v4\n"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			srv := fakeGitHubTags(t, c.listStatus)
			defer srv.Close()
			r := NewGitHubResolverWithClient("", &http.Client{Transport: rewriteHost(srv.URL)})

			got, warns, err := r.Resolve("    steps:\n      - uses: octo/act@v4\n", true, false)
			if err != nil || len(warns) != 0 {
				t.Fatalf("err=%v warns=%v", err, warns)
			}
			if !strings.Contains(got, "octo/act@"+preciseSHA+" "+c.want) {
				t.Errorf("got %q, want the SHA followed by %q", got, c.want)
			}
		})
	}
}

func TestDriftIgnoresSeriesTags(t *testing.T) {
	srv := fakeGitHubTags(t, http.StatusOK)
	defer srv.Close()
	r := NewGitHubResolverWithClient("", &http.Client{Transport: rewriteHost(srv.URL)})

	cases := []struct {
		comment string
		drift   bool
	}{
		{"v4", false},    // v4 moved to a newer v4.x release: expected
		{"v4.2.2", true}, // a release tag that moved: reported
	}
	for _, c := range cases {
		in := "      - uses: octo/act@" + olderSHA + " # " + c.comment + "\n"
		_, warns, err := r.Resolve(in, true, false)
		if err != nil {
			t.Fatalf("%s: %v", c.comment, err)
		}
		got := strings.Contains(strings.Join(warns, "\n"), "has drifted")
		if got != c.drift {
			t.Errorf("# %s: drift reported = %v, want %v (warnings %v)", c.comment, got, c.drift, warns)
		}
	}
}

func TestImageDriftIgnoresSeriesTags(t *testing.T) {
	r := NewComposeResolver()
	r.setClient(&http.Client{Transport: fakeRegistry(t, []string{"1", "1.2", "1.2.0"})})
	notes := captureNotices(t)
	// An image tag that points to a new digest was rebuilt (base image
	// updates): the old pin stays valid, so it is a notice, never a warning.
	// Tags that move to new releases (1, alpine) are not even looked up.
	cases := []struct {
		tag    string
		notice bool
	}{
		{"1", false},
		{"1.2", true},
		{"1.2.0", true},
	}
	for _, c := range cases {
		notes.Reset()
		in := "services:\n  a:\n    image: reg.example/app@" + imageDigest("old") + " # reg.example/app:" + c.tag + "\n"
		_, warns, _ := r.Resolve(in, true, true)
		if len(warns) != 0 {
			t.Errorf("%s: no warning expected, got %v", c.tag, warns)
		}
		if got := strings.Contains(notes.String(), "reg.example/app:"+c.tag+" was rebuilt"); got != c.notice {
			t.Errorf("%s: notice = %v, want %v (%q)", c.tag, got, c.notice, notes.String())
		}
	}
}

func TestGitLabComponentPinWritesPreciseVersion(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.EscapedPath(), "/repository/tags/1"):
			fmt.Fprintf(w, `{"name":"1","commit":{"id":%q}}`, preciseSHA)
		case strings.HasSuffix(r.URL.EscapedPath(), "/repository/tags/2"):
			fmt.Fprintf(w, `{"name":"2","commit":{"id":%q}}`, olderSHA)
		case strings.HasSuffix(r.URL.EscapedPath(), "/repository/tags"):
			fmt.Fprintf(w, `[{"name":"1.4.0","commit":{"id":%q}},{"name":"1.3.0","commit":{"id":%q}}]`, preciseSHA, olderSHA)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	r := NewGitLabResolver("https://gitlab.example.com", "", nil)
	r.client = &http.Client{Transport: rewriteHost(srv.URL)}
	const host = "gitlab.example.com"

	cases := []struct{ ref, want string }{
		{"1", "# 1.4.0"},
		{"2", "# 2\n"}, // no 2.x.y release listed on that commit
	}
	for _, c := range cases {
		in := "include:\n  - component: " + host + "/grp/proj/comp@" + c.ref + "\n"
		got, warns, err := r.Resolve(in, true, false)
		if err != nil || len(warns) != 0 {
			t.Fatalf("%s: err=%v warns=%v", c.ref, err, warns)
		}
		if !strings.Contains(got, c.want) {
			t.Errorf("%s: got %q, want %q", c.ref, got, c.want)
		}
	}
}

func TestTerraformPinWritesPreciseVersion(t *testing.T) {
	adv := pktLine("# service=git-upload-pack\n") + "0000" +
		pktLine(preciseSHA+" refs/tags/v1\n") +
		pktLine(preciseSHA+" refs/tags/v1.3.0\n") +
		pktLine(olderSHA+" refs/tags/v2\n") +
		"0000"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/x-git-upload-pack-advertisement")
		fmt.Fprint(w, adv)
	}))
	defer srv.Close()
	r := NewTerraformResolver("", "", "", "", "")
	r.setClient(&http.Client{Transport: rewriteHost(srv.URL)})

	cases := []struct{ ref, want string }{
		{"v1", "?ref=" + preciseSHA + `" # v1.3.0`},
		{"v2", "?ref=" + olderSHA + `" # v2` + "\n"}, // no v2.x.y tag: keep the alias
	}
	for _, c := range cases {
		in := "module \"m\" {\n  source = \"git::https://example.com/org/m.git?ref=" + c.ref + "\"\n}\n"
		got, warns, err := r.Resolve(in, true, false)
		if err != nil || len(warns) != 0 {
			t.Fatalf("%s: err=%v warns=%v", c.ref, err, warns)
		}
		if !strings.Contains(got, c.want) {
			t.Errorf("%s: got %q, want %q", c.ref, got, c.want)
		}
	}
}
