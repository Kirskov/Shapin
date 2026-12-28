package scanner

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/Kirskov/Shapin/internal/contract"
	"github.com/Kirskov/Shapin/internal/providers"
)

const (
	FormatText  = "text"
	FormatJSON  = "json"
	FormatSARIF = "sarif"

	filePerms = 0644

	skipNodeModules = "node_modules"
	skipGit         = ".git"
	skipVendor      = "vendor"
	skipDist        = "dist"
	skipTerraform   = ".terraform" // downloaded modules and providers
)

// Run is the main entrypoint: scans the project at cfg.Path and pins all refs.
func Run(cfg Config) error {
	if err := checkRoot(cfg.Path); err != nil {
		return err
	}
	out, closeOut, err := openOutput(cfg.Output)
	if err != nil {
		return err
	}
	defer closeOut()

	builtins := []namedProvider{
		{"github", providers.NewGitHubResolver(cfg.GitHubToken)},
		{"gitlab", providers.NewGitLabResolver(cfg.GitLabHost, cfg.GitLabToken, cfg.TagMappings)},
		{"forgejo", providers.NewForgejoResolver(cfg.ForgejoHost, cfg.ForgejoToken)},
		{"gitea", providers.NewGiteaResolver(cfg.GiteaActionsURL, cfg.GiteaToken, cfg.GitHubToken)},
		{"circleci", providers.NewCircleCIResolver()},
		{"bitbucket", providers.NewBitbucketResolver()},
		{"woodpecker", providers.NewWoodpeckerResolver()},
		{"dockerfile", providers.NewDockerfileResolver()},
		{"compose", providers.NewComposeResolver()},
		{"terraform", providers.NewTerraformResolver(cfg.GitHubToken, cfg.GitLabHost, cfg.GitLabToken, cfg.ForgejoHost, cfg.ForgejoToken)},
	}
	providerList, err := buildProviders(builtins, cfg.CustomFiles, cfg.CustomPatterns)
	if err != nil {
		return err
	}

	// Updates are validated in every mode. --check only verifies that refs
	// are pinned, unless --fail-on-update also makes available updates fail.
	updatePolicy, err := providers.NewUpdatePolicy(cfg.Update, cfg.UpdateCooldownDays, cfg.UpdateIgnore)
	if err != nil {
		return err
	}
	if cfg.FailOnUpdate && (!cfg.Check || updatePolicy == nil) {
		return fmt.Errorf("--fail-on-update requires --check and --update patch, minor or major")
	}
	if cfg.FailOnAlias {
		if !cfg.Check {
			return fmt.Errorf("--fail-on-alias requires --check")
		}
		for _, p := range providerList {
			if a, ok := p.(interface{ ReportAliases() }); ok {
				a.ReportAliases()
			}
		}
	}
	if updatePolicy != nil && (!cfg.Check || cfg.FailOnUpdate) {
		for _, p := range providerList {
			if u, ok := p.(interface {
				UseUpdatePolicy(*providers.UpdatePolicy)
			}); ok {
				u.UseUpdatePolicy(updatePolicy)
			}
		}
	}

	if cfg.RegistryAuth {
		if err := useRegistryCredentials(providerList); err != nil {
			return err
		}
	}

	files, err := findWorkflowFiles(cfg.Path, providerList, cfg.Exclude)
	if err != nil {
		return fmt.Errorf("scanning path: %w", err)
	}

	format := cfg.Format
	if format == "" {
		format = FormatText
	}

	if len(files) == 0 {
		switch format {
		case FormatJSON:
			return renderJSON(out, nil)
		case FormatSARIF:
			return renderSARIF(out, nil, cfg.Version)
		}
		fmt.Fprintln(out, msgNoFiles)
		return nil
	}

	// Each file is processed concurrently, but its output is buffered and the
	// results are emitted in the (deterministic) order returned by WalkDir so
	// that diffs from different files never interleave and JSON/SARIF output
	// is stable across runs.
	type fileResult struct {
		change *FileChange
		warns  []string
		err    error
		output bytes.Buffer
		pinned []pinnedRef
	}
	results := make([]fileResult, len(files))

	const workers = 8
	var (
		wg  sync.WaitGroup
		sem = make(chan struct{}, workers)
	)

	for i, file := range files {
		wg.Add(1)
		sem <- struct{}{}
		go func(res *fileResult, filePath string) {
			defer wg.Done()
			defer func() { <-sem }()
			res.change, res.warns, res.err = processFile(filePath, cfg.Path, providerList, processOpts{
				dryRun:     cfg.DryRun,
				pinActions: cfg.PinActions,
				pinImages:  cfg.PinImages,
				format:     format,
				out:        &res.output,
				pinned:     &res.pinned,
			})
		}(&results[i], file)
	}
	wg.Wait()

	var (
		anyChanged  bool
		fileErrors  int
		changes     []FileChange
		allWarnings []fileWarning
		pinned      = make([][]pinnedRef, len(results))
		pinnedCount int
	)
	for i := range results {
		res := &results[i]
		pinned[i] = res.pinned
		pinnedCount += len(res.pinned)
		if _, err := res.output.WriteTo(out); err != nil {
			return fmt.Errorf("writing output: %w", err)
		}
		if res.err != nil {
			fileErrors++
			fmt.Fprintf(os.Stderr, "warn: %s: %v\n", files[i], res.err)
		}
		if res.change != nil {
			anyChanged = true
			changes = append(changes, *res.change)
		}
		for _, w := range res.warns {
			allWarnings = append(allWarnings, fileWarning{file: files[i], msg: w})
		}
	}

	// Warnings go to stderr regardless of the output format so they are not
	// silently dropped in json/sarif mode.
	defer printWarnings(allWarnings)

	var renderErr error
	switch format {
	case FormatJSON:
		renderErr = renderJSON(out, changes)
	case FormatSARIF:
		renderErr = renderSARIF(out, changes, cfg.Version)
	default:
		if cfg.Verbose {
			printPinned(out, files, pinned)
		}
		switch {
		case cfg.Check && anyChanged:
			fmt.Fprintln(out, msgCheckNoChange)
		case cfg.DryRun && anyChanged:
			fmt.Fprintln(out, msgDryRunNoChange)
		case !anyChanged:
			fmt.Fprintln(out, noChangeMessage(cfg.PinActions, cfg.PinImages, fileErrors, len(allWarnings),
				pinnedSummary(pinnedCount, len(files), cfg.Verbose)))
		}
	}
	if renderErr != nil {
		return renderErr
	}

	if cfg.Check {
		return checkResult(len(changes), len(allWarnings), fileErrors, cfg.FailOnUpdate)
	}
	return nil
}

