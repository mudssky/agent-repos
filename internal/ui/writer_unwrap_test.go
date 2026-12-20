package ui

import (
	"bytes"
	"io"
	"testing"
)

type testWrapWriter struct {
	inner io.Writer
}

func (w testWrapWriter) Write(p []byte) (int, error) { return w.inner.Write(p) }
func (w testWrapWriter) Unwrap() io.Writer           { return w.inner }

func TestUnwrapWriterPeelsNestedWrappers(t *testing.T) {
	var buf bytes.Buffer
	wrapped := testWrapWriter{inner: testWrapWriter{inner: &buf}}
	if got := UnwrapWriter(wrapped); got != &buf {
		t.Fatalf("expected unwrapped writer to equal &buf, got %T", got)
	}
	if IsTTY(wrapped) {
		t.Fatal("bytes.Buffer wrapped by UnwrapWriter must not be detected as TTY")
	}
}
