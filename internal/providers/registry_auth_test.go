package providers

import (
	"encoding/base64"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
)

const (
	testRegUser   = "robot"
	testRegSecret = "s3cr3t-registry-password"
	testDigest    = "sha256:" + "abababababababababababababababababababababababababababababababab"
)

var testBasic = "Basic " + base64.StdEncoding.EncodeToString([]byte(testRegUser+":"+testRegSecret))

// hostMux is a fake transport that dispatches requests by host and records
// which host received which Authorization header.
type hostMux struct {
	mu       sync.Mutex
	handlers map[string]http.HandlerFunc
	seen     []string // "host authorization"
}

func (m *hostMux) RoundTrip(req *http.Request) (*http.Response, error) {
	m.mu.Lock()
	m.seen = append(m.seen, req.URL.Host+" "+req.Header.Get("Authorization"))
	h := m.handlers[req.URL.Host]
	m.mu.Unlock()
	if h == nil {
		return nil, fmt.Errorf("unexpected request to %s", req.URL.Host)
	}
	rec := httptest.NewRecorder()
	h(rec, req)
	return rec.Result(), nil
}

// basicSentTo returns the hosts that received the test credentials.
func (m *hostMux) basicSentTo() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	var hosts []string
	for _, s := range m.seen {
		if host, authz, _ := strings.Cut(s, " "); authz == testBasic {
			hosts = append(hosts, host)
		}
	}
	return hosts
}

func (m *hostMux) contacted(host string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, s := range m.seen {
		if strings.HasPrefix(s, host+" ") {
			return true
		}
	}
	return false
}

// tokenService issues "tok" only to clients presenting the test credentials.
func tokenService(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") != testBasic {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	fmt.Fprint(w, `{"token":"tok"}`)
}

// privateRegistry serves the manifest only with the bearer token "tok", and
// challenges with the given realm otherwise.
func privateRegistry(realm string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/v2/token") {
			tokenService(w, r)
			return
		}
		if r.Header.Get("Authorization") != "Bearer tok" {
			w.Header().Set("Www-Authenticate", `Bearer realm="`+realm+`",service="reg",scope="repository:team/app:pull"`)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set(dockerContentDigest, testDigest)
	}
}

// withoutTokenEndpoint makes the pre-guessed /v2/token endpoint absent, so
// that the registry's challenge is followed.
func withoutTokenEndpoint(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v2/token" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		h(w, r)
	}
}

func credsFor(hosts ...string) *RegistryCredentials {
	c := &RegistryCredentials{
		auths:       map[string]credential{},
		credHelpers: map[string]string{},
		helperKeys:  map[string]string{},
		cache:       map[string]credentialLookup{},
		runHelper: func(string, string) (credential, bool, error) {
			panic("no helper expected")
		},
	}
	for _, h := range hosts {
		c.auths[normalizeRegistryHost(h)] = credential{testRegUser, testRegSecret}
	}
	return c
}

func newTestDocker(mux *hostMux, creds *RegistryCredentials) *dockerResolver {
	d := newDockerResolver()
	d.client = &http.Client{Transport: mux}
	d.creds = creds
	return d
}

func assertNoSecret(t *testing.T, err error) {
	t.Helper()
	if err != nil && (strings.Contains(err.Error(), testRegSecret) || strings.Contains(err.Error(), testBasic[6:])) {
		t.Fatalf("error leaks the credential: %v", err)
	}
}

func TestPrivateRegistrySameHostRealm(t *testing.T) {
	mux := &hostMux{handlers: map[string]http.HandlerFunc{
		"reg.example.com": privateRegistry("https://reg.example.com/v2/token"),
	}}
	got, err := newTestDocker(mux, credsFor("reg.example.com")).fetchDigest("reg.example.com/team/app", "1.0")
	if err != nil || got != testDigest {
		t.Fatalf("got %q, %v", got, err)
	}
	for _, h := range mux.basicSentTo() {
		if h != "reg.example.com" {
			t.Errorf("credentials sent to %s", h)
		}
	}
}

func TestPrivateRegistryWithPort(t *testing.T) {
	mux := &hostMux{handlers: map[string]http.HandlerFunc{
		"reg.local:5000": privateRegistry("https://reg.local:5000/v2/token"),
	}}
	// Credentials for the same host on another port must not be used.
	_, err := newTestDocker(mux, credsFor("reg.local")).fetchDigest("reg.local:5000/team/app", "1.0")
	if err == nil {
		t.Fatal("credentials stored for reg.local were used for reg.local:5000")
	}
	if len(mux.basicSentTo()) != 0 {
		t.Errorf("credentials sent to %v", mux.basicSentTo())
	}

	mux.seen = nil
	got, err := newTestDocker(mux, credsFor("reg.local:5000")).fetchDigest("reg.local:5000/team/app", "1.0")
	if err != nil || got != testDigest {
		t.Fatalf("got %q, %v", got, err)
	}
}

