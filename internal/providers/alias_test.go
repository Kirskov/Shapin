package providers

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestIsGitAlias(t *testing.T) {
	for ref, want := range map[string]bool{
		"v4": true, "v4.1": true, "main": true, "stable": true, "Nightly": true,
		"v4.1.2": false, "1.2.3": false, "v4.1.2-rc1": false, preciseSHA: false,
	} {
		if got := isGitAlias(ref); got != want {
			t.Errorf("isGitAlias(%q) = %v, want %v", ref, got, want)
		}
	}
}

func TestReleaseOf(t *testing.T) {
	cases := []struct {
		tag, annotated, want string
		ok                   bool
	}{
		{"1.23", "1.23.12-bookworm", "1.23.12-bookworm", true},
		{"slim", "3.15.3-slim-trixie", "3.15.3-slim-trixie", true},
		{"3", "3.25.1", "3.25.1", true},
		{"alpine", "26-alpine", "", false}, // itself a series
		{"16.4", "16.4", "", false},        // not more precise
		{"20", "20", "", false},
		{"1.23", "1.24.1", "", false}, // another series
		{"slim", "", "", false},       // no annotation
		{"slim", "bookworm", "", false},
	}
	for _, c := range cases {
		got, ok := releaseOf(c.tag, c.annotated)
		if got != c.want || ok != c.ok {
			t.Errorf("releaseOf(%q, %q) = (%q, %v), want (%q, %v)", c.tag, c.annotated, got, ok, c.want, c.ok)
		}
	}
}

// annotatedRegistry serves reg.example/app: every tag has a digest, and the
// tags of versions carry the org.opencontainers.image.version annotation.
func annotatedRegistry(versions map[string]string) *hostMux {
	return &hostMux{handlers: map[string]http.HandlerFunc{
		"reg.example": func(w http.ResponseWriter, r *http.Request) {
			if !strings.Contains(r.URL.Path, "/manifests/") {
				http.NotFound(w, r)
				return
			}
			tag := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
			w.Header().Set(dockerContentDigest, imageDigest(tag))
			w.Header().Set("Content-Type", "application/vnd.oci.image.index.v1+json")
			if r.Method != http.MethodGet {
				return
			}
			ann := map[string]string{}
			if v, ok := versions[tag]; ok {
				ann[imageVersionAnnotation] = v
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"manifests": []any{
				map[string]any{"platform": map[string]string{"os": "unknown"},
					"annotations": map[string]string{imageVersionAnnotation: "attestation"}},
				map[string]any{"platform": map[string]string{"os": "linux"}, "annotations": ann},
			}})
		},
	}}
}

func TestImageAliasReport(t *testing.T) {
	mux := annotatedRegistry(map[string]string{
		"1.23": "1.23.12-bookworm", "16.4": "16.4", "alpine": "26-alpine", "slim": "3.15.3-slim-trixie",
		"bad": "1.2.3$(reboot)",
	})
	cases := []struct {
		tag, warn string
	}{
		{"1.23", "reg.example/app:1.23 is an alias that moves to new releases: use reg.example/app:1.23.12-bookworm"},
		{"slim", "use reg.example/app:3.15.3-slim-trixie"},
		{"alpine", "reg.example/app:alpine is an alias that moves to new releases: use a release tag"},
		{"3", "use a release tag"}, // no annotation
		{"16.4", ""},               // two numbers, the manifest says it is a release
		{"1.2.3", ""},              // release
		{"latest", "avoid"},        // its own warning, not an alias one
	}
	for _, report := range []bool{true, false} {
		for _, c := range cases {
			r := NewComposeResolver()
			r.setClient(&http.Client{Transport: mux})
			if report {
				r.ReportAliases()
			}
			for _, in := range []string{
				"services:\n  a:\n    image: reg.example/app:" + c.tag + "\n",                                              // pinning
				"services:\n  a:\n    image: reg.example/app@" + imageDigest(c.tag) + " # reg.example/app:" + c.tag + "\n", // check
			} {
				if c.tag == "latest" && strings.Contains(in, "@") {
					continue
				}
				_, warns, _ := r.Resolve(in, true, true)
				joined := strings.Join(warns, "\n")
				want := c.warn
				if !report && want != "avoid" {
					want = ""
				}
				if (want == "") != (joined == "") || !strings.Contains(joined, want) {
					t.Errorf("report=%v %q: warnings %q, want %q", report, in, joined, want)
				}
				if strings.Contains(joined, "reboot") {
					t.Errorf("printed an unsafe registry value: %q", joined)
				}
			}
		}
	}
}

