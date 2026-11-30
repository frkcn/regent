package main

import (
	"bufio"
	"fmt"
	"os"
	"strconv"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/frkcn/regent/internal/config"
	"github.com/frkcn/regent/internal/state"
	"github.com/frkcn/regent/profiles"
)

func agentsCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "agents",
		Short: "List the agents regent can install, and set the default selection",
		Long: `Agents are optional add-ons installed into an environment's image: Claude Code,
Codex, opencode, pi, Gemini CLI. Each selection is built into an image once and reused.

Regent never copies agent logins or API keys from your Mac. Log in inside the
environment (claude, codex login, ...).`,
	}
	cmd.AddCommand(&cobra.Command{
		Use:   "ls",
		Short: "List available agents, which are on this Mac, and the default selection",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := config.Load()
			if err != nil {
				return err
			}
			def := map[string]bool{}
			if cfg.Create.Agents != nil {
				for _, id := range *cfg.Create.Agents {
					def[id] = true
				}
			}
			tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
			fmt.Fprintln(tw, "ID\tNAME\tON THIS MAC\tDEFAULT")
			for _, f := range profiles.Agents() {
				fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", f.ID, f.Name, yes(profiles.IsDetected(f)), yes(def[f.ID]))
			}
			if err := tw.Flush(); err != nil {
				return err
			}
			if cfg.Create.Agents == nil {
				fmt.Println("\nNo default yet: regent create will ask. Set one with: regent agents default ID,ID|detected|none")
			}
			return nil
		},
	})
	cmd.AddCommand(&cobra.Command{
		Use:   "default [ID,ID... | detected | none]",
		Short: "Show or set the agents installed in new environments",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := config.Load()
			if err != nil {
				return err
			}
			if len(args) == 0 {
				if cfg.Create.Agents == nil {
					fmt.Println("not set (regent create will ask)")
				} else {
					fmt.Println(profiles.Names(*cfg.Create.Agents))
				}
				return nil
			}
			ids, err := profiles.ParseList(args[0])
			if err != nil {
				return err
			}
			cfg.Create.Agents = &ids
			if err := cfg.Save(); err != nil {
				return err
			}
			fmt.Printf("Default agents: %s (saved in %s)\n", profiles.Names(ids), config.Path())
			return nil
		},
	})
	return cmd
}

func yes(b bool) string {
	if b {
		return "yes"
	}
	return "-"
}

// chooseAgents decides which agents a new environment gets:
// the --agents flag, else the saved default, else ask (in a terminal), else none.
func chooseAgents(flag string, flagSet bool, envName string) ([]string, error) {
	if flagSet {
		return profiles.ParseList(flag)
	}
	cfg, err := config.Load()
	if err != nil {
		return nil, err
	}
	if cfg.Create.Agents != nil {
		ids := *cfg.Create.Agents
		step("agents: %s (your default; change with --agents or regent agents default)", profiles.Names(ids))
		return ids, nil
	}
	if !interactive() {
		step("agents: none (no default set and no terminal to ask; use --agents or regent agents default)")
		return []string{}, nil
	}
	ids, err := promptAgents(envName)
	if err != nil {
		return nil, err
	}
	if askYesNo("Use this selection for future environments?", true) {
		cfg.Create.Agents = &ids
		if err := cfg.Save(); err != nil {
			return nil, err
		}
		fmt.Fprintf(os.Stderr, "Saved. Change it with: regent agents default\n")
	}
	return ids, nil
}

func interactive() bool {
	for _, f := range []*os.File{os.Stdin, os.Stderr} {
		fi, err := f.Stat()
		if err != nil || fi.Mode()&os.ModeCharDevice == 0 {
			return false
		}
	}
	return true
}

var stdin = bufio.NewReader(os.Stdin)

func promptAgents(envName string) ([]string, error) {
	agents := profiles.Agents()
	selected := make([]bool, len(agents))
	for i, f := range agents {
		selected[i] = profiles.IsDetected(f)
	}
	for {
		fmt.Fprintf(os.Stderr, "\nAgents to install in %s (the ones found on this Mac are pre-selected):\n", envName)
		for i, f := range agents {
			mark, note := " ", ""
			if selected[i] {
				mark = "x"
			}
			if profiles.IsDetected(f) {
				note = "  (on this Mac)"
			}
			fmt.Fprintf(os.Stderr, "  %d [%s] %s%s\n", i+1, mark, f.Name, note)
		}
		fmt.Fprint(os.Stderr, "Toggle with numbers (e.g. \"2 4\"), a = all, n = none, Enter = continue: ")
		line, err := stdin.ReadString('\n')
		if err != nil {
			return nil, fmt.Errorf("reading selection: %w", err)
		}
		line = strings.TrimSpace(line)
		switch line {
		case "":
			var ids []string
			for i, f := range agents {
				if selected[i] {
					ids = append(ids, f.ID)
				}
			}
			if ids == nil {
				ids = []string{}
			}
			return ids, nil
		case "a", "all":
			for i := range selected {
				selected[i] = true
			}
			continue
		case "n", "none":
			for i := range selected {
				selected[i] = false
			}
			continue
		}
		for _, tok := range strings.FieldsFunc(line, func(r rune) bool { return r == ' ' || r == ',' }) {
			n, err := strconv.Atoi(tok)
			if err != nil || n < 1 || n > len(agents) {
				fmt.Fprintf(os.Stderr, "  ignoring %q\n", tok)
				continue
			}
			selected[n-1] = !selected[n-1]
		}
	}
}

func askYesNo(q string, def bool) bool {
	hint := "[Y/n]"
	if !def {
		hint = "[y/N]"
	}
	fmt.Fprintf(os.Stderr, "%s %s ", q, hint)
	line, err := stdin.ReadString('\n')
	if err != nil {
		return def
	}
	switch strings.ToLower(strings.TrimSpace(line)) {
	case "":
		return def
	case "y", "yes":
		return true
	default:
		return false
	}
}

// agentVersions reports the installed version of each agent in a running environment.
func agentVersions(cmd *cobra.Command, env *state.Env) {
	feats, err := profiles.Resolve(env.Agents)
	if err != nil {
		return
	}
	for _, f := range feats {
		if f.Hidden {
			continue
		}
		out, err := sshExecLogin(cmd.Context(), env.Name, f.Version)
		if err != nil {
			warn("%s: %v", f.Name, err)
			continue
		}
		fmt.Printf("  %-12s %s\n", f.Name, firstLine(out))
	}
}

func firstLine(s string) string {
	s, _, _ = strings.Cut(s, "\n")
	return s
}