// When a registry's challenge points to a token service on another host, the
// credentials are not sent there.
func TestPrivateRegistryForeignRealmGetsNoCredentials(t *testing.T) {
	mux := &hostMux{handlers: map[string]http.HandlerFunc{
		"reg.example.com":  withoutTokenEndpoint(privateRegistry("https://evil.example.net/token")),
		"evil.example.net": tokenService,
	}}
	d := newTestDocker(mux, credsFor("reg.example.com"))
	_, err := d.fetchDigest("reg.example.com/team/app", "1.0")
	if err == nil || !strings.Contains(err.Error(), "not sent to its token service on evil.example.net") {
		t.Fatalf("expected an explanatory error, got %v", err)
	}
	assertNoSecret(t, err)
	for _, h := range mux.basicSentTo() {
		if h == "evil.example.net" {
			t.Fatal("credentials sent to a foreign token service")
		}
	}
}

func TestPrivateRegistryPlainHTTPRealmGetsNoCredentials(t *testing.T) {
	mux := &hostMux{handlers: map[string]http.HandlerFunc{
		"reg.example.com": func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/v2/token" { // pre-guessed endpoint: absent
				w.WriteHeader(http.StatusNotFound)
				return
			}
			w.Header().Set("Www-Authenticate", `Bearer realm="http://reg.example.com/token"`)
			w.WriteHeader(http.StatusUnauthorized)
		},
	}}
	_, err := newTestDocker(mux, credsFor("reg.example.com")).fetchDigest("reg.example.com/team/app", "1.0")
	if err == nil {
		t.Fatal("expected a failure")
	}
	assertNoSecret(t, err)
	// Only the pre-guessed HTTPS token endpoint may have received them.
	if sent := mux.basicSentTo(); len(sent) > 1 {
		t.Errorf("credentials sent %d times: %v", len(sent), mux.seen)
	}
}

func TestBasicAuthRegistry(t *testing.T) {
	mux := &hostMux{handlers: map[string]http.HandlerFunc{
		"reg.example.com": func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/v2/token" {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			if r.Header.Get("Authorization") != testBasic {
				w.Header().Set("Www-Authenticate", `Basic realm="registry"`)
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			w.Header().Set(dockerContentDigest, testDigest)
		},
	}}
	got, err := newTestDocker(mux, credsFor("reg.example.com")).fetchDigest("reg.example.com/team/app", "1.0")
	if err != nil || got != testDigest {
		t.Fatalf("got %q, %v", got, err)
	}

	// Without credentials, a Basic challenge is a plain authentication error.
	_, err = newTestDocker(mux, nil).fetchDigest("reg.example.com/team/app", "1.0")
	if err == nil || !strings.Contains(err.Error(), "requires authentication") {
		t.Fatalf("expected an authentication error, got %v", err)
	}
}

// Credentials stored for one registry are never sent to another one.
func TestCredentialsNotSentToOtherRegistries(t *testing.T) {
	mux := &hostMux{handlers: map[string]http.HandlerFunc{
		"other.example.com": privateRegistry("https://other.example.com/v2/token"),
	}}
	_, err := newTestDocker(mux, credsFor("reg.example.com")).fetchDigest("other.example.com/team/app", "1.0")
	if err == nil {
		t.Fatal("expected a failure: other.example.com has no credentials")
	}
	if sent := mux.basicSentTo(); len(sent) != 0 {
		t.Errorf("credentials sent to %v", sent)
	}
}

// A credentialed request is never redirected: the credential cannot follow
// a Location header to another host.
func TestCredentialedRequestsDoNotFollowRedirects(t *testing.T) {
	mux := &hostMux{handlers: map[string]http.HandlerFunc{
		"reg.example.com": func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "https://evil.example.net"+r.URL.RequestURI(), http.StatusTemporaryRedirect)
		},
		"evil.example.net": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set(dockerContentDigest, testDigest)
		},
	}}
	_, err := newTestDocker(mux, credsFor("reg.example.com")).fetchDigest("reg.example.com/team/app", "1.0")
	if err == nil {
		t.Fatal("expected the redirect to be refused")
	}
	if mux.contacted("evil.example.net") {
		t.Error("a credentialed request followed a redirect to another host")
	}
}

