package launcher

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"testing"
)

func TestOptionalMathProvisioningPreservesInstall(t *testing.T) {
	old := provisionMathRuntime
	defer func() { provisionMathRuntime = old }()
	calls := 0
	provisionMathRuntime = func(context.Context) error { calls++; return errors.New("npm missing") }
	ran := false
	runner := withMathRuntime(func([]string, io.Reader, io.Writer, io.Writer, string) error { ran = true; return nil })
	var diagnostic bytes.Buffer
	if err := runner(nil, nil, io.Discard, &diagnostic, "dev"); err != nil {
		t.Fatal(err)
	}
	if !ran || calls != 1 || !strings.Contains(diagnostic.String(), "text fallback") {
		t.Fatalf("install=%v calls=%d diagnostic=%q", ran, calls, diagnostic.String())
	}
	if err := runner([]string{"--help"}, nil, io.Discard, &diagnostic, "dev"); err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatal("help should not provision")
	}
	failed := errors.New("invalid install arguments")
	runner = withMathRuntime(func([]string, io.Reader, io.Writer, io.Writer, string) error { return failed })
	if err := runner([]string{"--invalid"}, nil, io.Discard, &diagnostic, "dev"); !errors.Is(err, failed) {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatal("failed install must not provision")
	}
}
