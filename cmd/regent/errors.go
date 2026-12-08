package main

import (
	"errors"
	"fmt"
	"strings"

	"github.com/frkcn/regent/internal/env"
	"github.com/frkcn/regent/internal/store"
	"github.com/frkcn/regent/internal/ui"
)

// explain turns domain errors into what failed, why, and the command that fixes it.
func explain(err error) error {
	var p *ui.Problem
	if errors.As(err, &p) {
		return p
	}
	var e *env.Error
	if !errors.As(err, &e) {
		return err
	}
	name, alias := e.Env, store.ContainerName(e.Env)
	switch e.Kind {
	case env.Invalid:
		return &ui.Problem{What: capitalize(errText(e.Err))}
	case env.NotFound:
		return &ui.Problem{What: "No environment named " + name, Fix: "regent ls"}
	case env.Exists:
		return &ui.Problem{What: fmt.Sprintf("Environment %s already exists", name), Fix: fmt.Sprintf("regent start %s, or regent rm %s", name, name)}
	case env.Unmanaged:
		return &ui.Problem{What: fmt.Sprintf("A container named %s exists, but regent doesn't know it", alias), Fix: "container delete --force " + alias}
	case env.BackendDown:
		return &ui.Problem{What: "Apple container services aren't running", Fix: "container system start"}
	case env.NeedsAuthKey:
		if e.Err != nil {
			return &ui.Problem{What: "Couldn't read the Tailscale auth key", Why: errText(e.Err), Fix: "unlock the password manager and try again, or check with: regent doctor"}
		}
		return noAuthKeyProblem()
	case env.Enroll:
		return &ui.Problem{
			What: "Tailscale enrollment failed",
			Why:  errText(e.Err) + "\nThe environment is running and reachable over ssh.",
			Fix:  fmt.Sprintf("check the key is valid, reusable and tagged %s, then: regent start %s", strings.Join(env.Tags, ","), name),
		}
	case env.NoHome:
		if s, err := store.Load(name); err == nil && s.Backend == "tart" {
			return &ui.Problem{What: fmt.Sprintf("Resetting %s would delete its home", name),
				Why: "A macOS environment keeps its home inside the machine, so a reset starts over. Copy out what you need first.",
				Fix: fmt.Sprintf("regent reset %s --wipe", name)}
		}
		return &ui.Problem{What: fmt.Sprintf("%s was made before persistent homes", name),
			Why: "Its home lives inside the machine, so a reset would delete it. Copy out what you need first.",
			Fix: fmt.Sprintf("regent reset %s --wipe   (it gets a persistent home from then on)", name)}
	case env.Project:
		var se *env.StepError
		if errors.As(e.Err, &se) {
			return stepProblem(name, se)
		}
	case env.Protected:
		return &ui.Problem{What: name + " is protected",
			Why: "A protected environment can't be removed, wiped or restored to a snapshot.",
			Fix: "if it really should go, a person runs: regent unprotect " + name}
	case env.Gone:
		// Not rm: that would delete the home a reset keeps (after a reset that failed half
		// way, the home is all there is).
		if s, err := store.Load(name); err == nil && s.HomeVolume != "" {
			return &ui.Problem{What: fmt.Sprintf("The machine for %s is gone", name),
				Why: "Its home is kept separately; a reset makes a new machine around it.",
				Fix: fmt.Sprintf("regent reset %s", name)}
		}
		return &ui.Problem{What: fmt.Sprintf("The machine for %s is gone", name),
			Why: "Its home lived inside the machine.",
			Fix: fmt.Sprintf("regent reset %s --wipe   (starts it again), or regent rm %s --yes", name, name)}
	}
	return &ui.Problem{What: capitalize(e.Op) + " " + name + " failed", Why: errText(e.Err)}
}

// stepProblem explains a project command that failed: the environment runs, so the fix
// is in regent.toml or in the environment itself.
func stepProblem(name string, se *env.StepError) *ui.Problem {
	what := fmt.Sprintf("The %s command %q failed in %s", se.Stage, firstLine(se.Command), name)
	fix := fmt.Sprintf("fix regent.toml, then regent reset %s (the home is kept)", name)
	if e, err := store.Load(name); err == nil && e.HomeVolume == "" {
		// macOS keeps the home inside the machine: only a reset that starts it over works.
		fix = fmt.Sprintf("fix regent.toml, then regent reset %s --wipe (this starts the home over too)", name)
	}
	switch se.Stage {
	case "ready":
		what = fmt.Sprintf("%s didn't pass its ready check %q", name, firstLine(se.Command))
	}
	return &ui.Problem{What: what,
		Why: se.Output + "\n\n" + name + " is running, so you can look inside: regent ssh " + name + "\nFull output: " + se.Log,
		Fix: fix}
}

func noAuthKeyProblem() *ui.Problem {
	return &ui.Problem{
		What: "No Tailscale auth key is configured",
		Why:  "Create a reusable auth key tagged tag:regent at https://login.tailscale.com/admin/settings/keys, then store it one of these ways.",
		Fix: "export REGENT_TS_AUTHKEY_REF='op://Vault/Item/field'   (1Password; set OP_ACCOUNT if you have several)\n" +
			"export REGENT_TS_AUTHKEY_FILE=/path/to/key\n" +
			"security add-generic-password -s regent -a tailscale-authkey -w   (macOS Keychain)\n" +
			"or pass --network ssh for an ssh-only environment",
	}
}

func errText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func capitalize(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}
