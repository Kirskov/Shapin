package providers

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestParseImageVersion(t *testing.T) {
	for _, c := range []struct {
		tag    string
		ok     bool
		suffix string
	}{
		{"22", true, ""},
		{"1.27.4", true, ""},
		{"v1.10.0", true, ""},
		{"22-alpine", true, "alpine"},
		{"1.27.4-alpine3.20", true, "alpine3.20"},
		{"3.12-slim-bookworm", true, "slim-bookworm"},
		{"1.0-rc1", false, ""},
		{"2.0.0-beta.2", false, ""},
		{"1.2.3-1", false, ""}, // a revision, not a variant
		{"latest", false, ""},
		{"alpine", false, ""},
	} {
		v, ok := parseImageVersion(c.tag)
		if ok != c.ok || v.suffix != c.suffix {
			t.Errorf("parseImageVersion(%q) = %+v, %v; want ok=%v suffix=%q", c.tag, v, ok, c.ok, c.suffix)
		}
	}
	// Git refs keep rejecting suffixed tags.
	if _, ok := parseVersion("22-alpine"); ok {
		t.Error("parseVersion must reject suffixed tags")
	}
}

func TestImageUpdateKeepsVariant(t *testing.T) {
	p := mustPolicy(t, UpdateMajor, 0)
	tags := []remoteTag{{name: "24"}, {name: "24-alpine"}, {name: "23-alpine"}, {name: "25-alpine-rc1"}, {name: "24-slim"}}
	got, ok, err := p.pickWith(parseImageVersion, "22-alpine", tags, nil)
	if err != nil || !ok || got.name != "24-alpine" {
		t.Fatalf("pick = %+v %v %v, want 24-alpine", got, ok, err)
	}
	got, ok, _ = p.pickWith(parseImageVersion, "22", tags, nil)
	if !ok || got.name != "24" {
		t.Fatalf("pick = %+v %v, want 24", got, ok)
	}
}

// imageDigest is the fake registry's digest for a tag.
func imageDigest(tag string) string {
	h := sha256.Sum256([]byte(tag))
	return "sha256:" + hex.EncodeToString(h[:])
}

// fakeRegistry serves reg.example: tags/list in pages of two (the second
// page link is relative, as Docker Hub sends it) and manifest digests.
// The last page links to another host, which must not be followed.
func fakeRegistry(t *testing.T, tags []string) *hostMux {
	t.Helper()
	return &hostMux{handlers: map[string]http.HandlerFunc{
		"reg.example": func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.URL.Path == "/v2/token":
				http.NotFound(w, r)
			case strings.HasSuffix(r.URL.Path, "/tags/list"):
				page := tags[:2]
				next := `</v2/app/tags/list?last=` + tags[1] + `&n=2>; rel="next"`
				if r.URL.Query().Get("last") != "" {
					page = tags[2:]
					next = `<https://evil.example/v2/app/tags/list?last=x>; rel="next"`
				}
				w.Header().Set("Link", next)
				_ = json.NewEncoder(w).Encode(map[string]any{"name": "app", "tags": page})
			case strings.Contains(r.URL.Path, "/manifests/"):
				tag := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
				if strings.Contains(tag, ":") {
					http.NotFound(w, r) // not a tag
					return
				}
				w.Header().Set(dockerContentDigest, imageDigest(tag))
			default:
				http.NotFound(w, r)
			}
		},
	}}
}

