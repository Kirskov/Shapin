package scanner

// Config holds the configuration for the scanner.
type Config struct {
	Path         string
	DryRun       bool
	Check        bool // never write; Run returns ErrCheckFailed unless everything is pinned
	RegistryAuth bool // send Docker config credentials to the matching registries (CLI only)
	GitHubToken  string
	GitLabToken  string
	GitLabHost   string
	ForgejoHost  string
	ForgejoToken string
	PinActions   bool              // pin GitHub Actions `uses:` refs
	PinImages    bool              // pin Docker `image:` refs
	Exclude      []string          // glob patterns of relative paths to skip
	TagMappings  map[string]string // stem → image overrides for bare-version inputs (e.g. "TF" → "hashicorp/terraform")
	Output       string            // write output to this file path instead of stdout (optional)
	Format       string            // output format: "text" (default), "json", or "sarif"
	Version      string            // build version injected via ldflags, used in SARIF output
}
