package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/charmbracelet/huh"
	"github.com/spf13/cobra"

	"github.com/frkcn/regent/internal/egress"
	"github.com/frkcn/regent/internal/env"
	"github.com/frkcn/regent/internal/store"
	"github.com/frkcn/regent/internal/tailnet"
	"github.com/frkcn/regent/internal/ui"
)

// egressNetwork is the host-only network guarded environments use: its only way out is
// regent's proxy on the Mac, on the network's gateway.
const egressNetwork = "regent-egress"

const egressLabel = "dev.regent.egress"

func egressDir() string { return egress.Dir(store.StateRoot()) }

// egressGateway makes sure the network exists and returns its gateway (the Mac's
// address on it).
func egressGateway(ctx context.Context) (string, error) {
	inspect := func() (string, error) {
		out, err := exec.CommandContext(ctx, "container", "network", "inspect", egressNetwork).Output()
		if err != nil {
			return "", err
		}
		var n []struct {
			Status struct {
				Gateway string `json:"ipv4Gateway"`
			} `json:"status"`
		}
		if err := json.Unmarshal(out, &n); err != nil || len(n) == 0 || n[0].Status.Gateway == "" {
			return "", fmt.Errorf("network %s has no gateway", egressNetwork)
		}
		return n[0].Status.Gateway, nil
	}
	if gw, err := inspect(); err == nil {
		return gw, nil
	}
	if out, err := exec.CommandContext(ctx, "container", "network", "create", "--internal", "--label", egressLabel+"=1", egressNetwork).CombinedOutput(); err != nil {
		return "", fmt.Errorf("create network %s: %v: %s", egressNetwork, err, out)
	}
	return inspect()
}

// ensureGuard sets up what guarded environments need, the first time: the network, the
// proxy's CA, the proxy (a launchd agent) and its policy.
func ensureGuard(ctx context.Context) (*env.Guard, error) {
	gw, err := egressGateway(ctx)
	if err != nil {
		return nil, &ui.Problem{What: "Couldn't set up the guarded network", Why: err.Error()}
	}
	ca, err := egress.LoadOrCreateCA(egressDir())
	if err != nil {
		return nil, err
	}
	cfg, err := store.LoadConfig()
	if err != nil {
		return nil, err
	}
	if err := syncPolicy(cfg); err != nil {
		return nil, err
	}
	if err := ensureProxyService(); err != nil {
		return nil, &ui.Problem{What: "Couldn't start regent's egress proxy", Why: err.Error(), Fix: "regent egress serve (to see why)"}
	}
	_ = gw
	// The proxy is on the Mac's loopback; each guarded environment reaches it through an
	// ssh tunnel (regent's proxy service keeps it open) that ends on 127.0.0.1:3128 in the
	// guest. Only outgoing connections from the Mac: the macOS firewall isn't involved.
	g := &env.Guard{Network: egressNetwork, ProxyURL: fmt.Sprintf("http://127.0.0.1:%d", egress.Port), CAPEM: string(ca.PEM), Placeholders: map[string]string{}}
	for _, s := range cfg.Secrets {
		g.Placeholders[s.Name] = s.Env + "=" + egress.Placeholder(s.Name)
	}
	g.Sync = func() error {
		cfg, err := store.LoadConfig()
		if err != nil {
			return err
		}
		return syncPolicy(cfg)
	}
	return g, nil
}

// syncPolicy writes the proxy's policy from regent's state: guarded environments and the
// secrets. The proxy reloads it when it changes.
func syncPolicy(cfg *store.Config) error {
	envs, err := store.List()
	if err != nil {
		return err
	}
	p := &egress.Policy{Envs: map[string]egress.EnvPolicy{}}
	used := map[int]bool{}
	for _, e := range envs {
		if e.ProxyPort != 0 {
			used[e.ProxyPort] = true
		}
	}
	for _, e := range envs {
		if !e.Egress {
			continue
		}
		if e.ProxyPort == 0 { // the proxy's loopback port for this environment
			for port := 41280; ; port++ {
				if !used[port] {
					e.ProxyPort, used[port] = port, true
					break
				}
			}
			if err := e.Save(); err != nil {
				return err
			}
		}
		p.Envs[e.Name] = egress.EnvPolicy{Port: e.ProxyPort, Allow: e.Allow, Secrets: e.Secrets}
	}
	for _, s := range cfg.Secrets {
		p.Secrets = append(p.Secrets, egress.Secret{Name: s.Name, Env: s.Env, Hosts: s.Hosts, Ref: s.Ref})
	}
	return p.Save(egress.PolicyPath(store.StateRoot()))
}

