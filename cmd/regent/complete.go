package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/frkcn/regent/internal/env"
	"github.com/frkcn/regent/internal/share"
	"github.com/frkcn/regent/internal/store"
	"github.com/frkcn/regent/internal/ui"
	"github.com/frkcn/regent/internal/vm/tart"
	"github.com/frkcn/regent/profiles"
)

type completer = func(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective)

const noFiles = cobra.ShellCompDirectiveNoFileComp

// envsWhere completes environment names (with their state), for the first argument.
func envsWhere(keep func(*store.Env) bool) completer {
	return func(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
		if len(args) > 0 {
			return nil, noFiles
		}
		return envNames(keep), noFiles
	}
}

func envNames(keep func(*store.Env) bool) []string {
	envs, _ := store.List()
	var out []string
	for _, e := range envs {
		if keep != nil && !keep(e) {
			continue
		}
		desc := e.Profile
		if len(e.Agents) > 0 {
			desc += " · " + strings.Join(e.Agents, ",")
		}
		if e.Desktop {
			desc += " · desktop"
		}
		if e.Egress {
			desc += " · guarded"
		}
		out = append(out, e.Name+"\t"+desc)
	}
	return out
}

// snapshotsOf completes the snapshots of the environment in args[0].
func snapshotsOf(env0 string) []string {
	snaps, _ := env.Snapshots(env0)
	var out []string
	for _, s := range snaps {
		out = append(out, s.Name+"\t"+s.Created.Local().Format("2 Jan 15:04"))
	}
	return out
}

// list completes comma-separated values: the part after the last comma.
func list(values func() []string) completer {
	return func(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
		done := ""
		if i := strings.LastIndex(toComplete, ","); i >= 0 {
			done = toComplete[:i+1]
		}
		have := map[string]bool{}
		for _, v := range strings.Split(done, ",") {
			have[v] = true
		}
		var out []string
		for _, v := range values() {
			name, _, _ := strings.Cut(v, "\t")
			if done != "" && (name == "none" || name == "detected") {
				continue // only on their own
			}
			if !have[name] {
				out = append(out, done+v)
			}
		}
		return out, noFiles | cobra.ShellCompDirectiveNoSpace
	}
}

func fixed(values ...string) completer {
	return func(*cobra.Command, []string, string) ([]string, cobra.ShellCompDirective) { return values, noFiles }
}

