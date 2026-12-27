package providers

import (
	"bytes"
	"testing"
)

// captureNotices sends notices to a buffer for the rest of the test.
func captureNotices(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	prev := notices
	notices = &buf
	t.Cleanup(func() { notices = prev })
	return &buf
}
