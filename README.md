<p align="center">
  <img src=".github/assets/logo.svg" width="96" height="96" alt="">
</p>

<h1 align="center">Regent</h1>

<p align="center">
  Disposable Linux and macOS machines on your Mac, for you and your coding agents.
</p>

<p align="center">
  <a href="https://regent.c4n.dev">Website</a> ·
  <a href="https://regent.c4n.dev/docs/">Docs</a> ·
  <a href="https://regent.c4n.dev/docs/getting-started/quick-start/">Quick start</a>
</p>

<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset=".github/assets/hero-dark.svg">
    <img src=".github/assets/hero-light.svg" width="720" alt="Three machines on a Mac: created, used by Claude, Codex and you, forked, and the copy deleted">
  </picture>
</p>

Each machine is a real VM with root, a desktop and its own network. Give one to an agent and throw it
away when the work is done. Or move your whole dev setup into one, and keep your Mac clean. No cloud,
no bill: nothing leaves your Mac.

## Get started

```sh
brew tap frkcn/tap
brew trust --formula frkcn/tap/regent   # Homebrew asks you to trust formulae outside its own
brew install frkcn/tap/regent           # or from source: make build (bin/regent)
regent create dev               # Debian with root, reachable over ssh
regent ssh dev
regent skill setup              # teach Claude Code, Codex, OpenCode and Pi to use regent
```

You need an Apple silicon Mac. `regent setup` installs Apple's `container`, and `regent setup macos`
adds Tart for macOS machines. [Rex](https://www.superlogical.com/rex) and herdr are optional.
`regent create` offers to do this the first time.

## What you get

- **Real machines.** Debian on Apple's `container`, and macOS with Xcode and the simulators on Tart
  (`regent create ios --profile xcode`). Root on both. An image builds once; every machine like it
  starts in seconds after that.
- **Built for agents.** One skill teaches Claude Code, Codex, OpenCode and Pi to make machines, run
  things in them, and see and click their screens (`regent screen`).
- **See the screen.** `--desktop` adds a Linux desktop, and `regent desktop NAME` opens it in your browser.
- **Undo anything.** `regent snapshot create` before the risky part, `regent fork` to try two ideas at once.
  `regent protect` keeps the machines you care about from being deleted, by you or an agent.
- **Only the hosts you allow.** `--egress guarded` keeps a machine's internet to an allowlist, and API
  keys out of its reach.
- **Ports just appear.** With `--ports auto`, a dev server started in a machine is at `localhost:PORT` on
  your Mac.
- **Sleeps when idle.** `regent idle dev 30m`. The next ssh, from you or an agent, wakes it.
- **One file per project.** A `regent.toml` describes the machine and the commands that set it up;
  `regent up` makes it.
- **Every machine, live.** `regent dashboard`: open a shell, start, stop, reset or delete from one screen.
- **Isolated by default.** No host folders mounted, no ssh agent forwarded, one ssh key per machine.
- **Log in once.** Machines can share agent logins and the GitHub CLI login (`--share`).

## Works with what you already use

It's ssh underneath, so any agent that can run a shell can use a machine. With
[Rex](https://www.superlogical.com/rex) or [herdr](https://herdr.dev) installed, every machine shows
up there too, and [Tailscale](https://tailscale.com) makes it reachable from your other devices.

## Docs

Everything else is at **[regent.c4n.dev/docs](https://regent.c4n.dev/docs/)**:
[Install](https://regent.c4n.dev/docs/getting-started/install/) ·
[Linux](https://regent.c4n.dev/docs/guides/linux/) ·
[macOS](https://regent.c4n.dev/docs/guides/macos/) ·
[Agents](https://regent.c4n.dev/docs/getting-started/agent-setup/) ·
[CLI reference](https://regent.c4n.dev/docs/reference/cli/) ·
[Troubleshooting](https://regent.c4n.dev/docs/reference/troubleshooting/)

## Development

```sh
make build      # bin/regent
make check      # gofmt, vet, staticcheck, go test -race, govulncheck: the gate before every commit
make e2e        # boots real VMs on this Mac (REGENT_E2E_TAILSCALE=1: sign in to Tailscale too)
make site       # the website and docs (site/), on http://localhost:4321
REGENT_TRACE=1 bin/regent create dev && bin/regent trace   # where the time went
```

## License

Apache-2.0
