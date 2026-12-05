package scanner

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
)

const defaultConfigFile = ".shapin.json"

// ConfigFile is the structure of a .shapin.json config file.
// All fields are optional; CLI flags take precedence over file values.
type ConfigFile struct {
	Path               *string           `json:"path"`
	DryRun             *bool             `json:"dry-run"`
	Check              *bool             `json:"check"`
	Verbose            *bool             `json:"verbose"`
	Update             *string           `json:"update"`
	UpdateCooldownDays *int              `json:"update-cooldown-days"`
	UpdateIgnore       []string          `json:"update-ignore"`
	FailOnUpdate       *bool             `json:"fail-on-update"`
	GitHubToken        *string           `json:"github-token"`
	GitLabToken        *string           `json:"gitlab-token"`
	GitLabHost         *string           `json:"gitlab-host"`
	ForgejoHost        *string           `json:"forgejo-host"`
	ForgejoToken       *string           `json:"forgejo-token"`
	GiteaActionsURL    *string           `json:"gitea-actions-url"`
	GiteaToken         *string           `json:"gitea-token"`
	PinActions         *bool             `json:"pin-refs"`
	PinImages          *bool             `json:"pin-images"`
	Exclude            []string          `json:"exclude"`
	TagMappings        map[string]string `json:"tag-mappings"`
	CustomFiles        []CustomFile      `json:"custom-files"`
	CustomPatterns     []CustomPattern   `json:"custom-patterns"`
}

// LoadConfigFile reads a .shapin.json file from the given path.
// If path is empty it looks for .shapin.json in the current directory.
// An explicitly requested config file that does not exist is an error; only
// the implicit default may be absent.
func LoadConfigFile(path string) (*ConfigFile, error) {
	explicit := path != ""
	if !explicit {
		path = defaultConfigFile
	}

	data, err := os.ReadFile(path) // #nosec G304 — path is user-supplied --config flag, intentional
	if errors.Is(err, os.ErrNotExist) && !explicit {
		return nil, nil // no default config file is fine
	}
	if err != nil {
		return nil, fmt.Errorf("reading config file %s: %w", path, err)
	}

	var cfg ConfigFile
	if err := json.Unmarshal(data, &cfg); err != nil {
		return nil, fmt.Errorf("parsing config file %s: %w", path, err)
	}
	return &cfg, nil
}

// ApplyTo merges config file values into cfg, only for fields not already set
// by the caller (i.e. still holding their zero/default value indicated by set).
// The set map lists which flag names were explicitly provided on the CLI.
func (f *ConfigFile) ApplyTo(cfg *Config, set map[string]bool) {
	if f == nil {
		return
	}
	applyString(f.Path, &cfg.Path, set["path"])
	applyBool(f.DryRun, &cfg.DryRun, set["dry-run"])
	applyBool(f.Check, &cfg.Check, set["check"])
	applyBool(f.Verbose, &cfg.Verbose, set["verbose"])
	applyString(f.Update, &cfg.Update, set["update"])
	applyBool(f.FailOnUpdate, &cfg.FailOnUpdate, set["fail-on-update"])
	if f.UpdateCooldownDays != nil && !set["update-cooldown-days"] {
		cfg.UpdateCooldownDays = *f.UpdateCooldownDays
	}
	if len(f.UpdateIgnore) > 0 && !set["update-ignore"] {
		cfg.UpdateIgnore = f.UpdateIgnore
	}
	applyString(f.GitHubToken, &cfg.GitHubToken, set["github-token"])
	applyString(f.GitLabToken, &cfg.GitLabToken, set["gitlab-token"])
	applyString(f.GitLabHost, &cfg.GitLabHost, set["gitlab-host"])
	applyString(f.ForgejoHost, &cfg.ForgejoHost, set["forgejo-host"])
	applyString(f.ForgejoToken, &cfg.ForgejoToken, set["forgejo-token"])
	applyString(f.GiteaActionsURL, &cfg.GiteaActionsURL, set["gitea-actions-url"])
	applyString(f.GiteaToken, &cfg.GiteaToken, set["gitea-token"])
	applyBool(f.PinActions, &cfg.PinActions, set["pin-refs"])
	applyBool(f.PinImages, &cfg.PinImages, set["pin-images"])
	if len(f.Exclude) > 0 && !set["exclude"] {
		cfg.Exclude = f.Exclude
	}
	if len(f.TagMappings) > 0 {
		cfg.TagMappings = f.TagMappings
	}
	cfg.CustomFiles = append(cfg.CustomFiles, f.CustomFiles...)
	cfg.CustomPatterns = append(cfg.CustomPatterns, f.CustomPatterns...)
}

func applyString(src *string, dst *string, explicit bool) {
	if src != nil && !explicit {
		*dst = *src
	}
}

func applyBool(src *bool, dst *bool, explicit bool) {
	if src != nil && !explicit {
		*dst = *src
	}
}
