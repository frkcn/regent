package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/frkcn/regent/internal/progress"
	"github.com/frkcn/regent/internal/run"
	"github.com/frkcn/regent/internal/store"
	"github.com/frkcn/regent/internal/ui"
)

type savedTrace struct {
	Command string     `json:"command"`
	At      time.Time  `json:"at"`
	Spans   []run.Span `json:"spans"`
}

func tracePath() string { return filepath.Join(store.StateRoot(), "last-trace.json") }

func saveTrace(t *run.Trace, command string) {
	b, err := json.MarshalIndent(savedTrace{Command: command, At: time.Now(), Spans: t.Spans()}, "", "  ")
	if err == nil && os.MkdirAll(store.StateRoot(), 0o700) == nil {
		_ = os.WriteFile(tracePath(), b, 0o600)
	}
}

func (a *app) traceCmd() *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:     "trace",
		Short:   "Show where the time went in the last traced run (REGENT_TRACE=1)",
		Example: "  REGENT_TRACE=1 regent create dev --agents none --network ssh --share none\n  regent trace",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			b, err := os.ReadFile(tracePath())
			if err != nil {
				return &ui.Problem{What: "No trace recorded yet", Fix: "REGENT_TRACE=1 regent <command>, then regent trace"}
			}
			if asJSON {
				_, err := os.Stdout.Write(b)
				return err
			}
			var st savedTrace
			if err := json.Unmarshal(b, &st); err != nil {
				return err
			}
			printWaterfall(st)
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print the raw spans")
	return cmd
}

// printWaterfall draws one bar per span on a shared timeline.
func printWaterfall(st savedTrace) {
	t := ui.Stdout
	var end time.Duration
	for _, s := range st.Spans {
		if e := s.Start + s.Dur; e > end {
			end = e
		}
	}
	if end <= 0 {
		end = time.Millisecond
	}
	const width = 40
	fmt.Printf("%s  %s  %s\n\n", t.Paint(ui.Accent, t.Bold(t.G(ui.GBrand)+" trace")), t.Bold("regent "+st.Command), t.Dim(fmtDur(end)+" · "+st.At.Local().Format("15:04:05")))
	for _, s := range st.Spans {
		from := int(int64(s.Start) * width / int64(end))
		n := int(int64(s.Dur) * width / int64(end))
		if n < 1 {
			n = 1
		}
		if from+n > width {
			n = width - from
		}
		role := ui.Info
		if s.Kind == "step" {
			role = ui.Accent
		}
		if s.Err != "" {
			role = ui.Error
		}
		bar := strings.Repeat(" ", from) + t.Paint(role, strings.Repeat(t.G(ui.GBarFull), n)) + strings.Repeat(" ", width-from-n)
		name := s.Name
		if s.Kind == "exec" {
			name = t.Dim(truncate(name, 60))
		}
		fmt.Printf("%s %s  %s\n", bar, ui.Pad(fmtDur(s.Dur), 7), name)
	}
}

func fmtDur(d time.Duration) string {
	switch {
	case d < time.Millisecond:
		return fmt.Sprintf("%dµs", d.Microseconds())
	case d < time.Second:
		return fmt.Sprintf("%dms", d.Milliseconds())
	case d < time.Minute:
		return fmt.Sprintf("%.1fs", d.Seconds())
	}
	return fmt.Sprintf("%dm%02ds", int(d.Minutes()), int(d.Seconds())%60)
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n-1] + "…"
}

// traced records every step as a span, next to the exec spans the runner records.
func traced(rep progress.Reporter, t *run.Trace) progress.Reporter {
	if t == nil {
		return rep
	}
	return tracedReporter{rep, t}
}

type tracedReporter struct {
	progress.Reporter
	t *run.Trace
}

func (r tracedReporter) Step(label string) progress.Step {
	return &tracedStep{Step: r.Reporter.Step(label), t: r.t, label: label}
}

func (r tracedReporter) Phase(label, doneLabel string, fold bool) progress.Phase {
	return tracedPhase{r.Reporter.Phase(label, doneLabel, fold), r.t}
}

type tracedPhase struct {
	progress.Phase
	t *run.Trace
}

func (p tracedPhase) Step(label string) progress.Step {
	return &tracedStep{Step: p.Phase.Step(label), t: p.t, label: label}
}

type tracedStep struct {
	progress.Step
	t     *run.Trace
	label string
	end   func(error)
}

func (s *tracedStep) Start() {
	if s.end == nil {
		s.end = s.t.Begin("step", s.label)
	}
	s.Step.Start()
}

func (s *tracedStep) finish(err error) {
	if s.end != nil {
		s.end(err)
		s.end = nil
	}
}

func (s *tracedStep) Done(n string) { s.finish(nil); s.Step.Done(n) }
func (s *tracedStep) Cached()       { s.finish(nil); s.Step.Cached() }
func (s *tracedStep) Skip(n string) { s.finish(nil); s.Step.Skip(n) }
func (s *tracedStep) Fail(n string) { s.finish(fmt.Errorf("%s", n)); s.Step.Fail(n) }
