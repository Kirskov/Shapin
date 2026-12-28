package scanner

// Summary lines printed at the end of a text run, and the reasons of a
// failed --check. Formats take the counts in the order of their names.
const (
	msgNoFiles          = "No workflow files found."
	msgCheckNoChange    = "\n(check) No files were modified."
	msgDryRunNoChange   = "\n(dry-run) No files were modified."
	msgFileErrorsFmt    = "No changes — %d file(s) could not be processed (see the warn: lines above)."
	msgWarningsFmt      = "No changes — %d warning(s) to review (see below)."
	msgBothDisabled     = "Nothing to do — both --pin-refs and --pin-images are disabled."
	msgNoRefsFmt        = "Nothing to pin — no refs found in %d file(s)."
	msgAllPinnedFmt     = "Everything already pinned — %d ref(s) in %d file(s)."
	msgVerboseHint      = " Run with --verbose to list them."
	msgImagesNotChecked = " Images were not checked (--pin-images=false)."
	msgRefsNotChecked   = " CI refs and Terraform modules were not checked (--pin-refs=false)."
	reasonUnpinnedFmt   = "%d file(s) with unpinned refs"
	reasonUpdatesFmt    = "%d file(s) with unpinned refs or available updates"
	reasonWarningsFmt   = "%d warning(s)"
	reasonFileErrorsFmt = "%d file(s) could not be processed"
	hintApplyUpdates    = " — run with --update and --dry-run=false to apply them"
	hintPin             = " — run with --dry-run=false to pin them"
)

// Errors on --path: a directory that cannot be scanned must not pass as a
// project with nothing to pin.
const (
	errPathMissingFmt = "--path %s: no such directory"
	errPathNotDirFmt  = "--path %s: not a directory"
	errPathFmt        = "--path %s: %w"
)