// addCompletions gives regent's commands suggestions for their arguments and flags, and
// friendlier errors when an environment name is missing.
func addCompletions(root *cobra.Command) {
	all := func(*store.Env) bool { return true }
	running := func(e *store.Env) bool { return liveState(e) == "running" }
	stopped := func(e *store.Env) bool { return liveState(e) != "running" }
	desktop := func(e *store.Env) bool { return e.Desktop }
	guarded := func(e *store.Env) bool { return e.Egress }
	protected := func(e *store.Env) bool { return e.Protected }
	unprotected := func(e *store.Env) bool { return !e.Protected }

	envArg := map[string]func(*store.Env) bool{
		"ports": all, "ssh": all, "rm": unprotected, "reset": all, "protect": unprotected, "unprotect": protected, "forward": all, "fork": all,
		"start": stopped, "stop": running, "desktop": desktop, "open": desktop,
		"snapshot create": all, "snapshot ls": all, "egress ls": guarded, "egress log": guarded,
	}
	for path, keep := range envArg {
		if c := find(root, path); c != nil {
			c.ValidArgsFunction = envsWhere(keep)
			c.Args = hintEnv(c.Args, keep)
		}
	}
	for _, path := range []string{"snapshot rm", "snapshot restore"} {
		if c := find(root, path); c != nil {
			c.ValidArgsFunction = func(cmd *cobra.Command, args []string, _ string) ([]string, cobra.ShellCompDirective) {
				switch len(args) {
				case 0:
					return envNames(func(e *store.Env) bool { return len(snapshotsOf(e.Name)) > 0 }), noFiles
				case 1:
					return snapshotsOf(args[0]), noFiles
				}
				return nil, noFiles
			}
		}
	}
	for _, path := range []string{"egress allow", "egress deny"} {
		if c := find(root, path); c != nil {
			c.ValidArgsFunction = func(cmd *cobra.Command, args []string, _ string) ([]string, cobra.ShellCompDirective) {
				if len(args) == 0 {
					return envNames(guarded), noFiles
				}
				if e, err := store.Load(args[0]); err == nil && cmd.Name() == "deny" {
					return e.Allow, noFiles
				}
				return nil, noFiles
			}
		}
	}
	if c := find(root, "secret rm"); c != nil {
		c.ValidArgsFunction = func(*cobra.Command, []string, string) ([]string, cobra.ShellCompDirective) {
			return secretNames(), noFiles
		}
	}

	profileNames := func() []string {
		var out []string
		for _, n := range profiles.ProfileNames() {
			p, _ := profiles.Get(n)
			out = append(out, n+"\t"+p.Summary)
		}
		return out
	}
	agentNames := func() []string {
		out := []string{"none\tno agents", "detected\tthe agents on this Mac"}
		for _, f := range profiles.Agents() {
			out = append(out, f.ID+"\t"+f.Name)
		}
		return out
	}
	shareNames := func() []string {
		out := []string{"none\tshare nothing"}
		for _, it := range share.Items {
			out = append(out, it.ID+"\t"+it.Name)
		}
		return out
	}
	flags := map[string]completer{
		"profile": func(*cobra.Command, []string, string) ([]string, cobra.ShellCompDirective) {
			return profileNames(), noFiles
		},
		"agents":  list(agentNames),
		"share":   list(shareNames),
		"secret":  list(secretNames),
		"network": fixed("tailnet\tTailscale, with ssh as backup", "ssh\tssh only: this Mac"),
		"egress":  fixed("guarded\tonly through regent's proxy, to allowed hosts", "open\tdirect"),
		"from": func(cmd *cobra.Command, args []string, _ string) ([]string, cobra.ShellCompDirective) {
			if len(args) == 0 {
				return nil, noFiles
			}
			return snapshotsOf(args[0]), noFiles
		},
	}
	var walk func(c *cobra.Command)
	walk = func(c *cobra.Command) {
		for name, fn := range flags {
			if c.Flags().Lookup(name) != nil {
				_ = c.RegisterFlagCompletionFunc(name, fn)
			}
		}
		for _, s := range c.Commands() {
			walk(s)
		}
	}
	walk(root)
}

func secretNames() []string {
	cfg, err := store.LoadConfig()
	if err != nil {
		return nil
	}
	var out []string
	for _, s := range cfg.Secrets {
		out = append(out, s.Name+"\t"+s.Env+" for "+strings.Join(s.Hosts, ","))
	}
	return out
}

// liveState is the machine's state, without the slow parts of env.List.
func liveState(e *store.Env) string {
	if e.Backend == "tart" {
		out, err := exec.Command("tart", "list", "--format", "json").Output()
		if err != nil {
			return "stopped"
		}
		vms, err := tart.ParseList(string(out))
		if err != nil {
			return "stopped"
		}
		for _, v := range vms {
			if v.Name == e.ContainerName() && v.Running {
				return "running"
			}
		}
		return "stopped"
	}
	out, err := exec.Command("container", "ls", "--format", "json").Output()
	if err == nil && strings.Contains(string(out), `"id":"`+e.ContainerName()+`"`) {
		return "running"
	}
	return "stopped"
}

func find(root *cobra.Command, path string) *cobra.Command {
	c, _, err := root.Find(strings.Fields(path))
	if err != nil || c == root {
		return nil
	}
	return c
}

// hintEnv wraps an argument check: with no environment name given, the error lists the
// environments the command could mean.
func hintEnv(check cobra.PositionalArgs, keep func(*store.Env) bool) cobra.PositionalArgs {
	return func(cmd *cobra.Command, args []string) error {
		if len(args) > 0 || check == nil {
			if check != nil {
				return check(cmd, args)
			}
			return nil
		}
		if err := check(cmd, args); err == nil {
			return nil
		}
		names := envNames(keep)
		var short []string
		for _, n := range names {
			name, _, _ := strings.Cut(n, "\t")
			short = append(short, name)
		}
		fix := "regent create NAME"
		if len(short) > 0 {
			fix = "one of: " + strings.Join(short, ", ")
		}
		return &ui.Problem{What: cmd.CommandPath() + " needs an environment name", Fix: fix + "\n(Tab completes names once completion is on: regent completion install)"}
	}
}

