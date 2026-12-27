package scanner

import (
	"encoding/json"
	"errors"
	"fmt"
	"github.com/Kirskov/Shapin/internal/options"
	"os"
	"path/filepath"
	"strings"
)

const defaultConfigFile = ".shapin.json"

// defaultConfigFiles are the places a config file is looked for, relative to
// the current directory: the project root, or the .config/ directory
// (https://dot-config.github.io) to keep the root uncluttered.
var defaultConfigFiles = []string{
	defaultConfigFile,
	filepath.Join(".config", "shapin.json"),
	filepath.Join(".config", ".shapin.json"),
}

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
	FailOnAlias        *bool             `json:"fail-on-alias"`
	GitHubToken        *string           `json:"github-token"`
	GitLabToken        *string           `json:"gitlab-token"`
	ForgejoToken       *string           `json:"forgejo-token"`
	GiteaToken         *string           `json:"gitea-token"`
	PinActions         *bool             `json:"pin-refs"`
	PinImages          *bool             `json:"pin-images"`
	Exclude            []string          `json:"exclude"`
	TagMappings        map[string]string `json:"tag-mappings"`
	CustomFiles        []CustomFile      `json:"custom-files"`
	CustomPatterns     []CustomPattern   `json:"custom-patterns"`
}

// LoadConfigFile reads a config file from the given path. If path is empty
// it looks for one of defaultConfigFiles; finding more than one is an error,
// so that it is always clear which file applies. An explicitly requested
// config file that does not exist is an error; only the implicit default may
// be absent.
func LoadConfigFile(path string) (*ConfigFile, error) {
	explicit := path != ""
	if !explicit {
		found, err := findDefaultConfigFile()
		if err != nil || found == "" {
			return nil, err
		}
		path = found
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
	if err := rejectCommandLineOnly(data); err != nil {
		return nil, fmt.Errorf("config file %s: %w", path, err)
	}
	return &cfg, nil
}

// commandLineOnly lists the options a config file may not set. A config file
// can be committed in the scanned repository (for example in a merge
// request): if it could choose the forge hosts, it would decide where the
// GITLAB_TOKEN, FORGEJO_TOKEN and GITEA_TOKEN of the CI are sent, and with
// registry-auth it could make Shapin use the Docker credentials.
var commandLineOnly = []string{options.GitLabHost, options.ForgejoHost, options.GiteaActionsURL, options.RegistryAuth}

// rejectCommandLineOnly returns an error naming the first command-line-only
// option set in a config file. It fails loudly rather than ignoring the key,
// so that a config that used to set a host does not silently switch back to
// the default one.
func rejectCommandLineOnly(data []byte) error {
	var keys map[string]json.RawMessage
	if err := json.Unmarshal(data, &keys); err != nil {
		return err
	}
	for _, k := range commandLineOnly {
		if _, ok := keys[k]; ok {
			return fmt.Errorf("%q is accepted on the command line only (--%s), so that a config file committed "+
				"in the scanned repository cannot choose where tokens and credentials are sent", k, k)
		}
	}
	return nil
}

// findDefaultConfigFile returns the default config file present in the
// current directory, "" if there is none, or an error if there are several.
func findDefaultConfigFile() (string, error) {
	var found []string
	for _, p := range defaultConfigFiles {
		if _, err := os.Stat(p); err == nil {
			found = append(found, p)
		} else if !errors.Is(err, os.ErrNotExist) {
			return "", fmt.Errorf("reading config file %s: %w", p, err)
		}
	}
	switch len(found) {
	case 0:
		return "", nil
	case 1:
		return found[0], nil
	default:
		return "", fmt.Errorf("several config files found (%s): keep only one, or choose with --config",
			strings.Join(found, ", "))
	}
}

// ApplyTo merges config file values into cfg, only for fields not already set
// by the caller (i.e. still holding their zero/default value indicated by set).
// The set map lists which flag names were explicitly provided on the CLI.
func (f *ConfigFile) ApplyTo(cfg *Config, set map[string]bool) {
	if f == nil {
		return
	}
	applyString(f.Path, &cfg.Path, set[options.Path])
	applyBool(f.DryRun, &cfg.DryRun, set[options.DryRun])
	applyBool(f.Check, &cfg.Check, set[options.Check])
	applyBool(f.Verbose, &cfg.Verbose, set[options.Verbose])
	applyString(f.Update, &cfg.Update, set[options.Update])
	applyBool(f.FailOnUpdate, &cfg.FailOnUpdate, set[options.FailOnUpdate])
	applyBool(f.FailOnAlias, &cfg.FailOnAlias, set[options.FailOnAlias])
	if f.UpdateCooldownDays != nil && !set[options.UpdateCooldownDays] {
		cfg.UpdateCooldownDays = *f.UpdateCooldownDays
	}
	if len(f.UpdateIgnore) > 0 && !set[options.UpdateIgnore] {
		cfg.UpdateIgnore = f.UpdateIgnore
	}
	applyString(f.GitHubToken, &cfg.GitHubToken, set[options.GitHubToken])
	applyString(f.GitLabToken, &cfg.GitLabToken, set[options.GitLabToken])
	applyString(f.ForgejoToken, &cfg.ForgejoToken, set[options.ForgejoToken])
	applyString(f.GiteaToken, &cfg.GiteaToken, set[options.GiteaToken])
	applyBool(f.PinActions, &cfg.PinActions, set[options.PinRefs])
	applyBool(f.PinImages, &cfg.PinImages, set[options.PinImages])
	if len(f.Exclude) > 0 && !set[options.Exclude] {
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
