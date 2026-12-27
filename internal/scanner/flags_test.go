package scanner

import (
	"github.com/Kirskov/Shapin/internal/options"
	"reflect"
	"strings"
	"testing"
)

// Every config file key must be the name of a command-line option, so that a
// key set on both sides is matched by ApplyTo (a typo would make the CLI flag
// silently lose to the file, or the file value silently ignored).
func TestConfigFileKeysAreFlagNames(t *testing.T) {
	flags := map[string]bool{
		options.Path: true, options.DryRun: true, options.Check: true, options.Verbose: true,
		options.Update: true, options.UpdateCooldownDays: true, options.UpdateIgnore: true, options.FailOnUpdate: true, options.FailOnAlias: true,
		options.GitHubToken: true, options.GitLabToken: true, options.ForgejoToken: true, options.GiteaToken: true,
		options.PinRefs: true, options.PinImages: true, options.Exclude: true,
	}
	fileOnly := map[string]bool{"tag-mappings": true, "custom-files": true, "custom-patterns": true}

	typ := reflect.TypeOf(ConfigFile{})
	seen := map[string]bool{}
	for i := range typ.NumField() {
		key, _, _ := strings.Cut(typ.Field(i).Tag.Get("json"), ",")
		seen[key] = true
		if !flags[key] && !fileOnly[key] {
			t.Errorf("config key %q (field %s) is not a known option name", key, typ.Field(i).Name)
		}
	}
	for name := range flags {
		if !seen[name] {
			t.Errorf("option %q has no config file key", name)
		}
	}
	for _, name := range commandLineOnly {
		if seen[name] {
			t.Errorf("command-line-only option %q must not be a ConfigFile field", name)
		}
	}
}