type namedProvider struct {
	name     string
	provider contract.Provider
}

// buildProviders returns the provider list: user-defined providers first, so
// that they take precedence over the built-in ones (a file is handled by the
// first provider that matches it), then the built-in providers.
func buildProviders(builtins []namedProvider, files []CustomFile, patterns []CustomPattern) ([]contract.Provider, error) {
	byName := make(map[string]contract.Provider, len(builtins))
	names := make([]string, 0, len(builtins))
	for _, b := range builtins {
		byName[b.name] = b.provider
		names = append(names, b.name)
	}

	var list []contract.Provider
	for i, f := range files {
		inner, ok := byName[f.As]
		if !ok {
			return nil, fmt.Errorf("custom-files[%d]: unknown format %q (valid: %s)", i, f.As, strings.Join(names, ", "))
		}
		p, err := providers.NewCustomFileProvider(f.Glob, inner)
		if err != nil {
			return nil, fmt.Errorf("custom-files[%d]: %w", i, err)
		}
		list = append(list, p)
	}

	// Patterns sharing the same files glob are applied together, in order.
	var globs []string
	byGlob := make(map[string][]string)
	for i, p := range patterns {
		if p.Image == "" {
			return nil, fmt.Errorf("custom-patterns[%d]: missing image pattern", i)
		}
		if _, seen := byGlob[p.Files]; !seen {
			globs = append(globs, p.Files)
		}
		byGlob[p.Files] = append(byGlob[p.Files], p.Image)
	}
	for _, g := range globs {
		p, err := providers.NewPatternResolver(g, byGlob[g])
		if err != nil {
			return nil, fmt.Errorf("custom-patterns (files %q): %w", g, err)
		}
		list = append(list, p)
	}

	for _, b := range builtins {
		list = append(list, b.provider)
	}
	return list, nil
}

// useRegistryCredentials loads the Docker CLI credentials and hands them to
// every provider that resolves image references.
func useRegistryCredentials(providerList []contract.Provider) error {
	path, err := providers.DefaultDockerConfigPath()
	if err != nil {
		return fmt.Errorf("registry auth: %w", err)
	}
	creds, err := providers.LoadRegistryCredentials(path)
	if err != nil {
		return fmt.Errorf("registry auth: %w", err)
	}
	for _, p := range providerList {
		if u, ok := p.(interface {
			UseRegistryCredentials(*providers.RegistryCredentials)
		}); ok {
			u.UseRegistryCredentials(creds)
		}
	}
	return nil
}