func TestGitAliasReport(t *testing.T) {
	cases := []struct {
		name, in   string
		listStatus int
		pin        bool
		warn       string
	}{
		{"pinned on a series", "      - uses: octo/act@" + preciseSHA + " # v4\n", http.StatusOK, false,
			"octo/act@v4 is an alias that moves to new releases: use v4.2.2"},
		{"pinned on a release", "      - uses: octo/act@" + preciseSHA + " # v4.2.2\n", http.StatusOK, false, ""},
		{"pinned on a branch", "      - uses: octo/act@" + preciseSHA + " # main\n", http.StatusOK, false,
			"octo/act@main is an alias that moves to new releases: use a release tag"},
		{"pinning writes the release", "      - uses: octo/act@v4\n", http.StatusOK, true, ""},
		{"pinning without a listing", "      - uses: octo/act@v4\n", http.StatusInternalServerError, true,
			"octo/act@v4 is an alias that moves to new releases: use a release tag"},
	}
	for _, report := range []bool{true, false} {
		for _, c := range cases {
			srv := fakeGitHubTags(t, c.listStatus)
			r := NewGitHubResolverWithClient("", &http.Client{Transport: rewriteHost(srv.URL)})
			if report {
				r.ReportAliases()
			}
			_, warns, err := r.Resolve(c.in, true, false)
			srv.Close()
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
		}
	}
}

// With --update, a tag rebuilt on a new digest gets that digest, unless the
// image is ignored or a cooldown is set (release dates are unknown).
func TestUpdateRefreshesRebuiltTag(t *testing.T) {
	mux := fakeRegistry(t, []string{"1.2.0", "1.2.0-alpine", "0.9.0", "0.9.1"})
	in := "services:\n  a:\n    image: reg.example/app@" + imageDigest("old") + " # reg.example/app:1.2.0\n"
	refreshed := "services:\n  a:\n    image: reg.example/app@" + imageDigest("1.2.0") + " # reg.example/app:1.2.0\n"
	cases := []struct {
		name   string
		policy *UpdatePolicy
		in     string
		want   string
	}{
		{"rebuilt", mustPolicy(t, UpdatePatch, 0), in, refreshed},
		{"up to date", mustPolicy(t, UpdatePatch, 0), refreshed, refreshed},
		{"ignored", mustPolicy(t, UpdatePatch, 0, "reg.example/*"), in, in},
		{"cooldown", mustPolicy(t, UpdatePatch, 7), in, in},
	}
	for _, c := range cases {
		r := NewComposeResolver()
		r.setClient(&http.Client{Transport: mux})
		r.UseUpdatePolicy(c.policy)
		if out, _, _ := r.Resolve(c.in, true, true); out != c.want {
			t.Errorf("%s:\n got %q\nwant %q", c.name, out, c.want)
		}
	}
}

// GitLab services and `name:` keys pinned earlier are checked like `image:`
// keys: rebuilt digests get a notice, aliases a warning.
func TestGitLabPinnedServicesChecked(t *testing.T) {
	notes := captureNotices(t)
	d := imageDigest
	in := "job:\n" +
		"  image:\n    name: reg.example/app@" + d("alpine") + " # reg.example/app:alpine\n" +
		"  services:\n" +
		"    - reg.example/app@" + d("old") + " # reg.example/app:1.2.0\n" +
		"    - name: reg.example/app@" + d("1.2.3") + " # reg.example/app:1.2.3\n" +
		"  artifacts:\n    name: coverage:report\n"
	for _, report := range []bool{true, false} {
		notes.Reset()
		r := NewGitLabResolver("", "", nil)
		r.docker.client = &http.Client{Transport: annotatedRegistry(map[string]string{"alpine": "26-alpine"})}
		if report {
			r.ReportAliases()
		}
		out, warns, err := r.Resolve(in, false, true)
		if err != nil || out != in {
			t.Fatalf("report=%v: err=%v, content changed:\n%s", report, err, out)
		}
		joined := strings.Join(warns, "\n")
		if got := strings.Contains(joined, "reg.example/app:alpine is an alias"); got != report || strings.Count(joined, "alias") > 1 {
			t.Errorf("report=%v: warnings %q", report, joined)
		}
		if !strings.Contains(notes.String(), "reg.example/app:1.2.0 was rebuilt") || strings.Contains(notes.String(), "1.2.3") {
			t.Errorf("report=%v: notices %q", report, notes.String())
		}
	}
}
