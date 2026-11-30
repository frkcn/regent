// Package execx runs external commands (container, rex, ssh, op, security) with useful errors.
package execx

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
)

// Verbose makes every command echo itself to stderr before it runs.
var Verbose bool

// Output runs a command and returns its trimmed stdout. On failure the error includes stderr.
func Output(ctx context.Context, name string, args ...string) (string, error) {
	return OutputIn(ctx, nil, name, args...)
}

// OutputIn is Output with stdin.
func OutputIn(ctx context.Context, stdin io.Reader, name string, args ...string) (string, error) {
	if Verbose {
		fmt.Fprintf(os.Stderr, "+ %s %s\n", name, strings.Join(args, " "))
	}
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Stdin = stdin
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(errb.String())
		if msg == "" {
			msg = strings.TrimSpace(out.String())
		}
		if len(msg) > 2000 {
			msg = msg[len(msg)-2000:]
		}
		return "", fmt.Errorf("%s %s: %w\n%s", name, firstArg(args), err, msg)
	}
	return strings.TrimSpace(out.String()), nil
}

// Run runs a command and discards its output, returning an error with stderr on failure.
func Run(ctx context.Context, name string, args ...string) error {
	_, err := Output(ctx, name, args...)
	return err
}

// Has reports whether a program is on PATH.
func Has(name string) bool {
	_, err := exec.LookPath(name)
	return err == nil
}

func firstArg(args []string) string {
	if len(args) == 0 {
		return ""
	}
	return args[0]
}