// ErrCheckFailed is returned by Run in check mode when the scanned files are
// not fully pinned: refs would be rewritten, or warnings (drift, `latest`
// tags, unresolvable refs) or per-file errors were reported.
var ErrCheckFailed = errors.New("check failed")

// checkResult turns the scan counters into the check-mode verdict.
// withUpdates is set by --fail-on-update: changed files may then hold
// available updates as well as unpinned refs.
func checkResult(changedFiles, warnings, fileErrors int, withUpdates bool) error {
	if changedFiles == 0 && warnings == 0 && fileErrors == 0 {
		return nil
	}
	var reasons []string
	if changedFiles > 0 && withUpdates {
		reasons = append(reasons, fmt.Sprintf(reasonUpdatesFmt, changedFiles))
	} else if changedFiles > 0 {
		reasons = append(reasons, fmt.Sprintf(reasonUnpinnedFmt, changedFiles))
	}
	if warnings > 0 {
		reasons = append(reasons, fmt.Sprintf(reasonWarningsFmt, warnings))
	}
	if fileErrors > 0 {
		reasons = append(reasons, fmt.Sprintf(reasonFileErrorsFmt, fileErrors))
	}
	msg := strings.Join(reasons, ", ")
	if changedFiles > 0 && withUpdates {
		msg += hintApplyUpdates
	} else if changedFiles > 0 {
		msg += hintPin
	}
	return fmt.Errorf("%w: %s", ErrCheckFailed, msg)
}

func printWarnings(warnings []fileWarning) {
	if len(warnings) == 0 {
		return
	}
	fmt.Fprintln(os.Stderr, "\nWarnings:")
	for _, w := range warnings {
		fmt.Fprintf(os.Stderr, "  %s: %s\n", w.file, w.msg)
	}
}

type fileWarning struct {
	file string
	msg  string
}

// noChangeMessage explains why no file was changed. Failures come first: a
// file that could not be processed, or a ref that could not be resolved, is
// not "already pinned".
func noChangeMessage(pinActions, pinImages bool, fileErrors, warnings int, summary string) string {
	switch {
	case fileErrors > 0:
		return fmt.Sprintf(msgFileErrorsFmt, fileErrors)
	case warnings > 0:
		return fmt.Sprintf(msgWarningsFmt, warnings)
	}
	if !pinActions && !pinImages {
		return msgBothDisabled
	}
	return summary + disabledNote(pinActions, pinImages)
}

// pinnedSummary is the message for a run where every ref is already pinned.
func pinnedSummary(pinnedRefs, scannedFiles int, verbose bool) string {
	if pinnedRefs == 0 {
		return fmt.Sprintf(msgNoRefsFmt, scannedFiles)
	}
	msg := fmt.Sprintf(msgAllPinnedFmt, pinnedRefs, scannedFiles)
	if !verbose {
		msg += msgVerboseHint
	}
	return msg
}

// disabledNote tells what a run with one kind of pinning disabled did not
// check, so that its summary is not read as covering everything.
func disabledNote(pinActions, pinImages bool) string {
	switch {
	case !pinImages:
		return msgImagesNotChecked
	case !pinActions:
		return msgRefsNotChecked
	default:
		return ""
	}
}

// openOutput returns a writer for cfg.Output (a file path) or stdout,
// plus a cleanup function to close the file if one was opened.
func openOutput(path string) (io.Writer, func(), error) {
	noop := func() { /* no file to close */ }
	if path == "" {
		return os.Stdout, noop, nil
	}
	outputFile, err := os.Create(path) // #nosec G304 — path is user-supplied --output flag, intentional
	if err != nil {
		return nil, noop, fmt.Errorf("opening output file: %w", err)
	}
	return outputFile, func() {
		if err := outputFile.Close(); err != nil {
			fmt.Fprintf(os.Stderr, "warn: closing output file: %v\n", err)
		}
	}, nil
}

// findWorkflowFiles returns all CI files matching any registered provider,
// skipping any paths that match an exclude glob pattern.
func findWorkflowFiles(root string, providers []contract.Provider, exclude []string) ([]string, error) {
	var files []string

	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return nil // skip unreadable dirs
		}
		if d.IsDir() {
			name := d.Name()
			if name == skipNodeModules || name == skipGit || name == skipVendor || name == skipDist || name == skipTerraform {
				return filepath.SkipDir
			}
			return nil
		}

		rel, _ := filepath.Rel(root, path)
		slashRel := filepath.ToSlash(rel)

		if isExcluded(slashRel, exclude) {
			return nil
		}

		for _, p := range providers {
			if p.IsMatch(slashRel) {
				files = append(files, path)
				break
			}
		}

		return nil
	})

	return files, err
}

