// Package options names the command-line options. The config file uses the
// same names as JSON keys (TestConfigFileKeysAreFlagNames in the scanner
// package keeps them in sync).
package options

const (
	Config             = "config"
	Path               = "path"
	DryRun             = "dry-run"
	Check              = "check"
	GitHubToken        = "github-token"
	GitLabToken        = "gitlab-token"
	GitLabHost         = "gitlab-host"
	ForgejoHost        = "forgejo-host"
	ForgejoToken       = "forgejo-token"
	GiteaActionsURL    = "gitea-actions-url"
	GiteaToken         = "gitea-token"
	PinRefs            = "pin-refs"
	PinImages          = "pin-images"
	Update             = "update"
	UpdateCooldownDays = "update-cooldown-days"
	FailOnUpdate       = "fail-on-update"
	FailOnAlias        = "fail-on-alias"
	UpdateIgnore       = "update-ignore"
	Verbose            = "verbose"
	RegistryAuth       = "registry-auth"
	Exclude            = "exclude"
	Output             = "output"
	Format             = "format"
	Version            = "version"
)
