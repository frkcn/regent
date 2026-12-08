// Command regent creates isolated Linux (Apple container) and macOS (Tart) environments,
// reachable over ssh and optionally Tailscale, for people and coding agents. When Rex or
// herdr is installed, each environment is listed there too.
//
// This package only reads flags, calls internal/env and prints results.
package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/frkcn/regent/internal/env"
	"github.com/frkcn/regent/internal/herdrhost"
	"github.com/frkcn/regent/internal/progress"
	"github.com/frkcn/regent/internal/rexhost"
	"github.com/frkcn/regent/internal/run"
	"github.com/frkcn/regent/internal/sshconf"
	"github.com/frkcn/regent/internal/store"
	"github.com/frkcn/regent/internal/tailnet"
	"github.com/frkcn/regent/internal/ui"
	"github.com/frkcn/regent/internal/vm/applecontainer"
	"github.com/frkcn/regent/internal/vm/tart"
)

var version = "dev"

// app holds what the commands share: flags and the trace of this run.
type app struct {
	quiet   bool
	verbose bool
	trace   *run.Trace
}

// sys runs the Mac commands that aren't a backend's (launchctl, container network), so
// they show in -v and regent trace like the rest.
var sys run.Runner = run.OS{}

func (a *app) runner() run.Runner { return run.OS{Verbose: a.verbose, Trace: a.trace} }

func (a *app) deps() env.Deps {
	r := a.runner()
	cache, err := os.UserCacheDir()
	if err != nil {
		cache = os.TempDir()
	}
	d := env.Deps{
		VM:       applecontainer.Backend{R: r},
		Mac:      tart.Backend{StateDir: filepath.Join(store.StateRoot(), "tart")},
		SSH:      sshconf.Manager{R: r},
		CacheDir: filepath.Join(cache, "regent", "build"),
	}
	if useRex() {
		d.Hosts = append(d.Hosts, rexhost.Integration{CLI: rexhost.CLI{R: r}})
	}
	if useHerdr() {
		d.Hosts = append(d.Hosts, herdrhost.Integration{R: r, CacheDir: filepath.Join(cache, "regent")})
	}
	ts := a.tailscaleConfig()
	if ts.OAuthClientID != "" && ts.OAuthClientSecret != "" {
		api := &tailnet.API{Credentials: tailnet.RefCredentials(ts.OAuthClientID, ts.OAuthClientSecret)}
		d.Devices = api
		d.FindKey = func(context.Context) (env.KeySource, bool) {
			return tailnet.MintedKey{API: api, Tags: env.Tags, Description: "regent"}, true
		}
	} else {
		d.FindKey = func(ctx context.Context) (env.KeySource, bool) {
			if ts.AuthKey != "" {
				return tailnet.RefKey(ts.AuthKey), true
			}
			return env.FindKey(ctx)
		}
	}
	return d
}

// refuseSandbox stops a command that needs the machines when it runs in Codex's command
// sandbox (CODEX_SANDBOX), which blocks Apple container, Tart and the VM network: regent
// would see every environment as missing and every service as stopped, and an agent would
// act on that. Help, version and the skill work anywhere.
func refuseSandbox(cmd *cobra.Command) error {
	if os.Getenv("CODEX_SANDBOX") == "" {
		return nil
	}
	for c := cmd; c != nil; c = c.Parent() {
		switch c.Name() {
		case "version", "help", "skill", "completion", cobra.ShellCompRequestCmd, cobra.ShellCompNoDescRequestCmd:
			return nil
		}
	}
	return &ui.Problem{
		What: "Regent can't run inside Codex's sandbox",
		Why:  "it starts and reaches VMs (Apple container, Tart, ssh), which the sandbox blocks",
		Fix:  "run this command again with escalated permissions (outside the sandbox)",
	}
}

// useRex and useHerdr say whether regent lists environments in Rex and herdr: when
// they're installed on this Mac, unless REGENT_INTEGRATIONS names the ones to use
// ("rex,herdr", "herdr", "none").
func useRex() bool   { return useIntegration("rex") }
func useHerdr() bool { return useIntegration("herdr") }

func useIntegration(name string) bool {
	if v, ok := os.LookupEnv("REGENT_INTEGRATIONS"); ok {
		for _, s := range strings.Split(v, ",") {
			if strings.TrimSpace(s) == name {
				return run.Has(name)
			}
		}
		return false
	}
	return run.Has(name)
}

