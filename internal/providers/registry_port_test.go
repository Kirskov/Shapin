package providers

import (
	"net/http"
	"strings"
	"sync"
	"testing"
)

// hostRecorder records the host:port of every request before rewriting it to
// the fake registry.
type hostRecorder struct {
	mu    sync.Mutex
	hosts []string
	next  http.RoundTripper
}

func (h *hostRecorder) RoundTrip(req *http.Request) (*http.Response, error) {
	h.mu.Lock()
	h.hosts = append(h.hosts, req.URL.Host+req.URL.Path)
	h.mu.Unlock()
	return h.next.RoundTrip(req)
}

func newPortTestDocker() (*dockerResolver, *hostRecorder) {
	d := newDockerResolver()
	rec := &hostRecorder{next: newFakeDigestClient(regressionDigest).Transport}
	d.client = &http.Client{Transport: rec}
	return d, rec
}

func TestPinImageWithRegistryPort(t *testing.T) {
	d, rec := newPortTestDocker()
	var warns []string
	got := d.resolveImages("    image: registry.local:5000/team/app:1.0\n", &warns)
	want := "    image: registry.local:5000/team/app@" + regressionDigest + " # registry.local:5000/team/app:1.0\n"
	if got != want {
		t.Errorf("got  %q\nwant %q", got, want)
	}
	found := false
	for _, h := range rec.hosts {
		if h == "registry.local:5000/v2/team/app/manifests/1.0" {
			found = true
		}
	}
	if !found {
		t.Errorf("manifest not requested from registry.local:5000, requests: %v", rec.hosts)
	}
	// Second run: already pinned, drift check must not report anything.
	warns = nil
	if again := d.resolveImages(got, &warns); again != got || len(warns) != 0 {
		t.Errorf("pinned port image must be stable, got %q %v", again, warns)
	}
}

func TestServicesAndInputsWithRegistryPort(t *testing.T) {
	d, _ := newPortTestDocker()
	var warns []string
	got := d.resolveServices("job:\n  services:\n    - localhost:5000/postgres:15\n", &warns)
	if !strings.Contains(got, "- localhost:5000/postgres@"+regressionDigest+" # localhost:5000/postgres:15") {
		t.Errorf("service with port not pinned:\n%s", got)
	}
}

func TestDockerfileFromWithRegistryPort(t *testing.T) {
	r := NewDockerfileResolver()
	r.docker, _ = newPortTestDocker()

	got, _, _ := r.Resolve("FROM --platform=$BUILDPLATFORM registry.local:5000/base:2 AS b\n", false, true)
	want := "# registry.local:5000/base:2\nFROM --platform=$BUILDPLATFORM registry.local:5000/base@" + regressionDigest + " AS b\n"
	if got != want {
		t.Errorf("got  %q\nwant %q", got, want)
	}

	got, _, _ = r.Resolve("ARG TAG=2\nFROM registry.local:5000/base:${TAG}\n", false, true)
	if !strings.HasPrefix(got, "ARG TAG=2@"+regressionDigest+"\n") {
		t.Errorf("build arg with port registry not pinned:\n%s", got)
	}
}