// completionInstallCmd installs completion for the shells on this Mac.
func (a *app) completionInstallCmd(root *cobra.Command) *cobra.Command {
	return &cobra.Command{
		Use:   "install",
		Short: "Install Tab completion for zsh, fish and carapace (nushell, and others carapace serves)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			t := ui.Stdout
			done := 0
			// zsh: into the first writable directory of an interactive zsh's fpath, else into
			// ~/.local/share/zsh/site-functions with the line .zshrc needs.
			if _, err := exec.LookPath("zsh"); err == nil {
				out, _ := exec.Command("zsh", "-ic", "print -l $fpath").Output()
				for _, dir := range strings.Fields(string(out)) {
					if fi, err := os.Stat(dir); err != nil || !fi.IsDir() || !writable(dir) || strings.HasPrefix(dir, "/usr/share") {
						continue
					}
					f, err := os.Create(filepath.Join(dir, "_regent"))
					if err != nil {
						continue
					}
					err = root.GenZshCompletion(f)
					f.Close()
					if err == nil {
						fmt.Printf("%s zsh  %s %s\n", t.Paint(ui.Success, t.G(ui.GDone)), filepath.Join(dir, "_regent"), t.Dim("(new zsh sessions)"))
						done++
					}
					break
				}
				if done == 0 {
					home, _ := os.UserHomeDir()
					dir := filepath.Join(home, ".local", "share", "zsh", "site-functions")
					if os.MkdirAll(dir, 0o755) == nil {
						if f, err := os.Create(filepath.Join(dir, "_regent")); err == nil {
							if root.GenZshCompletion(f) == nil {
								fmt.Printf("%s zsh  %s\n     %s\n", t.Paint(ui.Success, t.G(ui.GDone)), f.Name(),
									t.Dim("add to ~/.zshrc, before compinit: fpath=(~/.local/share/zsh/site-functions $fpath)"))
								done++
							}
							f.Close()
						}
					}
				}
			}
			if _, err := exec.LookPath("fish"); err == nil {
				home, _ := os.UserHomeDir()
				dir := filepath.Join(home, ".config", "fish", "completions")
				if os.MkdirAll(dir, 0o755) == nil {
					if f, err := os.Create(filepath.Join(dir, "regent.fish")); err == nil {
						if root.GenFishCompletion(f, true) == nil {
							fmt.Printf("%s fish %s\n", t.Paint(ui.Success, t.G(ui.GDone)), f.Name())
							done++
						}
						f.Close()
					}
				}
			}
			// carapace: a spec that asks regent itself (cobra's __complete).
			if _, err := exec.LookPath("carapace"); err == nil {
				cfgDir, _ := os.UserConfigDir()
				dir := filepath.Join(cfgDir, "carapace", "specs")
				spec := "# yaml-language-server: $schema=https://carapace.sh/schemas/command.json\nname: regent\ndescription: Disposable environments on your Mac, each one a Rex host\nparsing: disabled\ncompletion:\n  positionalany: [\"$carapace.bridge.Cobra([regent])\"]\n"
				if os.MkdirAll(dir, 0o755) == nil && os.WriteFile(filepath.Join(dir, "regent.yaml"), []byte(spec), 0o644) == nil {
					fmt.Printf("%s carapace %s %s\n", t.Paint(ui.Success, t.G(ui.GDone)), filepath.Join(dir, "regent.yaml"), t.Dim("(nushell and other shells carapace serves)"))
					done++
				}
			}
			if done == 0 {
				return &ui.Problem{What: "No shell to install completion for", Fix: "regent completion zsh|bash|fish|powershell --help"}
			}
			return nil
		},
	}
}

func writable(dir string) bool {
	f, err := os.CreateTemp(dir, ".regent-probe-*")
	if err != nil {
		return false
	}
	f.Close()
	os.Remove(f.Name())
	return true
}
