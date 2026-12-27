package providers

import (
	"strings"
	"testing"
)

func newTestDockerfileResolver() *dockerfileResolver {
	r := NewDockerfileResolver()
	r.setClient(newFakeDigestClient(regressionDigest))
	return r
}

func TestDockerfilePinsFromWithPlatform(t *testing.T) {
	r := newTestDockerfileResolver()
	got, _, _ := r.Resolve("FROM --platform=$BUILDPLATFORM golang:1.27.4 AS build\n", false, true)
	want := "# golang:1.27.4\nFROM --platform=$BUILDPLATFORM golang@" + regressionDigest + " AS build\n"
	if got != want {
		t.Errorf("got  %q\nwant %q", got, want)
	}
}

func TestDockerfilePinsBuildArgTag(t *testing.T) {
	r := newTestDockerfileResolver()
	content := "ARG GO_VERSION=1.27.4\nFROM --platform=$BUILDPLATFORM golang:${GO_VERSION} AS build\nFROM golang:$GO_VERSION\n"
	got, warns, _ := r.Resolve(content, false, true)
	want := "ARG GO_VERSION=1.27.4@" + regressionDigest + "\nFROM --platform=$BUILDPLATFORM golang:${GO_VERSION} AS build\nFROM golang:$GO_VERSION\n"
	if got != want {
		t.Errorf("got  %q\nwant %q", got, want)
	}
	if len(warns) != 0 {
		t.Errorf("unexpected warnings: %v", warns)
	}
}

func TestDockerfilePinsBuildArgWholeImage(t *testing.T) {
	r := newTestDockerfileResolver()
	got, _, _ := r.Resolve("ARG BASE=\"alpine:3.20\"\r\nFROM ${BASE}\r\n", false, true)
	want := "ARG BASE=\"alpine:3.20@" + regressionDigest + "\"\r\nFROM ${BASE}\r\n"
	if got != want {
		t.Errorf("got  %q\nwant %q", got, want)
	}
}

// An arg used anywhere else than as the FROM tag must not get a digest
// appended (it would become e.g. `1.27.4@sha256:…-alpine`).
func TestDockerfileBuildArgUsedElsewhereIsWarnedNotPinned(t *testing.T) {
	r := newTestDockerfileResolver()
	for _, content := range []string{
		"ARG GO_VERSION=1.27.4\nFROM golang:${GO_VERSION}-alpine\n",
		"ARG GO_VERSION=1.27.4\nFROM golang:${GO_VERSION}\nRUN echo $GO_VERSION\n",
		"ARG V=3.20\nFROM alpine:${V}\nFROM debian:${V}\n",
	} {
		got, warns, _ := r.Resolve(content, false, true)
		if got != content {
			t.Errorf("must not be modified:\n in: %q\nout: %q", content, got)
		}
		if len(warns) == 0 {
			t.Errorf("expected a warning for %q", content)
		}
	}
}

func TestDockerfileBuildArgWithoutDefault(t *testing.T) {
	r := newTestDockerfileResolver()
	content := "ARG GO_VERSION\nFROM golang:${GO_VERSION}\n"
	got, warns, _ := r.Resolve(content, false, true)
	if got != content || len(warns) != 1 || !strings.Contains(warns[0], "no default") {
		t.Errorf("expected unchanged content and a 'no default' warning, got %q %v", got, warns)
	}
}

func TestDockerfileBuildArgDriftAndIdempotence(t *testing.T) {
	r := newTestDockerfileResolver()
	pinned := "ARG GO_VERSION=1.27.4@" + regressionDigest + "\nFROM golang:${GO_VERSION}\n"
	got, warns, _ := r.Resolve(pinned, false, true)
	if got != pinned || len(warns) != 0 {
		t.Errorf("already-pinned arg must be left as is, got %q %v", got, warns)
	}

	stale := "ARG GO_VERSION=1.27.4@sha256:" + strings.Repeat("0", 64) + "\nFROM golang:${GO_VERSION}\n"
	notes := captureNotices(t)
	got, warns, _ = r.Resolve(stale, false, true)
	if got != stale || len(warns) != 0 || !strings.Contains(notes.String(), "golang:1.27.4 was rebuilt") {
		t.Errorf("expected a rebuilt notice and no warning, got %q %v %q", got, warns, notes.String())
	}
}

// A whole-image arg without a tag is a stage name, not an image to pin.
func TestDockerfileBuildArgStageName(t *testing.T) {
	r := newTestDockerfileResolver()
	content := "ARG STAGE=builder\nFROM alpine:3.20 AS builder\nFROM ${STAGE}\n"
	got, warns, _ := r.Resolve(content, false, true)
	if strings.Contains(got, "ARG STAGE=builder@") || len(warns) != 0 {
		t.Errorf("stage-name arg must be ignored, got %q %v", got, warns)
	}
}

func TestDockerfileFromLatestWarns(t *testing.T) {
	r := newTestDockerfileResolver()
	_, warns, _ := r.Resolve("FROM alpine:latest\n", false, true)
	if len(warns) != 1 || !strings.Contains(warns[0], "latest") {
		t.Errorf("expected a latest warning, got %v", warns)
	}
}
