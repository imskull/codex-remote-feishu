package launcher

import (
	"context"
	"fmt"
	"io"

	"github.com/kxn/codex-remote-feishu/internal/mathimage"
)

type installRunner func([]string, io.Reader, io.Writer, io.Writer, string) error

var provisionMathRuntime = mathimage.Provision

// Keep optional rendering dependencies outside the install transaction: failed
// downloads preserve the previous runtime and leave text fallback available.
func withMathRuntime(run installRunner) installRunner {
	return func(args []string, stdin io.Reader, stdout, stderr io.Writer, version string) error {
		for _, arg := range args {
			if arg == "-h" || arg == "--help" {
				return run(args, stdin, stdout, stderr, version)
			}
		}
		if err := run(args, stdin, stdout, stderr, version); err != nil {
			return err
		}
		if err := provisionMathRuntime(context.Background()); err != nil {
			_, _ = fmt.Fprintf(stderr, "math renderer unavailable; formulas will use text fallback: %v\n", err)
		}
		return nil
	}
}
