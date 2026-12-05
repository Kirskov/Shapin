package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"

	"github.com/Kirskov/Shapin/internal/providers"
	"github.com/Kirskov/Shapin/internal/scanner"
)

func init() {
	flag.Usage = func() {
		fmt.Fprintf(os.Stderr, "Usage: shapin [--flag value ...]\n\n")
		flag.VisitAll(func(f *flag.Flag) {
			if f.Name == "v" {
				return // skip short alias, already shown via --version
			}
			fmt.Fprintf(os.Stderr, "  --%-20s %s", f.Name, f.Usage)
			if f.DefValue != "" && f.DefValue != "false" {
				fmt.Fprintf(os.Stderr, " (default: %s)", f.DefValue)
			}
			fmt.Fprintln(os.Stderr)
		})
	}
}

// Version, Commit and Date are set at build time via ldflags.
var (
	Version = "dev"
	Commit  = "unknown"
	Date    = "unknown"
)

func main() {
	configPath := flag.String("config", "", "path to config file (default: .shapin.json)")
	path := flag.String("path", ".", "path to the project to scan")
	dryRun := flag.Bool("dry-run", true, "show changes without writing files")
	check := flag.Bool("check", false, "CI mode: never write files, exit 1 if any ref is unpinned, has drifted or cannot be verified")
	githubToken := flag.String("github-token", "", "GitHub API token (default: $GITHUB_TOKEN)")
	gitlabToken := flag.String("gitlab-token", "", "GitLab API token (default: $GITLAB_TOKEN)")
	gitlabHost := flag.String("gitlab-host", "https://gitlab.com", "GitLab host URL")
	forgejoHost := flag.String("forgejo-host", "", "Forgejo instance URL (default: "+providers.DefaultForgejoHost+")")
	forgejoToken := flag.String("forgejo-token", "", "Forgejo API token (default: $FORGEJO_TOKEN)")
	pinActions := flag.Bool("pin-refs", true, "pin CI component/action and Terraform module refs to SHAs")
	pinImages := flag.Bool("pin-images", true, "pin Docker image: tags to digests")
	exclude := flag.String("exclude", "", "comma-separated glob patterns to exclude (e.g. '.github/workflows/skip.yml')")
	output := flag.String("output", "", "write output to file instead of stdout")
	format := flag.String("format", "text", "output format: text, json, sarif")
	version := flag.Bool("version", false, "print version and exit")
	flag.BoolVar(version, "v", false, "print version and exit")
	flag.Parse()

	if *version {
		fmt.Printf("%s (commit: %s, date: %s)\n", Version, Commit, Date)
		return
	}

	// Track which flags were explicitly set on the CLI so config file
	// values don't override them.
	explicitly := make(map[string]bool)
	flag.Visit(func(f *flag.Flag) { explicitly[f.Name] = true })

	var excludePatterns []string
	if *exclude != "" {
		for p := range strings.SplitSeq(*exclude, ",") {
			if t := strings.TrimSpace(p); t != "" {
				excludePatterns = append(excludePatterns, t)
			}
		}
	}

	cfg := scanner.Config{
		Path:         *path,
		DryRun:       *dryRun,
		Check:        *check,
		GitHubToken:  *githubToken,
		GitLabToken:  *gitlabToken,
		GitLabHost:   *gitlabHost,
		ForgejoHost:  *forgejoHost,
		ForgejoToken: *forgejoToken,
		PinActions:   *pinActions,
		PinImages:    *pinImages,
		Exclude:      excludePatterns,
		Output:       *output,
		Format:       *format,
		Version:      Version,
	}

	cfgFile, err := scanner.LoadConfigFile(*configPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
	cfgFile.ApplyTo(&cfg, explicitly)

	// Tokens fall back to the environment only after flags and the config file
	// have been applied. They are deliberately not used as flag defaults: the
	// usage text prints defaults, which would leak secrets to stderr/CI logs.
	envFallback(&cfg.GitHubToken, "GITHUB_TOKEN")
	envFallback(&cfg.GitLabToken, "GITLAB_TOKEN")
	envFallback(&cfg.ForgejoToken, "FORGEJO_TOKEN")

	// Check mode never modifies files, whatever --dry-run says.
	if cfg.Check {
		cfg.DryRun = true
	}

	if cfg.Format != scanner.FormatText && cfg.Format != scanner.FormatJSON && cfg.Format != scanner.FormatSARIF {
		fmt.Fprintf(os.Stderr, "error: invalid --format %q: must be text, json, or sarif\n", cfg.Format)
		os.Exit(1)
	}

	for _, host := range []string{cfg.GitLabHost, cfg.ForgejoHost} {
		if host != "" && !strings.HasPrefix(host, "https://") {
			fmt.Fprintf(os.Stderr, "error: host URL %q must start with https://\n", host)
			os.Exit(1)
		}
	}

	if err := scanner.Run(cfg); err != nil {
		if errors.Is(err, scanner.ErrCheckFailed) {
			fmt.Fprintf(os.Stderr, "\n%v\n", err)
		} else {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
		}
		os.Exit(1)
	}
}

func envFallback(dst *string, name string) {
	if *dst == "" {
		*dst = os.Getenv(name)
	}
}
