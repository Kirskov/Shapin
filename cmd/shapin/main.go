package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/Kirskov/Shapin/internal/providers"
	"github.com/Kirskov/Shapin/internal/scanner"
)

// Version, Commit and Date are set at build time via ldflags.
var (
	Version = "dev"
	Commit  = "unknown"
	Date    = "unknown"
)

// Exit codes.
const (
	exitOK    = 0
	exitError = 1 // runtime error or failed --check
	exitUsage = 2 // invalid command line (same as the flag package)
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr, os.Getenv, scanner.Run))
}

// run is the testable body of main: it parses args, builds the configuration
// and runs the scan, returning the process exit code.
func run(args []string, stdout, stderr io.Writer, getenv func(string) string, scan func(scanner.Config) error) int {
	cfg, showVersion, err := parseConfig(args, stderr, getenv)
	switch {
	case errors.Is(err, flag.ErrHelp):
		return exitOK
	case errors.Is(err, errUsage):
		return exitUsage // the flag package already printed the error and usage
	case err != nil:
		fmt.Fprintf(stderr, "error: %v\n", err)
		return exitError
	}

	if showVersion {
		fmt.Fprintf(stdout, "%s (commit: %s, date: %s)\n", Version, Commit, Date)
		return exitOK
	}

	if err := scan(cfg); err != nil {
		if errors.Is(err, scanner.ErrCheckFailed) {
			fmt.Fprintf(stderr, "\n%v\n", err)
		} else {
			fmt.Fprintf(stderr, "error: %v\n", err)
		}
		return exitError
	}
	return exitOK
}

// errUsage marks command-line parsing errors.
var errUsage = errors.New("invalid usage")

// parseConfig parses the command line, merges the config file and the
// environment, and validates the result. Precedence: CLI flags, then the
// config file, then environment variables (tokens only). showVersion is true
// when --version/-v was given; the configuration is then not loaded.
func parseConfig(args []string, stderr io.Writer, getenv func(string) string) (cfg scanner.Config, showVersion bool, err error) {
	fs := flag.NewFlagSet("shapin", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() { printUsage(fs, stderr) }

	configPath := fs.String("config", "", "path to config file (default: .shapin.json, .config/shapin.json or .config/.shapin.json)")
	path := fs.String("path", ".", "path to the project to scan")
	dryRun := fs.Bool("dry-run", true, "show changes without writing files")
	check := fs.Bool("check", false, "CI mode: never write files, exit 1 if any ref is unpinned, has drifted or cannot be verified")
	githubToken := fs.String("github-token", "", "GitHub API token (default: $GITHUB_TOKEN)")
	gitlabToken := fs.String("gitlab-token", "", "GitLab API token (default: $GITLAB_TOKEN)")
	gitlabHost := fs.String("gitlab-host", "https://gitlab.com", "GitLab host URL")
	forgejoHost := fs.String("forgejo-host", "", "Forgejo instance URL (default: "+providers.DefaultForgejoHost+")")
	forgejoToken := fs.String("forgejo-token", "", "Forgejo API token (default: $FORGEJO_TOKEN)")
	giteaActionsURL := fs.String("gitea-actions-url", "", "where Gitea downloads short action refs: its DEFAULT_ACTIONS_URL, or the instance URL if set to 'self' (default: "+providers.DefaultGiteaActionsURL+")")
	giteaToken := fs.String("gitea-token", "", "Gitea API token, sent only to --gitea-actions-url (default: $GITEA_TOKEN)")
	pinActions := fs.Bool("pin-refs", true, "pin CI component/action and Terraform module refs to SHAs")
	pinImages := fs.Bool("pin-images", true, "pin Docker image: tags to digests")
	update := fs.String("update", providers.UpdateNone, "update pinned refs and images to newer tags, up to this level: none, patch, minor, major")
	updateCooldown := fs.Int("update-cooldown-days", 0, "with --update: only move to tags at least this many days old (not supported for Terraform modules and images)")
	failOnUpdate := fs.Bool("fail-on-update", false, "with --check and --update: also fail when a pinned ref or image has an allowed update")
	updateIgnore := fs.String("update-ignore", "", "with --update: comma-separated dependencies never updated (e.g. 'actions/checkout,my-org/*')")
	verbose := fs.Bool("verbose", false, "text output: also list the refs that are already pinned")
	registryAuth := fs.Bool("registry-auth", false, "use the Docker CLI credentials ($DOCKER_CONFIG or ~/.docker/config.json) for private registries; each credential is sent only to its own registry")
	exclude := fs.String("exclude", "", "comma-separated glob patterns to exclude (e.g. '.github/workflows/skip.yml')")
	output := fs.String("output", "", "write output to file instead of stdout")
	format := fs.String("format", "text", "output format: text, json, sarif")
	version := fs.Bool("version", false, "print version and exit")
	fs.BoolVar(version, "v", false, "print version and exit")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return cfg, false, err
		}
		return cfg, false, fmt.Errorf("%w: %v", errUsage, err)
	}
	if *version {
		return cfg, true, nil
	}
	// Shapin takes no positional arguments: `shapin ./repo` would otherwise
	// silently scan the current directory instead of ./repo.
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "unexpected argument %q: use --path to choose the directory to scan\n", fs.Arg(0))
		fs.Usage()
		return cfg, false, fmt.Errorf("%w: unexpected argument %q", errUsage, fs.Arg(0))
	}

	// Track which flags were explicitly set on the CLI so config file
	// values don't override them.
	explicitly := make(map[string]bool)
	fs.Visit(func(f *flag.Flag) { explicitly[f.Name] = true })

	cfg = scanner.Config{
		Path:               *path,
		DryRun:             *dryRun,
		Check:              *check,
		GitHubToken:        *githubToken,
		GitLabToken:        *gitlabToken,
		GitLabHost:         *gitlabHost,
		ForgejoHost:        *forgejoHost,
		ForgejoToken:       *forgejoToken,
		GiteaActionsURL:    *giteaActionsURL,
		GiteaToken:         *giteaToken,
		PinActions:         *pinActions,
		PinImages:          *pinImages,
		Verbose:            *verbose,
		Update:             *update,
		UpdateCooldownDays: *updateCooldown,
		UpdateIgnore:       splitPatterns(*updateIgnore),
		FailOnUpdate:       *failOnUpdate,
		RegistryAuth:       *registryAuth, // deliberately not settable from the config file
		Exclude:            splitPatterns(*exclude),
		Output:             *output,
		Format:             *format,
		Version:            Version,
	}

	cfgFile, err := scanner.LoadConfigFile(*configPath)
	if err != nil {
		return cfg, false, err
	}
	cfgFile.ApplyTo(&cfg, explicitly)

	if err := checkConfigHostTokens(cfg, cfgFile, explicitly, getenv); err != nil {
		return cfg, false, err
	}

	// Tokens fall back to the environment only after flags and the config file
	// have been applied. They are deliberately not used as flag defaults: the
	// usage text prints defaults, which would leak secrets to stderr/CI logs.
	envFallback(&cfg.GitHubToken, "GITHUB_TOKEN", getenv)
	envFallback(&cfg.GitLabToken, "GITLAB_TOKEN", getenv)
	envFallback(&cfg.ForgejoToken, "FORGEJO_TOKEN", getenv)
	envFallback(&cfg.GiteaToken, "GITEA_TOKEN", getenv)

	// Check mode never modifies files, whatever --dry-run says.
	if cfg.Check {
		cfg.DryRun = true
	}

	return cfg, false, validate(cfg)
}

