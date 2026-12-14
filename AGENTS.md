# AGENTS.md

Regent is a Go CLI that makes disposable Linux (Apple `container`) and macOS (Tart) machines on
an Apple silicon Mac, for people and coding agents. Each machine is reachable over ssh, and over
Tailscale through the Rex server that runs inside it. The website and docs live in `site/`
(published at https://regent.c4n.dev).

## Commands

```sh
make build      # bin/regent
make check      # gofmt, vet, staticcheck, go test -race, govulncheck: must pass before every commit
make e2e        # boots real VMs on this Mac; slow, run when touching env, vm or profiles
make site       # the site on http://localhost:4321 (see site/AGENT.md before editing it)
```

## Layout

- `cmd/regent`: cobra commands. Only reads flags, calls `internal/env` and prints. The only
  place that turns errors into what/why/fix text (`ui.Problem`).
- `internal/env`: the core. An environment's lifecycle (create, start, stop, rm, ls) over small
  interfaces; knows nothing about terminals or flags, reports through `progress.Reporter`.
- `internal/vm`: the backend interface, with `applecontainer` (Linux), `tart` (macOS) and `fake`.
- `internal/run`: the one place external processes start (`run.Runner`). No `exec.Command` elsewhere.
- `internal/guest`: work inside a running machine (Tailscale sign-in, Rex status) over the
  backend's exec, not ssh.
- `internal/image`: builds images from `profiles/` (Linux Containerfile and entrypoint, macOS
  scripts, agent add-ons in `profiles/linux/features/`).
- `internal/store`: per-environment metadata, keys and config (`~/.config/regent`).
- `internal/egress`, `secret`, `share`, `sshconf`: guarded egress proxy, references to its
  secrets, shared logins, ssh keys and Host entries.
- `internal/rexhost`, `rexlua`, `herdrhost`: listing machines in Rex and herdr.
- `internal/skill`: the guide agents get from `regent skill show` (`guide.md`). Update it when
  commands or flags change.
- `internal/tui`, `ui`, `progress`: the dashboard, theme and output, progress reporting.
- `e2e/`: real-VM tests (`-tags e2e`), names prefixed `e2e-`, cleaned up with `t.Cleanup`.

## Code style

Write Go the way the standard library is written. Clear beats clever.

- New dependencies need a reason. Current set: cobra, huh/bubbletea/lipgloss, BurntSushi/toml, x/term.
- Packages are named for what they provide; never `util`, `common`, `helpers`.
- Small interfaces, defined where they're used. Accept interfaces, return concrete types.
- No package-level mutable state. `context.Context` first in anything that blocks or runs a process.
- Return errors, wrap with `%w` and add what the caller didn't know. Error strings are lower case.
- Secrets travel on stdin, never in arguments or files.
- Results go to stdout; progress, prompts and diagnostics to stderr. Colours come from theme
  roles (`ui.Accent`, `ui.Success`, ...), never escape codes; every glyph has an ASCII fallback.
- User-facing copy: steps are verb phrases in sentence case; errors say what, why and how to fix.
- Doc comments on every exported identifier; comments explain why, not what.

## Tests

- Table-driven, standard `testing` only. Hand-written fakes, no mocking frameworks.
- Every bug fix starts with a failing test at the lowest layer that can show it.
- Failure paths count: each `env` step has a test where its dependency fails.
- Golden files in `testdata/` come from real runs; refresh with `go test ./... -update`.

## Releasing

Push a tag: `git tag v0.1.0 && git push origin v0.1.0`. `.github/workflows/release.yml` runs
`make check`, builds the Apple silicon binary with that version, publishes the GitHub release
and writes `Formula/regent.rb` in frkcn/homebrew-tap from `.github/homebrew/regent.rb`. A tag
with a hyphen (`v0.2.0-rc.1`) is a pre-release and leaves the tap alone. Saved paths to the
binary go through `selfPath`, which keeps Homebrew's `opt` link so `brew upgrade` doesn't
break them.

## Working here

- Run `make check` before committing, and commit each finished change.
- When behaviour or flags change, update the docs in `site/src/content/docs/docs/`, the agent
  guide (`internal/skill/guide.md`) and the README if it mentions them.
- `docs/` (ADRs, plan) is local only and ignored by git.