// tailscaleConfig is the [tailscale] section of config.toml, overridden by
// REGENT_TS_OAUTH_CLIENT_ID, REGENT_TS_OAUTH_CLIENT_SECRET and REGENT_TS_AUTHKEY_REF.
func (a *app) tailscaleConfig() store.Tailscale {
	cfg, err := store.LoadConfig()
	if err != nil {
		cfg = &store.Config{}
	}
	ts := cfg.Tailscale
	if ts.OPAccount != "" {
		tailnet.OPAccount = ts.OPAccount
	}
	for env, dst := range map[string]*string{
		"REGENT_TS_OAUTH_CLIENT_ID":     &ts.OAuthClientID,
		"REGENT_TS_OAUTH_CLIENT_SECRET": &ts.OAuthClientSecret,
		"REGENT_TS_AUTHKEY_REF":         &ts.AuthKey,
	} {
		if v := os.Getenv(env); v != "" {
			*dst = v
		}
	}
	return ts
}

// progress starts the terminal display: every step (design option A) or one live line
// per phase with --quiet (option C). Steps are traced when REGENT_TRACE is set.
func (a *app) progress() (*ui.Progress, progress.Reporter) {
	mode := ui.Full
	if a.quiet {
		mode = ui.Quiet
	}
	p := ui.New(mode)
	return p, traced(p, a.trace)
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()

	fillPath()
	a := &app{}
	if os.Getenv("REGENT_TRACE") != "" {
		a.trace = run.NewTrace()
	}
	root := &cobra.Command{
		Use:   "regent",
		Short: "Disposable Linux and macOS environments on your Mac, for you and your agents",
		Long: "Disposable Linux and macOS environments on your Mac, for you and your agents.\n\n" +
			"Open the dashboard with regent dashboard (or regent dash). With Rex or herdr installed,\n" +
			"every environment is listed there too. Agents learn regent from its skill: regent skill\n" +
			"setup.",
		Version:       version,
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.NoArgs,
	}
	root.PersistentFlags().BoolVarP(&a.verbose, "verbose", "v", false, "print every command regent runs")
	root.PersistentFlags().BoolVarP(&a.quiet, "quiet", "q", false, "one live line instead of every step")
	root.SetVersionTemplate(versionText() + "\n")
	finishUpdateCheck := func() {}
	root.PersistentPreRunE = func(cmd *cobra.Command, args []string) error {
		sys = a.runner() // after flags: -v and trace see launchctl and the rest
		if err := refuseSandbox(cmd); err != nil {
			return err
		}
		afterUpgrade(cmd)
		finishUpdateCheck = updateCheck(cmd.Context(), cmd)
		return nil
	}
	root.AddCommand(a.dashboardCmd(), a.versionCmd(), a.rexCmd(), a.skillCmd(), a.screenCmd(), a.idleCmd(), a.portsCmd(), a.sshProxyCmd(), a.pruneCmd(), a.egressCmd(), a.secretCmd(), a.snapshotCmd(), a.forkCmd(), a.setupCmd(), a.desktopCmd(), a.createCmd(), a.upCmd(), a.startCmd(), a.stopCmd(), a.resetCmd(), a.rmCmd(), a.protectCmd(), a.unprotectCmd(), a.forwardCmd(), a.openCmd(), a.lsCmd(), a.sshCmd(),
		a.agentsCmd(), a.doctorCmd(), a.traceCmd(), a.tailnetWaitCmd(), a.tailnetCmd(), a.configCmd(), a.shareCmd(), a.updateCmd())
	root.InitDefaultCompletionCmd()
	if c, _, err := root.Find([]string{"completion"}); err == nil && c != root {
		c.AddCommand(a.completionInstallCmd(root))
	}
	addCompletions(root)
	requireSubcommands(root)

	err := root.ExecuteContext(ctx)
	finishUpdateCheck()
	if a.trace != nil {
		saveTrace(a.trace, strings.Join(os.Args[1:], " "))
	}
	if err != nil {
		ui.PrintError(explain(err))
		os.Exit(1)
	}
}

// interactive reports whether a person is at the terminal (stdin and stderr are TTYs).
func interactive() bool {
	return term.IsTerminal(int(os.Stdin.Fd())) && term.IsTerminal(int(os.Stderr.Fd()))
}

// requireSubcommands gives every command group (regent, regent snapshot, ...) a run that
// shows its help when called alone and fails on anything else. Without one, cobra prints
// the help for regent bogus or regent snapshot save and exits 0, and an agent takes that
// for success.
func requireSubcommands(c *cobra.Command) {
	for _, sub := range c.Commands() {
		requireSubcommands(sub)
	}
	if !c.HasSubCommands() || c.Runnable() {
		return
	}
	c.Args = cobra.ArbitraryArgs
	c.RunE = func(cmd *cobra.Command, args []string) error {
		if len(args) > 0 {
			return &ui.Problem{What: fmt.Sprintf("Unknown command %q for %s", args[0], cmd.CommandPath()),
				Fix: cmd.CommandPath() + " --help"}
		}
		return cmd.Help()
	}
}
