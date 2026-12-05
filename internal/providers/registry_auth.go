package providers

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

// Registry credentials are read from the Docker CLI configuration
// (~/.docker/config.json) when --registry-auth is set.
//
// Security rules, enforced in this file and in docker.go:
//   - a credential is only ever sent to the registry host it was stored for
//     (exact host, port included), or to that registry's token service when
//     it is on the same host or is a well-known pair (credentialTargets);
//   - only over HTTPS, and never on a redirected request;
//   - credentials never appear in errors, warnings or output.

const (
	dockerHubKey        = "docker.io"                   // canonical host for Docker Hub credentials
	dockerHubLegacyKey  = "https://index.docker.io/v1/" // how the Docker CLI stores Docker Hub entries
	credHelperTimeout   = 10 * time.Second
	credHelperPrefix    = "docker-credential-" // #nosec G101 -- binary name prefix, not a credential
	identityTokenMarker = "<token>"            // credential helpers return this username for identity tokens
)

// credHelperNameRegex restricts helper names so that a config value can only
// select a docker-credential-* binary on PATH, never an arbitrary path.
var credHelperNameRegex = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]*$`)

// credentialTargets lists, for a registry, the other hosts that may receive
// its credentials: the token services it delegates authentication to.
var credentialTargets = map[string][]string{
	dockerHubKey:          {"registry-1.docker.io", "index.docker.io", "auth.docker.io"},
	"registry.gitlab.com": {"gitlab.com"},
}

type credential struct {
	username, password string
}

// RegistryCredentials looks up registry credentials from a Docker config file.
// It is safe for concurrent use.
type RegistryCredentials struct {
	auths       map[string]credential // inline credentials, by normalized host
	credHelpers map[string]string     // per-registry helper, by normalized host
	credsStore  string                // default helper
	helperKeys  map[string]string     // normalized host → server address as stored (passed to helpers)

	runHelper func(helper, serverAddress string) (credential, bool, error)

	mu    sync.Mutex
	cache map[string]credentialLookup
}

type credentialLookup struct {
	cred credential
	ok   bool
	err  error
}

// DefaultDockerConfigPath returns $DOCKER_CONFIG/config.json, or
// ~/.docker/config.json — the file the Docker CLI uses.
func DefaultDockerConfigPath() (string, error) {
	if dir := os.Getenv("DOCKER_CONFIG"); dir != "" {
		return filepath.Join(dir, "config.json"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".docker", "config.json"), nil
}

// LoadRegistryCredentials reads registry credentials from a Docker config file.
func LoadRegistryCredentials(path string) (*RegistryCredentials, error) {
	data, err := os.ReadFile(path) // #nosec G304 — the Docker config path, chosen by the user
	if err != nil {
		return nil, fmt.Errorf("reading docker config: %w", err)
	}
	var file struct {
		Auths map[string]struct {
			Auth          string `json:"auth"`
			Username      string `json:"username"`
			Password      string `json:"password"`
			IdentityToken string `json:"identitytoken"`
		} `json:"auths"`
		CredHelpers map[string]string `json:"credHelpers"`
		CredsStore  string            `json:"credsStore"`
	}
	if err := json.Unmarshal(data, &file); err != nil {
		// Do not wrap the JSON error: it may quote part of the file.
		return nil, fmt.Errorf("parsing docker config %s: invalid JSON", path)
	}

	c := &RegistryCredentials{
		auths:       make(map[string]credential),
		credHelpers: make(map[string]string),
		credsStore:  file.CredsStore,
		helperKeys:  make(map[string]string),
		runHelper:   runCredentialHelper,
		cache:       make(map[string]credentialLookup),
	}
	for key, entry := range file.Auths {
		host := normalizeRegistryHost(key)
		if host == "" {
			continue
		}
		c.helperKeys[host] = key
		cred, ok := decodeAuthEntry(entry.Auth, entry.Username, entry.Password)
		if ok {
			c.auths[host] = cred
		}
		// Entries holding only an identity token (OAuth refresh token) are not
		// supported; with a credsStore they are resolved through the helper.
	}
	for key, helper := range file.CredHelpers {
		if host := normalizeRegistryHost(key); host != "" {
			c.credHelpers[host] = helper
			c.helperKeys[host] = key
		}
	}
	return c, nil
}

// decodeAuthEntry decodes the base64 "user:password" auth field, falling back
// to explicit username/password fields.
func decodeAuthEntry(auth, username, password string) (credential, bool) {
	if auth != "" {
		raw, err := base64.StdEncoding.DecodeString(auth)
		if err != nil {
			return credential{}, false
		}
		user, pass, found := strings.Cut(string(raw), ":")
		if !found || user == "" || pass == "" {
			return credential{}, false
		}
		return credential{user, pass}, true
	}
	if username != "" && password != "" {
		return credential{username, password}, true
	}
	return credential{}, false
}

// normalizeRegistryHost turns a Docker config key ("https://index.docker.io/v1/",
// "registry.example.com:5000", "https://ghcr.io") into a lowercase host[:port].
// All Docker Hub aliases map to dockerHubKey.
func normalizeRegistryHost(key string) string {
	host := strings.TrimSpace(key)
	host = strings.TrimPrefix(host, "https://")
	host = strings.TrimPrefix(host, "http://")
	host, _, _ = strings.Cut(host, "/")
	host = strings.ToLower(host)
	switch host {
	case "docker.io", "index.docker.io", "registry-1.docker.io", "registry.hub.docker.com":
		return dockerHubKey
	}
	return host
}

// lookup returns the credentials stored for registryHost, if any.
func (c *RegistryCredentials) lookup(registryHost string) (credential, bool, error) {
	if c == nil {
		return credential{}, false, nil
	}
	host := normalizeRegistryHost(registryHost)

	c.mu.Lock()
	defer c.mu.Unlock()
	if r, done := c.cache[host]; done {
		return r.cred, r.ok, r.err
	}
	cred, ok, err := c.resolve(host)
	c.cache[host] = credentialLookup{cred, ok, err}
	return cred, ok, err
}

func (c *RegistryCredentials) resolve(host string) (credential, bool, error) {
	// Same precedence as the Docker CLI: per-registry helper, then the
	// default store, then inline credentials.
	helper := c.credHelpers[host]
	if helper == "" {
		if cred, ok := c.auths[host]; ok {
			return cred, true, nil
		}
		helper = c.credsStore
	}
	if helper == "" {
		return credential{}, false, nil
	}
	server := c.helperKeys[host]
	if server == "" {
		server = host
		if host == dockerHubKey {
			server = dockerHubLegacyKey
		}
	}
	cred, ok, err := c.runHelper(helper, server)
	if err != nil {
		return credential{}, false, fmt.Errorf("credential helper %q: %w", helper, err)
	}
	return cred, ok, nil
}

// runCredentialHelper runs `docker-credential-<helper> get` with the server
// address on stdin, following the Docker credential helper protocol.
func runCredentialHelper(helper, serverAddress string) (credential, bool, error) {
	if !credHelperNameRegex.MatchString(helper) {
		return credential{}, false, errors.New("invalid helper name")
	}
	bin, err := exec.LookPath(credHelperPrefix + helper)
	if err != nil {
		return credential{}, false, fmt.Errorf("%s%s not found in PATH", credHelperPrefix, helper)
	}
	ctx, cancel := context.WithTimeout(context.Background(), credHelperTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "get") // #nosec G204 — binary restricted to docker-credential-<validated name> on PATH
	cmd.Stdin = strings.NewReader(serverAddress)
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	if err := cmd.Run(); err != nil {
		// Helpers exit non-zero when nothing is stored for this server; their
		// output is not reported as it could contain sensitive data.
		if ctx.Err() != nil {
			return credential{}, false, errors.New("timed out")
		}
		return credential{}, false, nil
	}
	var out struct {
		Username string `json:"Username"`
		Secret   string `json:"Secret"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &out); err != nil {
		return credential{}, false, errors.New("invalid helper output")
	}
	if out.Username == "" || out.Secret == "" || out.Username == identityTokenMarker {
		return credential{}, false, nil // identity tokens are not supported
	}
	return credential{out.Username, out.Secret}, true, nil
}

// mayReceiveCredentials reports whether credentials stored for registryHost
// may be sent to targetHost (a host[:port] taken from an HTTPS URL).
func mayReceiveCredentials(registryHost, targetHost string) bool {
	reg := normalizeRegistryHost(registryHost)
	target := strings.ToLower(targetHost)
	if target == reg {
		return true
	}
	for _, h := range credentialTargets[reg] {
		if target == h {
			return true
		}
	}
	return false
}

// UseRegistryCredentials enables authenticated registry access for the image
// references handled by a provider. A nil value keeps anonymous access.
func (r *githubResolver) UseRegistryCredentials(c *RegistryCredentials)     { r.docker.creds = c }
func (r *gitlabResolver) UseRegistryCredentials(c *RegistryCredentials)     { r.docker.creds = c }
func (r *forgejoResolver) UseRegistryCredentials(c *RegistryCredentials)    { r.docker.creds = c }
func (r *dockerfileResolver) UseRegistryCredentials(c *RegistryCredentials) { r.docker.creds = c }
func (r *imageOnlyResolver) UseRegistryCredentials(c *RegistryCredentials)  { r.docker.creds = c }