func TestComposeImageUpdate(t *testing.T) {
	mux := fakeRegistry(t, []string{"1.2.0", "1.2-alpine", "1.3-alpine", "1.4.1", "2.0.0", "1.5.0-rc1"})
	r := NewComposeResolver()
	r.setClient(&http.Client{Transport: mux})

	in := "services:\n" +
		"  a:\n    image: reg.example/app@" + imageDigest("1.2.0") + " # reg.example/app:1.2.0\n" +
		"  b:\n    image: \"reg.example/app@" + imageDigest("1.2-alpine") + "\" # reg.example/app:1.2-alpine\n" +
		"  c:\n    image: reg.example/other@" + imageDigest("1.2.0") + " # reg.example/app:1.2.0\n"

	// Without a policy, nothing moves.
	if out, _, _ := r.Resolve(in, true, true); out != in {
		t.Fatalf("updated without a policy:\n%s", out)
	}

	r.UseUpdatePolicy(mustPolicy(t, UpdateMinor, 0))
	out, warns, err := r.Resolve(in, true, true)
	if err != nil || len(warns) != 0 {
		t.Fatalf("err=%v warns=%v", err, warns)
	}
	for _, want := range []string{
		"image: reg.example/app@" + imageDigest("1.4.1") + " # reg.example/app:1.4.1\n",
		"image: \"reg.example/app@" + imageDigest("1.3-alpine") + "\" # reg.example/app:1.3-alpine\n",
		// The comment names another image: left alone.
		"image: reg.example/other@" + imageDigest("1.2.0") + " # reg.example/app:1.2.0\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	if mux.contacted("evil.example") {
		t.Error("followed a pagination link to another host")
	}

	// pin-images=false: images are not updated either.
	if out, _, _ := r.Resolve(in, true, false); out != in {
		t.Errorf("updated with pin-images=false:\n%s", out)
	}

	// update-ignore and cooldown.
	r.UseUpdatePolicy(mustPolicy(t, UpdateMajor, 0, "reg.example/*"))
	if out, _, _ := r.Resolve(in, true, true); out != in {
		t.Errorf("ignored image was updated:\n%s", out)
	}
	r.UseUpdatePolicy(mustPolicy(t, UpdateMajor, 7))
	out, warns, _ = r.Resolve(in, true, true)
	if out != in || len(warns) == 0 || !strings.Contains(warns[0], "release dates are not available") {
		t.Errorf("cooldown: expected no update and a warning, got warns=%v\n%s", warns, out)
	}
}

func TestDockerfileAndGitLabImageUpdate(t *testing.T) {
	mux := fakeRegistry(t, []string{"1.2.0", "1.2.5", "1.3.0", "2.0.0"})
	policy := mustPolicy(t, UpdatePatch, 0)

	df := NewDockerfileResolver()
	df.docker.client = &http.Client{Transport: mux}
	df.UseUpdatePolicy(policy)
	in := "# reg.example/app:1.2.0\nFROM --platform=$BUILDPLATFORM reg.example/app@" + imageDigest("1.2.0") + " AS build\n"
	out, warns, err := df.Resolve(in, true, true)
	want := "# reg.example/app:1.2.5\nFROM --platform=$BUILDPLATFORM reg.example/app@" + imageDigest("1.2.5") + " AS build\n"
	if err != nil || len(warns) != 0 || out != want {
		t.Errorf("Dockerfile: err=%v warns=%v\n got %q\nwant %q", err, warns, out, want)
	}

	gl := NewGitLabResolver("", "", nil)
	gl.docker.client = &http.Client{Transport: mux}
	gl.UseUpdatePolicy(policy)
	d := imageDigest("1.2.0")
	in = "job:\n" +
		"  image:\n    name: reg.example/app@" + d + " # reg.example/app:1.2.0\n" +
		"  services:\n    - reg.example/app@" + d + " # reg.example/app:1.2.0\n" +
		"other:\n  image: ${CI_DEPENDENCY_PROXY_GROUP_IMAGE_PREFIX}/reg.example/app@" + d + " # reg.example/app:1.2.0\n"
	out, _, _ = gl.Resolve(in, false, true)
	if n := strings.Count(out, imageDigest("1.2.5")+" # reg.example/app:1.2.5"); n != 3 {
		t.Errorf("GitLab: %d of 3 images updated:\n%s", n, out)
	}
}

// The version comment of a pinned YAML image is `name:tag`: drift detection
// must look up the tag, not the whole comment.
func TestYAMLImageDrift(t *testing.T) {
	r := NewComposeResolver()
	r.setClient(&http.Client{Transport: fakeRegistry(t, []string{"1.2.0", "1.3.0"})})
	in := "services:\n  a:\n    image: reg.example/app@" + imageDigest("old") + " # reg.example/app:1.2.0\n"
	notes := captureNotices(t)
	_, warns, _ := r.Resolve(in, true, true)
	if len(warns) != 0 || !strings.Contains(notes.String(), "reg.example/app:1.2.0 was rebuilt") ||
		!strings.Contains(notes.String(), shortDigest(imageDigest("1.2.0"))) {
		t.Fatalf("expected a rebuilt notice for reg.example/app:1.2.0, got %v %q", warns, notes.String())
	}
	notes.Reset()
	up := "services:\n  a:\n    image: reg.example/app@" + imageDigest("1.2.0") + " # reg.example/app:1.2.0\n"
	if _, warns, _ = r.Resolve(up, true, true); len(warns) != 0 || notes.Len() != 0 {
		t.Fatalf("up to date pin: expected silence, got %v %q", warns, notes.String())
	}
}