// validate checks option values that the flag package cannot.
func validate(cfg scanner.Config) error {
	switch cfg.Format {
	case scanner.FormatText, scanner.FormatJSON, scanner.FormatSARIF:
	default:
		return fmt.Errorf("invalid --format %q: must be text, json, or sarif", cfg.Format)
	}
	for _, host := range []string{cfg.GitLabHost, cfg.ForgejoHost, cfg.GiteaActionsURL} {
		if host != "" && !strings.HasPrefix(host, "https://") {
			return fmt.Errorf("host URL %q must start with https://", host)
		}
	}
	return nil
}

// splitPatterns splits a comma-separated list, dropping empty entries.
func splitPatterns(list string) []string {
	var patterns []string
	for p := range strings.SplitSeq(list, ",") {
		if t := strings.TrimSpace(p); t != "" {
			patterns = append(patterns, t)
		}
	}
	return patterns
}

// checkConfigHostTokens refuses to send a token from the environment to a host
// chosen by the config file. A .shapin.json can be committed in the scanned
// repository (for example in a merge request): if it could set gitlab-host
// while GITLAB_TOKEN comes from the CI environment, the token would go to any
// server its author picks. The host must then come from the command line, or
// the token from the command line or the same config file.
func checkConfigHostTokens(cfg scanner.Config, file *scanner.ConfigFile, explicitly map[string]bool, getenv func(string) string) error {
	if file == nil {
		return nil
	}
	for _, c := range []struct {
		hostFlag, tokenFlag, env string
		fileHost                 *string
		token                    string
		defaults                 []string
	}{
		{"gitlab-host", "gitlab-token", "GITLAB_TOKEN", file.GitLabHost, cfg.GitLabToken, []string{"https://gitlab.com"}},
		{"forgejo-host", "forgejo-token", "FORGEJO_TOKEN", file.ForgejoHost, cfg.ForgejoToken, []string{"", providers.DefaultForgejoHost}},
		{"gitea-actions-url", "gitea-token", "GITEA_TOKEN", file.GiteaActionsURL, cfg.GiteaToken, []string{"", providers.DefaultGiteaActionsURL}},
	} {
		if c.fileHost == nil || explicitly[c.hostFlag] || c.token != "" || getenv(c.env) == "" || isDefaultHost(*c.fileHost, c.defaults) {
			continue
		}
		return fmt.Errorf("the config file sets %s to %q, which would receive $%s: "+
			"a config file committed in the scanned repository must not redirect a token. "+
			"Pass --%s (or --%s) on the command line to confirm",
			c.hostFlag, *c.fileHost, c.env, c.hostFlag, c.tokenFlag)
	}
	return nil
}

// isDefaultHost reports whether host is one of the built-in default hosts.
func isDefaultHost(host string, defaults []string) bool {
	host = strings.TrimRight(host, "/")
	for _, d := range defaults {
		if strings.EqualFold(host, d) {
			return true
		}
	}
	return false
}

func envFallback(dst *string, name string, getenv func(string) string) {
	if *dst == "" {
		*dst = getenv(name)
	}
}

func printUsage(fs *flag.FlagSet, w io.Writer) {
	fmt.Fprintf(w, "Usage: shapin [--flag value ...]\n\n")
	fs.VisitAll(func(f *flag.Flag) {
		if f.Name == "v" {
			return // skip short alias, already shown via --version
		}
		fmt.Fprintf(w, "  --%-20s %s", f.Name, f.Usage)
		if f.DefValue != "" && f.DefValue != "false" {
			fmt.Fprintf(w, " (default: %s)", f.DefValue)
		}
		fmt.Fprintln(w)
	})
}
