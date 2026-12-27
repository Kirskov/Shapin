package providers

import (
	"fmt"
	"io"
	"os"
)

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

// warnAlias reports a tag that moves to new releases (--fail-on-alias),
// with the release tag to use instead when it is known.
func warnAlias(warns *[]string, subject, release string) {
	msg := subject + " is an alias that moves to new releases: "
	if release != "" {
		msg += "use " + release
	} else {
		msg += "use a release tag"
	}
	*warns = append(*warns, msg)
}

// notices receives the notices about rebuilt images. They are not warnings:
// they do not fail --check.
var notices io.Writer = os.Stderr

// noteRebuilt tells that an image tag points to a new build. Image tags are
// rebuilt under the same name (base image fixes), so this is no tampering:
// the pinned digest stays valid, and --update moves to the new one.
func noteRebuilt(image, tag, pinned, current string) {
	fmt.Fprintf(notices, "notice: docker image %s:%s was rebuilt: the pin %s is still valid, the tag now points to %s\n",
		image, tag, shortDigest(pinned), shortDigest(current))
}

// shortDigest shortens sha256:<64 hex> for display.
func shortDigest(d string) string {
	if len(d) > len("sha256:")+12 {
		return d[:len("sha256:")+12]
	}
	return d
}
