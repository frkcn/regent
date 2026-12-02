package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"

	"github.com/charmbracelet/huh"
	"github.com/spf13/cobra"

	"github.com/frkcn/regent/internal/env"
	"github.com/frkcn/regent/internal/store"
	"github.com/frkcn/regent/internal/tailnet"
	"github.com/frkcn/regent/internal/ui"
)

// setupInput is what tailnet setup saves: secret references, never secrets.
type setupInput struct {
	method       string // "oauth" or "authkey"
	clientID     string // a reference or the plain client ID (not secret)
	clientSecret string // reference
	authKey      string // reference
	opAccount    string
}

func (a *app) tailnetSetupCmd() *cobra.Command {
	var in setupInput
	cmd := &cobra.Command{
		Use:   "setup",
		Short: "Connect regent to your tailnet: choose and check the credentials",
		Long: "Connect regent to your tailnet. Without flags it asks, step by step. Regent stores\n" +
			"references (op://..., keychain:SERVICE/ACCOUNT, file:PATH, env:NAME) in\n" +
			store.ConfigPath() + ", never the secrets themselves.\n\n" +
			"Before you start, in https://login.tailscale.com/admin:\n" +
			"  1. Access controls: add tag:regent to tagOwners and allow only you to reach it.\n" +
			"  2. Settings > OAuth clients: generate a client with Devices: Core (write) and\n" +
			"     Keys: Auth Keys (write), both for tag:regent, plus Policy File (read) so\n" +
			"     regent doctor can check the access rules. (Or create a reusable\n" +
			"     auth key tagged tag:regent, if you don't want regent to delete devices.)",
		Example: "  regent tailnet setup\n" +
			"  regent tailnet setup --oauth-client-id 'op://Personal/Tailscale Regent/Client ID' \\\n" +
			"                       --oauth-client-secret 'op://Personal/Tailscale Regent/Client secret'\n" +
			"  regent tailnet setup --auth-key keychain:regent/tailscale-authkey",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			for flag, v := range map[string]string{"--oauth-client-secret": in.clientSecret, "--auth-key": in.authKey} {
				if v != "" {
					if err := refFlag(flag, v); err != nil {
						return err
					}
				}
			}
			switch {
			case in.clientID != "" || in.clientSecret != "":
				if in.clientID == "" || in.clientSecret == "" {
					return &ui.Problem{What: "An OAuth client needs both --oauth-client-id and --oauth-client-secret"}
				}
				in.method = "oauth"
			case in.authKey != "":
				in.method = "authkey"
			case interactive():
				if err := askSetup(ctx, &in); err != nil {
					return err
				}
			default:
				return &ui.Problem{What: "Nothing to set up", Fix: "run regent tailnet setup in a terminal, or pass --oauth-client-id and --oauth-client-secret (or --auth-key)"}
			}
			if err := checkSetup(ctx, in); err != nil {
				return err
			}
			return saveSetup(in, false)
		},
	}
	f := cmd.Flags()
	f.StringVar(&in.clientID, "oauth-client-id", "", "OAuth client ID, or a reference to it")
	f.StringVar(&in.clientSecret, "oauth-client-secret", "", "reference to the OAuth client secret (op://..., keychain:..., file:..., env:...)")
	f.StringVar(&in.authKey, "auth-key", "", "reference to a reusable tag:regent auth key, instead of an OAuth client")
	f.StringVar(&in.opAccount, "op-account", "", "1Password account for op:// references, e.g. my.1password.com")
	return cmd
}

func askSetup(ctx context.Context, in *setupInput) error {
	where := "1password"
	if err := runForm(ctx, huh.NewForm(huh.NewGroup(setupFields(in, &where)...))); err != nil {
		return cancelled(err)
	}
	return finishSetup(ctx, in, where)
}

// setupFields are the first setup questions: the method and where the credentials are.
func setupFields(in *setupInput, where *string) []huh.Field {
	if in.method == "" {
		in.method = "oauth"
	}
	return []huh.Field{
		huh.NewSelect[string]().
			Title("How should regent join environments to your tailnet?").
			Description("Asked once; regent isn't connected to a tailnet yet.").
			Options(
				huh.NewOption("OAuth client (recommended): a one-time key per environment, devices deleted on rm", "oauth"),
				huh.NewOption("Reusable auth key: simpler, but removed environments leave devices behind", "authkey"),
			).Value(&in.method),
		huh.NewSelect[string]().
			Title("Where are the credentials?").
			Options(
				huh.NewOption("1Password: pick the item and fields", "1password"),
				huh.NewOption("Paste them now: saved in the macOS Keychain", "paste"),
				huh.NewOption("I'll type references (op://, keychain:, file:, env:)", "refs"),
			).Value(where),
	}
}

// finishSetup asks the rest, which depends on where the credentials are.
func finishSetup(ctx context.Context, in *setupInput, where string) error {
	switch where {
	case "1password":
		return ask1Password(ctx, in)
	case "paste":
		return askPaste(ctx, in)
	}
	return askRefs(ctx, in)
}