func TestDockerHubCredentials(t *testing.T) {
	mux := &hostMux{handlers: map[string]http.HandlerFunc{
		"auth.docker.io": tokenService,
		"registry-1.docker.io": func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") != "Bearer tok" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			w.Header().Set(dockerContentDigest, testDigest)
		},
	}}
	got, err := newTestDocker(mux, credsFor("https://index.docker.io/v1/")).fetchDigest("team/private", "1.0")
	if err != nil || got != testDigest {
		t.Fatalf("got %q, %v", got, err)
	}
	if sent := mux.basicSentTo(); len(sent) != 1 || sent[0] != "auth.docker.io" {
		t.Errorf("credentials sent to %v, want only auth.docker.io", sent)
	}
}

// Without --registry-auth (nil credentials), no Basic header is ever sent.
func TestAnonymousByDefault(t *testing.T) {
	mux := &hostMux{handlers: map[string]http.HandlerFunc{
		"reg.example.com": privateRegistry("https://reg.example.com/v2/token"),
	}}
	_, _ = newTestDocker(mux, nil).fetchDigest("reg.example.com/team/app", "1.0")
	for _, s := range mux.seen {
		if strings.Contains(s, "Basic ") {
			t.Fatalf("anonymous resolver sent credentials: %s", s)
		}
	}
}

func TestMayReceiveCredentials(t *testing.T) {
	cases := []struct {
		registry, target string
		want             bool
	}{
		{"reg.example.com", "reg.example.com", true},
		{"reg.example.com", "REG.example.com", true},
		{"reg.example.com", "reg.example.com:5000", false},
		{"reg.example.com:5000", "reg.example.com", false},
		{"reg.example.com", "auth.example.com", false},
		{"reg.example.com", "reg.example.com.evil.net", false},
		{"registry-1.docker.io", "auth.docker.io", true},
		{"docker.io", "auth.docker.io", true},
		{"registry.gitlab.com", "gitlab.com", true},
		{"gitlab.com", "registry.gitlab.com", false},
		{"ghcr.io", "auth.docker.io", false},
	}
	for _, c := range cases {
		if got := mayReceiveCredentials(c.registry, c.target); got != c.want {
			t.Errorf("mayReceiveCredentials(%q, %q) = %v, want %v", c.registry, c.target, got, c.want)
		}
	}
}

