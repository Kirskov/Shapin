package providers

import "fmt"

// Wording shared by warnings raised in several providers, so that the same
// situation is always reported the same way.
const (
	// adviceLatest ends the warning about a ref on the moving `latest` tag.
	adviceLatest = "avoid 'latest' — pin to an explicit tag"
	// adviceNoTag ends the warning about an image with no tag (`latest`).
	adviceNoTag = "no tag — pin to an explicit tag"
	// notPinned ends the warning about a ref left unpinned after a failure.
	notPinned = "— not pinned"
)

// warnLatest reports a ref on `latest`; subject names it, e.g.
// "docker image node:latest" or "Dockerfile FROM node:latest".
func warnLatest(warns *[]string, subject string) {
	*warns = append(*warns, subject+": "+adviceLatest)
}

// warnNoTag reports an image with no tag; subject names it, e.g.
// "docker image node" or "Dockerfile FROM node".
func warnNoTag(warns *[]string, subject string) {
	*warns = append(*warns, subject+": "+adviceNoTag)
}

// notPinnedMessage is the warning about a ref that could not be resolved
// and was left as is; subject names it, e.g. "GitLab component x@1.0".
func notPinnedMessage(subject string, err error) string {
	return fmt.Sprintf("%s: %v %s", subject, err, notPinned)
}