func ask1Password(ctx context.Context, in *setupInput) error {
	items, err := tailnet.OPItems(ctx, "")
	if err != nil || len(items) == 0 {
		return &ui.Problem{What: "Couldn't list 1Password items", Why: errText(err),
			Fix: "turn on 1Password > Settings > Developer > Integrate with 1Password CLI, then run regent tailnet setup again"}
	}
	// Items that mention Tailscale first.
	sort.SliceStable(items, func(i, j int) bool {
		ti := strings.Contains(strings.ToLower(items[i].Title), "tailscale")
		tj := strings.Contains(strings.ToLower(items[j].Title), "tailscale")
		return ti && !tj
	})
	var opts []huh.Option[int]
	for i, it := range items {
		opts = append(opts, huh.NewOption(fmt.Sprintf("%s  (%s · %s)", it.Title, it.Vault, it.Account), i))
	}
	var pick int
	if err := runForm(ctx, huh.NewForm(huh.NewGroup(huh.NewSelect[int]().Title("Which 1Password item?").
		Description("/ to filter").Options(opts...).Height(12).Value(&pick)))); err != nil {
		return cancelled(err)
	}
	it := items[pick]
	fields, err := tailnet.OPFields(ctx, it)
	if err != nil || len(fields) == 0 {
		return &ui.Problem{What: "Couldn't read the fields of " + it.Title, Why: errText(err)}
	}
	fieldOpts := func() []huh.Option[string] {
		var o []huh.Option[string]
		for _, f := range fields {
			o = append(o, huh.NewOption(fmt.Sprintf("%s  (%s)", f[0], f[1]), f[0]))
		}
		return o
	}
	ref := func(field string) string { return "op://" + it.Vault + "/" + it.Title + "/" + field }
	in.opAccount = it.Account
	// Pre-select the likely fields: an ID that isn't a key, a client secret, an auth key.
	var a, b string
	for _, f := range fields {
		label, hint := strings.ToLower(f[0]), f[1]
		switch {
		case in.method == "oauth" && a == "" && strings.Contains(label, "id") && !strings.HasPrefix(hint, "tskey-"):
			a = f[0]
		case in.method == "oauth" && strings.HasPrefix(hint, "tskey-client-") && (b == "" || strings.Contains(label, "secret")):
			b = f[0]
		case in.method == "authkey" && a == "" && strings.HasPrefix(hint, "tskey-auth-"):
			a = f[0]
		}
	}
	var group *huh.Group
	if in.method == "oauth" {
		group = huh.NewGroup(
			huh.NewSelect[string]().Title("Field with the OAuth client ID").Options(fieldOpts()...).Value(&a),
			huh.NewSelect[string]().Title("Field with the OAuth client secret").Description("starts with tskey-client-").Options(fieldOpts()...).Value(&b),
		)
	} else {
		group = huh.NewGroup(huh.NewSelect[string]().Title("Field with the auth key").Description("starts with tskey-auth-").Options(fieldOpts()...).Value(&a))
	}
	if err := runForm(ctx, huh.NewForm(group)); err != nil {
		return cancelled(err)
	}
	if in.method == "oauth" {
		in.clientID, in.clientSecret = ref(a), ref(b)
	} else {
		in.authKey = ref(a)
	}
	return nil
}

func askPaste(ctx context.Context, in *setupInput) error {
	var id, secret string
	var group *huh.Group
	if in.method == "oauth" {
		group = huh.NewGroup(
			huh.NewInput().Title("OAuth client ID").Value(&id).Validate(nonEmpty),
			huh.NewInput().Title("OAuth client secret").Description("tskey-client-…; stored in the macOS Keychain, never in a file").
				EchoMode(huh.EchoModePassword).Value(&secret).Validate(prefix("tskey-client-")),
		)
	} else {
		group = huh.NewGroup(huh.NewInput().Title("Auth key").Description("tskey-auth-…; stored in the macOS Keychain").
			EchoMode(huh.EchoModePassword).Value(&secret).Validate(prefix("tskey-auth-")))
	}
	if err := runForm(ctx, huh.NewForm(group)); err != nil {
		return cancelled(err)
	}
	account := "tailscale-authkey"
	if in.method == "oauth" {
		account = "tailscale-oauth-secret"
	}
	ref, err := tailnet.SaveKeychain(ctx, "regent", account, []byte(secret))
	if err != nil {
		return &ui.Problem{What: "Couldn't save to the Keychain", Why: err.Error()}
	}
	if in.method == "oauth" {
		in.clientID, in.clientSecret = strings.TrimSpace(id), ref // a client ID isn't secret
	} else {
		in.authKey = ref
	}
	return nil
}

