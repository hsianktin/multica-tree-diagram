package agent

import (
	"bytes"
	"errors"
	"testing"
)

func TestClaudeInputRefusesWritesAfterClose(t *testing.T) {
	var buf bytes.Buffer
	in := &claudeInput{w: &buf}
	if _, err := in.Write([]byte("a\n")); err != nil {
		t.Fatalf("write before close: %v", err)
	}
	in.close()
	if _, err := in.Write([]byte("b\n")); !errors.Is(err, ErrSteerClosed) {
		t.Fatalf("write after close: err = %v, want ErrSteerClosed", err)
	}
	if buf.String() != "a\n" {
		t.Fatalf("written = %q", buf.String())
	}
}
