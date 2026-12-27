package scanner

// Config holds the configuration for the scanner.
type Config struct {
	Path               string
	DryRun             bool
	Check              bool     // never write; Run returns ErrCheckFailed unless everything is pinned
	RegistryAuth       bool     // send Docker config credentials to the matching registries (CLI only)
	Verbose            bool     // text output: list the refs that are already pinned
	Update             string   // update pinned Git refs up to this level: none (default), patch, minor, major
	UpdateCooldownDays int      // only update to tags whose commit is at least this many days old
	FailOnUpdate       bool     // with Check: available updates fail the check too
	FailOnAlias        bool     // with Check: tags that move (v4, node:alpine) fail the check too
	UpdateIgnore       []string // dependency names or path.Match patterns never updated
	GitHubToken        string
	GitLabToken        string
	GitLabHost         string
	ForgejoHost        string
	ForgejoToken       string
	GiteaActionsURL    string            // where Gitea downloads short action refs (DEFAULT_ACTIONS_URL); empty: github.com
	GiteaToken         string            // sent to GiteaActionsURL only, when it is not github.com
	PinActions         bool              // pin GitHub Actions `uses:` refs
	PinImages          bool              // pin Docker `image:` refs
	Exclude            []string          // glob patterns of relative paths to skip
	TagMappings        map[string]string // stem → image overrides for bare-version inputs (e.g. "TF" → "hashicorp/terraform")
	CustomFiles        []CustomFile      // extra files read with a built-in format
	CustomPatterns     []CustomPattern   // user regexes capturing images in any file
	Output             string            // write output to this file path instead of stdout (optional)
	Format             string            // output format: "text" (default), "json", or "sarif"
	Version            string            // build version injected via ldflags, used in SARIF output
}

// CustomFile makes the files matching Glob be read as the built-in format As
// (github, gitlab, forgejo, gitea, circleci, bitbucket, woodpecker, dockerfile,
// compose, terraform).
type CustomFile struct {
	Glob string `json:"glob"`
	As   string `json:"as"`
}

// CustomPattern pins the images captured by the named group `image` of the
// Image regex in the files matching Files.
type CustomPattern struct {
	Files string `json:"files"`
	Image string `json:"image"`
}