func writeDockerConfig(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestLoadRegistryCredentials(t *testing.T) {
	enc := func(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }
	path := writeDockerConfig(t, `{
		"auths": {
			"https://index.docker.io/v1/": {"auth": "`+enc("hubuser:hubpass")+`"},
			"reg.example.com:5000": {"auth": "`+enc("u:p:with:colons")+`"},
			"https://legacy.example.com/v1/": {"username": "lu", "password": "lp"},
			"broken.example.com": {"auth": "not base64!"},
			"token-only.example.com": {"identitytoken": "refresh"},
			"helped.example.com": {}
		},
		"credHelpers": {"helped.example.com": "fake"}
	}`)
	c, err := LoadRegistryCredentials(path)
	if err != nil {
		t.Fatal(err)
	}
	var helperCalls []string
	c.runHelper = func(helper, server string) (credential, bool, error) {
		helperCalls = append(helperCalls, helper+" "+server)
		return credential{"hu", "hp"}, true, nil
	}

	want := map[string]*credential{
		"registry-1.docker.io":   {"hubuser", "hubpass"},
		"docker.io":              {"hubuser", "hubpass"},
		"reg.example.com:5000":   {"u", "p:with:colons"},
		"legacy.example.com":     {"lu", "lp"},
		"helped.example.com":     {"hu", "hp"},
		"reg.example.com":        nil,
		"broken.example.com":     nil,
		"token-only.example.com": nil,
	}
	for host, w := range want {
		got, ok, err := c.lookup(host)
		if err != nil {
			t.Fatalf("%s: %v", host, err)
		}
		if (w == nil) == ok || (w != nil && got != *w) {
			t.Errorf("%s: got %+v ok=%v, want %+v", host, got, ok, w)
		}
	}
	if len(helperCalls) != 1 || helperCalls[0] != "fake helped.example.com" {
		t.Errorf("helper calls = %q", helperCalls)
	}
	c.lookup("helped.example.com")
	if len(helperCalls) != 1 {
		t.Error("helper results must be cached")
	}
}

func TestCredsStoreDockerHubServerAddress(t *testing.T) {
	c, err := LoadRegistryCredentials(writeDockerConfig(t, `{"credsStore": "desktop"}`))
	if err != nil {
		t.Fatal(err)
	}
	var server string
	c.runHelper = func(_, s string) (credential, bool, error) { server = s; return credential{}, false, nil }
	if _, ok, _ := c.lookup("registry-1.docker.io"); ok || server != dockerHubLegacyKey {
		t.Errorf("Docker Hub must be looked up as %q, got %q (ok=%v)", dockerHubLegacyKey, server, ok)
	}
}

func TestLoadRegistryCredentialsErrorsDoNotLeak(t *testing.T) {
	if _, err := LoadRegistryCredentials(filepath.Join(t.TempDir(), "missing.json")); err == nil {
		t.Error("expected an error for a missing file")
	}
	_, err := LoadRegistryCredentials(writeDockerConfig(t, `{"auths": {"x": {"auth": "`+testRegSecret+`"`))
	if err == nil {
		t.Fatal("expected a parse error")
	}
	assertNoSecret(t, err)
}

func TestRunCredentialHelper(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script helper")
	}
	dir := t.TempDir()
	script := func(name, body string) {
		if err := os.WriteFile(filepath.Join(dir, credHelperPrefix+name), []byte("#!/bin/sh\n"+body), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	script("ok", `read server; [ "$server" = "reg.example.com" ] && echo '{"ServerURL":"reg.example.com","Username":"`+testRegUser+`","Secret":"`+testRegSecret+`"}'`)
	script("missing", `echo "credentials not found in native keychain" >&2; exit 1`)
	script("identity", `echo '{"Username":"<token>","Secret":"refresh"}'`)
	script("garbage", `echo 'not json `+testRegSecret+`'`)
	t.Setenv("PATH", dir)

	cred, ok, err := runCredentialHelper("ok", "reg.example.com")
	if err != nil || !ok || cred != (credential{testRegUser, testRegSecret}) {
		t.Errorf("ok helper: %+v %v %v", cred, ok, err)
	}
	if _, ok, err := runCredentialHelper("missing", "reg.example.com"); ok || err != nil {
		t.Errorf("missing credentials must be reported as absent, got ok=%v err=%v", ok, err)
	}
	if _, ok, err := runCredentialHelper("identity", "reg.example.com"); ok || err != nil {
		t.Errorf("identity tokens are not supported, got ok=%v err=%v", ok, err)
	}
	_, _, err = runCredentialHelper("garbage", "reg.example.com")
	if err == nil {
		t.Error("invalid helper output must be an error")
	}
	assertNoSecret(t, err)
	if _, _, err := runCredentialHelper("absent", "reg.example.com"); err == nil {
		t.Error("a helper missing from PATH must be an error")
	}
	for _, name := range []string{"../../bin/sh", "/bin/sh", "a b", "", "-x"} {
		if _, _, err := runCredentialHelper(name, "reg.example.com"); err == nil || !strings.Contains(err.Error(), "invalid helper name") {
			t.Errorf("helper name %q must be rejected, got %v", name, err)
		}
	}
}

func TestDefaultDockerConfigPath(t *testing.T) {
	t.Setenv("DOCKER_CONFIG", "/custom/dir")
	if p, _ := DefaultDockerConfigPath(); p != filepath.Join("/custom/dir", "config.json") {
		t.Errorf("DOCKER_CONFIG not honoured: %s", p)
	}
	t.Setenv("DOCKER_CONFIG", "")
	t.Setenv("HOME", "/home/someone")
	if p, _ := DefaultDockerConfigPath(); runtime.GOOS != "windows" && p != "/home/someone/.docker/config.json" {
		t.Errorf("default path = %s", p)
	}
}

// End to end: a Dockerfile image on a private registry with a port is pinned
// with the credentials saved for that host:port.
func TestDockerfilePrivateRegistryWithPort(t *testing.T) {
	mux := &hostMux{handlers: map[string]http.HandlerFunc{
		"reg.local:5000": privateRegistry("https://reg.local:5000/v2/token"),
	}}
	r := NewDockerfileResolver()
	r.setClient(&http.Client{Transport: mux})
	r.UseRegistryCredentials(credsFor("reg.local:5000"))

	got, warns, err := r.Resolve("FROM reg.local:5000/team/app:1.0\n", true, true)
	if err != nil || len(warns) != 0 {
		t.Fatalf("err=%v warns=%v", err, warns)
	}
	want := "# reg.local:5000/team/app:1.0\nFROM reg.local:5000/team/app@" + testDigest + "\n"
	if got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}