func proxyPlist() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, "Library", "LaunchAgents", "dev.regent.egress.plist")
}

// ensureProxyService installs and starts the proxy as a launchd agent (kept running).
func ensureProxyService() error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	if p, err := filepath.EvalSymlinks(self); err == nil {
		self = p
	}
	plist := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key><string>dev.regent.egress</string>
  <key>ProgramArguments</key>
  <array><string>%s</string><string>egress</string><string>serve</string></array>
  <key>RunAtLoad</key><true/>
  <key>KeepAlive</key><true/>
  <key>ThrottleInterval</key><integer>5</integer>
  <key>StandardOutPath</key><string>%s</string>
  <key>StandardErrorPath</key><string>%s</string>
</dict>
</plist>
`, self, filepath.Join(egressDir(), "proxy.log"), filepath.Join(egressDir(), "proxy.log"))
	if err := os.MkdirAll(egressDir(), 0o700); err != nil {
		return err
	}
	old, _ := os.ReadFile(proxyPlist())
	domain := "gui/" + strconv.Itoa(os.Getuid())
	if string(old) != plist {
		if err := os.MkdirAll(filepath.Dir(proxyPlist()), 0o755); err != nil {
			return err
		}
		_ = exec.Command("launchctl", "bootout", domain+"/dev.regent.egress").Run()
		if err := os.WriteFile(proxyPlist(), []byte(plist), 0o644); err != nil {
			return err
		}
	}
	if exec.Command("launchctl", "print", domain+"/dev.regent.egress").Run() != nil {
		if out, err := exec.Command("launchctl", "bootstrap", domain, proxyPlist()).CombinedOutput(); err != nil {
			return fmt.Errorf("launchctl bootstrap: %v: %s", err, out)
		}
	}
	// A rebuilt or updated regent: restart the proxy so it runs the new binary.
	if fi, err := os.Stat(self); err == nil {
		stamp := filepath.Join(egressDir(), "binary")
		cur := fmt.Sprintf("%d", fi.ModTime().UnixNano())
		if old, _ := os.ReadFile(stamp); string(old) != cur {
			_ = exec.Command("launchctl", "kickstart", "-k", domain+"/dev.regent.egress").Run()
			_ = os.WriteFile(stamp, []byte(cur), 0o600)
		}
	}
	return nil
}

func (a *app) egressCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "egress",
		Short: "What guarded environments may reach (create --egress guarded), and what they did",
		Long: "A guarded environment (create or reset with --egress guarded) is on a host-only network:\n" +
			"its only way out is regent's proxy on this Mac, which allows the hosts in its list and\n" +
			"refuses the rest, and puts secrets (regent secret) into its requests, so agents never\n" +
			"hold them. Changes to the list apply at once.",
	}
	show := &cobra.Command{
		Use:   "ls [NAME]",
		Short: "Show guarded environments and the hosts they may reach",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			envs, err := store.List()
			if err != nil {
				return err
			}
			t := ui.Stdout
			n := 0
			for _, e := range envs {
				if !e.Egress || (len(args) == 1 && e.Name != args[0]) {
					continue
				}
				n++
				fmt.Printf("%s  %s\n", t.Bold(e.Name), t.Dim("secrets: "+orNone(e.Secrets)))
				fmt.Printf("  %s\n", strings.Join(e.Allow, " "))
			}
			if n == 0 {
				fmt.Println("No guarded environments.")
			}
			return nil
		},
	}
	change := func(use, short string, add bool) *cobra.Command {
		return &cobra.Command{
			Use:   use + " NAME HOST...",
			Short: short,
			Args:  cobra.MinimumNArgs(2),
			RunE: func(cmd *cobra.Command, args []string) error {
				e, err := store.Load(args[0])
				if err != nil {
					return &env.Error{Op: "egress", Env: args[0], Kind: env.NotFound}
				}
				if !e.Egress {
					return &ui.Problem{What: args[0] + " isn't guarded", Fix: "regent reset " + args[0] + " --egress guarded"}
				}
				e.Allow = editList(e.Allow, args[1:], add)
				if err := e.Save(); err != nil {
					return err
				}
				cfg, err := store.LoadConfig()
				if err != nil {
					return err
				}
				if err := syncPolicy(cfg); err != nil {
					return err
				}
				fmt.Printf("%s %s may reach: %s\n", ui.Stdout.Paint(ui.Success, ui.Stdout.G(ui.GDone)), args[0], strings.Join(e.Allow, " "))
				return nil
			},
		}
	}
	var lines int
	logCmd := &cobra.Command{
		Use:   "log [NAME]",
		Short: "Show what guarded environments connected to (allowed and refused)",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			data, err := os.ReadFile(filepath.Join(egressDir(), "egress.log"))
			if err != nil {
				fmt.Println("Nothing yet.")
				return nil
			}
			all := strings.Split(strings.TrimRight(string(data), "\n"), "\n")
			var out []string
			for _, l := range all {
				if len(args) == 0 || strings.Contains(l, " "+args[0]+" ") {
					out = append(out, l)
				}
			}
			if len(out) > lines {
				out = out[len(out)-lines:]
			}
			fmt.Println(strings.Join(out, "\n"))
			return nil
		},
	}
	logCmd.Flags().IntVarP(&lines, "lines", "n", 40, "how many lines")
	serve := &cobra.Command{
		Use:    "serve",
		Short:  "Run regent's egress proxy (launchd runs it)",
		Hidden: true,
		Args:   cobra.NoArgs,
		RunE:   func(cmd *cobra.Command, args []string) error { return serveProxy(cmd.Context()) },
	}
	cmd.AddCommand(show, change("allow", "Let a guarded environment reach more hosts (exact, or *.domain)", true),
		change("deny", "Take hosts off a guarded environment's list", false), logCmd, serve)
	return cmd
}

func orNone(l []string) string {
	if len(l) == 0 {
		return "none"
	}
	return strings.Join(l, ",")
}

func editList(list, items []string, add bool) []string {
	set := map[string]bool{}
	for _, l := range list {
		set[l] = true
	}
	for _, i := range items {
		set[i] = add
	}
	out := []string{}
	for _, l := range list {
		if set[l] {
			out = append(out, l)
			delete(set, l)
		}
	}
	for _, i := range items {
		if set[i] {
			out = append(out, i)
			delete(set, i)
		}
	}
	return out
}

// serveProxy runs the proxy: one loopback listener per guarded environment, and an ssh
// tunnel to each that puts the proxy at 127.0.0.1:3128 in the guest. It follows the
// policy file as environments come and go.
func serveProxy(ctx context.Context) error {
	ca, err := egress.LoadOrCreateCA(egressDir())
	if err != nil {
		return err
	}
	logf, err := os.OpenFile(filepath.Join(egressDir(), "egress.log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	defer logf.Close()
	p := &egress.Proxy{
		PolicyPath: egress.PolicyPath(store.StateRoot()),
		CA:         ca,
		Log:        log.New(logf, "", log.LstdFlags),
		Resolve:    tailnet.ReadSecret,
	}
	type running struct {
		port   int
		cancel context.CancelFunc
	}
	active := map[string]running{}
	log.Printf("regent egress proxy started")
	for {
		pol, err := egress.LoadPolicy(egress.PolicyPath(store.StateRoot()))
		if err == nil {
			for name, r := range active {
				if e, ok := pol.Envs[name]; !ok || e.Port != r.port {
					r.cancel()
					delete(active, name)
					log.Printf("%s: stopped", name)
				}
			}
			for name, e := range pol.Envs {
				if _, ok := active[name]; ok || e.Port == 0 {
					continue
				}
				ectx, cancel := context.WithCancel(ctx)
				active[name] = running{e.Port, cancel}
				go serveEnv(ectx, p, name, e.Port)
				go tunnel(ectx, name, e.Port)
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
}

// serveEnv serves one environment's traffic on its loopback port.
func serveEnv(ctx context.Context, p *egress.Proxy, name string, port int) {
	ln, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		log.Printf("%s: listen on %d: %v", name, port, err)
		return
	}
	srv := &http.Server{Handler: p.For(name), ReadHeaderTimeout: 30 * time.Second}
	go func() { <-ctx.Done(); srv.Close() }()
	log.Printf("%s: proxy on %s", name, ln.Addr())
	_ = srv.Serve(ln)
}

// tunnel keeps an ssh tunnel from the guest's 127.0.0.1:3128 to the environment's
// loopback port open, reconnecting while the environment is stopped or restarting.
func tunnel(ctx context.Context, name string, port int) {
	host := store.ContainerName(name)
	for ctx.Err() == nil {
		c := exec.CommandContext(ctx, "ssh", "-N", "-o", "BatchMode=yes", "-o", "ExitOnForwardFailure=yes",
			"-o", "ServerAliveInterval=15", "-o", "ServerAliveCountMax=3",
			"-R", fmt.Sprintf("127.0.0.1:%d:127.0.0.1:%d", egress.Port, port), host)
		out, err := c.CombinedOutput()
		if ctx.Err() != nil {
			return
		}
		log.Printf("%s: tunnel ended: %v %s", name, err, strings.TrimSpace(string(out)))
		select {
		case <-ctx.Done():
			return
		case <-time.After(3 * time.Second):
		}
	}
}

// containerNames maps a guest IP to its environment name (container labels), cached.
func containerNames() func(ip string) string {
	var mu sync.Mutex
	var at time.Time
	byIP := map[string]string{}
	return func(ip string) string {
		mu.Lock()
		defer mu.Unlock()
		if n, ok := byIP[ip]; ok && time.Since(at) < 10*time.Second {
			return n
		}
		out, err := exec.Command("container", "ls", "--format", "json").Output()
		if err != nil {
			return ""
		}
		var cs []struct {
			Configuration struct {
				Labels map[string]string `json:"labels"`
			} `json:"configuration"`
			Status struct {
				Networks []struct {
					Address string `json:"ipv4Address"`
				} `json:"networks"`
			} `json:"status"`
		}
		if json.Unmarshal(out, &cs) != nil {
			return ""
		}
		byIP, at = map[string]string{}, time.Now()
		for _, c := range cs {
			for _, n := range c.Status.Networks {
				addr, _, _ := strings.Cut(n.Address, "/")
				byIP[addr] = c.Configuration.Labels["dev.regent.name"]
			}
		}
		return byIP[ip]
	}
}

func (a *app) secretCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "secret",
		Short: "Secrets regent's proxy puts into guarded environments' requests (they never hold them)",
		Long: "A secret is a value (an API key) that a guarded environment sees only as a placeholder in\n" +
			"an environment variable; regent's proxy swaps in the real value in requests to the\n" +
			"secret's hosts. Give it to an environment with create/reset --secret NAME.",
	}
	var envVar, hosts, ref string
	set := &cobra.Command{
		Use:     "set NAME",
		Short:   "Add or change a secret (asks for the value, kept in the macOS Keychain, unless --ref)",
		Example: "  regent secret set anthropic --env ANTHROPIC_API_KEY --host api.anthropic.com\n  regent secret set openai --env OPENAI_API_KEY --host api.openai.com --ref 'op://Personal/OpenAI/key'",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			name := args[0]
			if err := store.ValidName(name); err != nil {
				return &ui.Problem{What: "Invalid secret name: " + err.Error()}
			}
			if envVar == "" || hosts == "" {
				return &ui.Problem{What: "A secret needs --env and --host", Fix: "regent secret set " + name + " --env API_KEY --host api.example.com"}
			}
			if ref == "" {
				if !interactive() {
					return &ui.Problem{What: "No value", Fix: "--ref op://..., keychain:..., file:... or env:..., or run it in a terminal"}
				}
				var v string
				if err := huh.NewForm(huh.NewGroup(huh.NewInput().Title("Value for " + name).
					Description("Kept in the macOS Keychain; environments see only a placeholder.").
					EchoMode(huh.EchoModePassword).Value(&v).Validate(nonEmpty))).
					WithOutput(os.Stderr).WithTheme(huhTheme()).Run(); err != nil {
					return cancelled(err)
				}
				if out, err := exec.Command("security", "add-generic-password", "-U", "-s", "regent-secret", "-a", name, "-w", strings.TrimSpace(v)).CombinedOutput(); err != nil {
					return &ui.Problem{What: "Couldn't save it in the Keychain", Why: string(out)}
				}
				ref = "keychain:regent-secret/" + name
			}
			cfg, err := store.LoadConfig()
			if err != nil {
				return err
			}
			s := store.Secret{Name: name, Env: envVar, Hosts: splitList(hosts), Ref: ref}
			replaced := false
			for i := range cfg.Secrets {
				if cfg.Secrets[i].Name == name {
					cfg.Secrets[i], replaced = s, true
				}
			}
			if !replaced {
				cfg.Secrets = append(cfg.Secrets, s)
			}
			if err := cfg.Save(); err != nil {
				return err
			}
			if err := syncPolicy(cfg); err != nil {
				return err
			}
			fmt.Printf("%s Secret %s: %s=%s for %s  %s\n", ui.Stdout.Paint(ui.Success, ui.Stdout.G(ui.GDone)), name, envVar,
				egress.Placeholder(name), strings.Join(s.Hosts, ","), ui.Stdout.Dim("(give it with create/reset --secret "+name+")"))
			return nil
		},
	}
	set.Flags().StringVar(&envVar, "env", "", "the environment variable it appears as, e.g. ANTHROPIC_API_KEY")
	set.Flags().StringVar(&hosts, "host", "", "hosts whose requests get it, separated by commas (*.domain allowed)")
	set.Flags().StringVar(&ref, "ref", "", "a reference instead of a value: op://..., keychain:SERVICE/ACCOUNT, file:PATH, env:NAME")
	ls := &cobra.Command{
		Use:   "ls",
		Short: "List secrets (names and hosts, never values)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := store.LoadConfig()
			if err != nil {
				return err
			}
			if len(cfg.Secrets) == 0 {
				fmt.Println("No secrets.")
				return nil
			}
			t := ui.Stdout
			var rows [][]string
			for _, s := range cfg.Secrets {
				rows = append(rows, []string{t.Bold(s.Name), s.Env, strings.Join(s.Hosts, ","), t.Dim(s.Ref)})
			}
			ui.Table(os.Stdout, t, []string{"NAME", "VARIABLE", "HOSTS", "VALUE FROM"}, rows)
			return nil
		},
	}
	rm := &cobra.Command{
		Use:   "rm NAME",
		Short: "Delete a secret (and its Keychain item, if regent made it)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := store.LoadConfig()
			if err != nil {
				return err
			}
			var keep []store.Secret
			for _, s := range cfg.Secrets {
				if s.Name == args[0] {
					if s.Ref == "keychain:regent-secret/"+s.Name {
						_ = exec.Command("security", "delete-generic-password", "-s", "regent-secret", "-a", s.Name).Run()
					}
					continue
				}
				keep = append(keep, s)
			}
			cfg.Secrets = keep
			if err := cfg.Save(); err != nil {
				return err
			}
			if err := syncPolicy(cfg); err != nil {
				return err
			}
			fmt.Printf("%s Secret %s deleted\n", ui.Stdout.Paint(ui.Success, ui.Stdout.G(ui.GDone)), args[0])
			return nil
		},
	}
	cmd.AddCommand(set, ls, rm)
	return cmd
}

func splitList(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// guardFlags are create's and reset's --egress, --allow and --secret.
type guardFlags struct {
	egress, allow, secrets string
}

func (g *guardFlags) add(cmd *cobra.Command) {
	f := cmd.Flags()
	f.StringVar(&g.egress, "egress", "", "guarded: outbound only through regent's proxy, to allowed hosts (see regent egress); open: direct")
	f.StringVar(&g.allow, "allow", "", "hosts a guarded environment may reach besides the defaults, separated by commas (*.domain, or * for all)")
	f.StringVar(&g.secrets, "secret", "", "secrets regent's proxy injects for it (regent secret ls), separated by commas")
}

// apply validates the flags; guarded reports whether the result is a guarded environment.
func (g *guardFlags) parse(cfg *store.Config) (guarded *bool, allow, secrets *[]string, err error) {
	switch g.egress {
	case "":
	case "guarded", "open":
		v := g.egress == "guarded"
		guarded = &v
	default:
		return nil, nil, nil, &ui.Problem{What: "Unknown --egress " + g.egress, Fix: "--egress guarded, or --egress open"}
	}
	if g.allow != "" || (guarded != nil && *guarded) {
		base := egress.DefaultAllow
		if len(cfg.Egress.Allow) > 0 {
			base = cfg.Egress.Allow
		}
		l := append(append([]string{}, base...), splitList(g.allow)...)
		allow = &l
	}
	if g.secrets != "" {
		l := splitList(g.secrets)
		for _, n := range l {
			found := false
			for _, s := range cfg.Secrets {
				found = found || s.Name == n
			}
			if !found {
				return nil, nil, nil, &ui.Problem{What: "No secret named " + n, Fix: "regent secret ls"}
			}
		}
		secrets = &l
	}
	return guarded, allow, secrets, nil
}