func askRefs(ctx context.Context, in *setupInput) error {
	var group *huh.Group
	if in.method == "oauth" {
		group = huh.NewGroup(
			huh.NewInput().Title("OAuth client ID (or a reference)").Placeholder("op://Vault/Item/Client ID").Value(&in.clientID).Validate(nonEmpty),
			huh.NewInput().Title("Reference to the OAuth client secret").Placeholder("op://Vault/Item/Client secret").Value(&in.clientSecret).Validate(isRef),
		)
	} else {
		group = huh.NewGroup(huh.NewInput().Title("Reference to the auth key").Placeholder("keychain:regent/tailscale-authkey").Value(&in.authKey).Validate(isRef))
	}
	if err := runForm(ctx, huh.NewForm(group)); err != nil {
		return cancelled(err)
	}
	return nil
}

// checkSetup proves the credentials work before anything is saved.
func checkSetup(ctx context.Context, in setupInput) error {
	if in.opAccount != "" {
		tailnet.OPAccount = in.opAccount
	}
	p, rep := (&app{}).progress()
	defer p.Stop()
	if in.method == "oauth" {
		st := rep.Step("Check the OAuth client")
		st.Start()
		st.Detail("reading the credentials; approve in your password manager if asked")
		api := &tailnet.API{Credentials: tailnet.RefCredentials(in.clientID, in.clientSecret)}
		n, err := api.Check(ctx, env.Tags[0])
		if err != nil {
			st.Fail("")
			p.Stop()
			if strings.Contains(err.Error(), "oauth token") {
				return &ui.Problem{What: "Tailscale didn't accept the OAuth client ID and secret", Why: err.Error(),
					Fix: "check you picked the right fields, or generate a new client at https://login.tailscale.com/admin/settings/oauth"}
			}
			return &ui.Problem{What: "The OAuth client is missing a permission", Why: err.Error(),
				Fix: "give the client Devices: Core (write) and Keys: Auth Keys (write) for tag:regent,\nand make sure tag:regent is in your access policy's tagOwners"}
		}
		st.Done(fmt.Sprintf("can list devices and create keys; %d tag:regent device(s) now", n))
		return nil
	}
	st := rep.Step("Check the auth key")
	st.Start()
	b, err := tailnet.ReadSecret(ctx, in.authKey)
	if err != nil {
		st.Fail("")
		p.Stop()
		return &ui.Problem{What: "Couldn't read the auth key", Why: err.Error()}
	}
	if !strings.HasPrefix(string(b), "tskey-auth-") {
		st.Fail("")
		p.Stop()
		return &ui.Problem{What: "That isn't a Tailscale auth key", Why: "Auth keys start with tskey-auth-."}
	}
	st.Done("readable")
	return nil
}

// saveSetup writes the references; inline is true when it runs inside regent create.
func saveSetup(in setupInput, inline bool) error {
	cfg, err := store.LoadConfig()
	if err != nil {
		return err
	}
	ts := &cfg.Tailscale
	if in.method == "oauth" {
		ts.OAuthClientID, ts.OAuthClientSecret = in.clientID, in.clientSecret
	} else {
		// An auth key replaces a configured OAuth client, which would otherwise win.
		ts.AuthKey, ts.OAuthClientID, ts.OAuthClientSecret = in.authKey, "", ""
	}
	if in.opAccount != "" {
		ts.OPAccount = in.opAccount
	}
	if err := cfg.Save(); err != nil {
		return err
	}
	t := ui.Stdout
	fmt.Printf("\n%s  saved in %s\n", t.Paint(ui.Success, t.Bold("Connected")), store.ConfigPath())
	if in.method == "oauth" {
		fmt.Printf("  %s  %s\n  %s  %s\n", t.Dim("client ID    "), in.clientID, t.Dim("client secret"), in.clientSecret)
	} else {
		fmt.Printf("  %s  %s\n", t.Dim("auth key"), in.authKey)
	}
	if !inline {
		fmt.Printf("\nNext: %s\n", t.Paint(ui.Accent, "regent create NAME"))
	}
	return nil
}

// runForm shows f on stderr in regent's theme until it's answered or ctx ends. ctx ends
// when regent is stopped or its terminal closes (SIGTERM, SIGHUP; see main). Without it the
// form waits for keys that never come and regent stays behind with no terminal; and a form
// that ended for a signal must not count as answered, or create would save and act on
// whatever was on screen.
func runForm(ctx context.Context, f *huh.Form) error {
	err := f.WithOutput(os.Stderr).WithTheme(huhTheme()).RunWithContext(ctx)
	if ctx.Err() != nil {
		return &ui.Problem{What: "Cancelled"}
	}
	return err
}

func cancelled(err error) error {
	if errors.Is(err, huh.ErrUserAborted) {
		return &ui.Problem{What: "Cancelled"}
	}
	return err
}

func nonEmpty(s string) error {
	if strings.TrimSpace(s) == "" {
		return errors.New("required")
	}
	return nil
}

func prefix(p string) func(string) error {
	return func(s string) error {
		if !strings.HasPrefix(strings.TrimSpace(s), p) {
			return fmt.Errorf("should start with %s", p)
		}
		return nil
	}
}

func isRef(s string) error {
	if !tailnet.IsRef(strings.TrimSpace(s)) {
		return errors.New("use op://..., keychain:SERVICE/ACCOUNT, file:PATH or env:NAME")
	}
	return nil
}
