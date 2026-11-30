package run

import (
	"context"
	"fmt"
	"io"
	"strings"
	"sync"
)

// Script is a Runner for tests: each call is matched against rules in order, by command
// line prefix, and recorded.
type Script struct {
	mu    sync.Mutex
	Rules []Rule
	Calls []Call
}

// Rule answers commands whose line starts with Prefix.
type Rule struct {
	Prefix string
	Out    string
	Lines  []string // for Stream
	Err    error
}

// Call is a recorded command and the stdin it was given.
type Call struct {
	Line  string
	Stdin string
}

func (s *Script) match(c Cmd) (Rule, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	call := Call{Line: c.String()}
	if c.Stdin != nil {
		b, _ := io.ReadAll(c.Stdin)
		call.Stdin = string(b)
	}
	s.Calls = append(s.Calls, call)
	for _, r := range s.Rules {
		if strings.HasPrefix(call.Line, r.Prefix) {
			return r, nil
		}
	}
	return Rule{}, fmt.Errorf("run.Script: no rule for %q", call.Line)
}

// Output implements Runner.
func (s *Script) Output(_ context.Context, c Cmd) (string, error) {
	r, err := s.match(c)
	if err != nil {
		return "", err
	}
	return r.Out, r.Err
}

// Stream implements Runner.
func (s *Script) Stream(_ context.Context, c Cmd, line func(string)) error {
	r, err := s.match(c)
	if err != nil {
		return err
	}
	for _, l := range r.Lines {
		line(l)
	}
	return r.Err
}

// Lines returns the recorded command lines.
func (s *Script) Lines() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []string
	for _, c := range s.Calls {
		out = append(out, c.Line)
	}
	return out
}