// isExcluded returns true if the relative path matches any of the exclude globs.
func isExcluded(relPath string, patterns []string) bool {
	base := filepath.Base(relPath)
	for _, pattern := range patterns {
		if matchesGlob(pattern, relPath) || matchesGlob(pattern, base) {
			return true
		}
	}
	return false
}

// matchesGlob returns true if name matches pattern, printing a warning for malformed patterns.
func matchesGlob(pattern, name string) bool {
	matched, err := filepath.Match(pattern, name)
	if err != nil {
		fmt.Fprintf(os.Stderr, "warn: invalid exclude pattern %q: %v\n", pattern, err)
		return false
	}
	return matched
}

// matchProvider returns the first provider that matches the file's relative path.
func matchProvider(path, root string, providers []contract.Provider) (contract.Provider, error) {
	rel, _ := filepath.Rel(root, path)
	slashRel := filepath.ToSlash(rel)
	for _, p := range providers {
		if p.IsMatch(slashRel) {
			return p, nil
		}
	}
	return nil, fmt.Errorf("no provider matched %s", path)
}

// processOpts groups the options passed to processFile.
type processOpts struct {
	dryRun     bool
	pinActions bool
	pinImages  bool
	format     string
	out        io.Writer
	pinned     *[]pinnedRef // if set, receives the lines already pinned before this run
}

// processFile resolves refs in a single file and writes it (or prints a diff in dry-run mode).
// Returns a non-nil *FileChange if anything changed, nil if content was already pinned,
// and any non-fatal warnings emitted during resolution.
func processFile(path, root string, providers []contract.Provider, opts processOpts) (*FileChange, []string, error) {
	if err := assertWithinRoot(path, root); err != nil {
		return nil, nil, err
	}

	matched, err := matchProvider(path, root, providers)
	if err != nil {
		return nil, nil, err
	}

	raw, err := os.ReadFile(path) // #nosec G304 — path validated by assertWithinRoot
	if err != nil {
		return nil, nil, err
	}
	original := string(raw)
	if opts.pinned != nil {
		*opts.pinned = onlyChecked(findPinned(original), opts.pinActions, opts.pinImages)
	}

	updated, warns, err := matched.Resolve(original, opts.pinActions, opts.pinImages)
	if err != nil {
		return nil, warns, err
	}

	if updated == original {
		return nil, warns, nil
	}

	fc := collectChanges(path, original, updated)

	if opts.format == FormatText {
		printDiff(opts.out, path, original, updated)
	}

	if !opts.dryRun {
		if err := os.WriteFile(path, []byte(updated), filePerms); err != nil { // #nosec G703,G306 — path validated by assertWithinRoot; filePerms is 0644
			return nil, warns, err
		}
		if opts.format == FormatText {
			fmt.Fprintf(opts.out, "  updated %s\n", path)
		}
	}

	return &fc, warns, nil
}

// printDiff prints a colored unified-style diff of the changes.
func printDiff(out io.Writer, path, original, updated string) {
	reset := providers.Ansi(providers.AnsiReset)
	fmt.Fprintf(out, "\n%s%s--- %s%s\n", providers.Ansi(providers.AnsiBold), providers.Ansi(providers.AnsiCyan), path, reset)
	fmt.Fprintf(out, "%s%s+++ %s (%s)%s\n", providers.Ansi(providers.AnsiBold), providers.Ansi(providers.AnsiCyan), path, changeLabel(original, updated), reset)
	diffLines(original, updated, func(_ int, o, u string) {
		if o != "" {
			fmt.Fprintf(out, "%s-%s%s\n", providers.Ansi(providers.AnsiRed), o, reset)
		}
		if u != "" {
			fmt.Fprintf(out, "%s+%s%s\n", providers.Ansi(providers.AnsiGreen), u, reset)
		}
	})
}

// checkRoot reports a --path that is not a readable directory. Without it,
// a mistyped path finds no files, and --check passes on nothing.
func checkRoot(root string) error {
	info, err := os.Stat(root)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return fmt.Errorf(errPathMissingFmt, root)
	case err != nil:
		return fmt.Errorf(errPathFmt, root, err)
	case !info.IsDir():
		return fmt.Errorf(errPathNotDirFmt, root)
	}
	f, err := os.Open(root) // #nosec G304 -- the directory the user asked to scan
	if err != nil {
		return fmt.Errorf(errPathFmt, root, err)
	}
	defer f.Close()
	if _, err := f.Readdirnames(1); err != nil && !errors.Is(err, io.EOF) {
		return fmt.Errorf(errPathFmt, root, err)
	}
	return nil
}
