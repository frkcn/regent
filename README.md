# regent

Disposable Linux and macOS environments on your Mac, for you and your coding agents.
Let agents install and run anything inside them, and keep your Mac clean.

- **Apple `container`:** each environment is a lightweight Linux VM (Debian), and boots in under a second.
- **For agents too:** `regent skill setup` teaches Claude Code, Codex, OpenCode and Pi to create
  environments, run commands in them, and see and control their screens (`regent screen`).
- **Rex and herdr, when you have them:** every environment is a [Rex](https://www.superlogical.com/rex)
  host and a saved [herdr](https://herdr.dev) machine. Neither is required: without them it's ssh.
- **Tailscale first:** Rex's built-in Tailscale (in the environment) makes it reachable from any of
  your devices. ssh is the backup on this Mac and the way Regent provisions the guest.
- **Isolated by default:** no host folders mounted, no ssh agent forwarded, one ssh key per environment.
- **Log in once:** environments can opt in to share agent logins and settings and the GitHub CLI login.
  Log in inside any one of them and the others are logged in too. The git identity is set once and every
  environment uses it.

> Status: early. Linux environments work. macOS VMs (Xcode) and k3s are planned; see [docs/PLAN.md](docs/PLAN.md).

## Requirements

- An Apple silicon Mac, with `brew install container` then `container system start`
- Optional: [Rex](https://www.superlogical.com/rex) (macOS environments need it: regent copies its server
  into them) and [herdr](https://herdr.dev)
- A Tailscale tailnet with MagicDNS and HTTPS certificates, Tailscale on the Mac, and either an
  OAuth client (recommended: one-time keys per environment, devices deleted on `rm`) or a reusable
  auth key, tagged `tag:regent`. Credentials are stored as references (1Password, Keychain, file)
  in `~/.config/regent/config.toml`; see `regent tailnet --help`. Or use `--no-tailscale`.

## Use

```sh
go build -o bin/regent ./cmd/regent

./bin/regent setup                         # first time: installs what's missing (Apple container, its kernel), asking first
./bin/regent setup macos                   # the same for macOS environments: Tart and the macOS image
./bin/regent completion install            # Tab completion (zsh, fish, carapace → nushell): names, snapshots, flags
./bin/regent prune                         # delete images no environment or snapshot uses (rm asks about its own)
./bin/regent doctor
./bin/regent create dev                    # first time: asks (in tabs) connection, agents, git identity, sharing; can remember them
                                           # --network tailnet|ssh --agents … --cpus 4 --memory 8G --mount ~/code/app[:ro]
./bin/regent config                        # show defaults; config set|unset network|agents|share|git|rex-app
./bin/regent share ls                      # shared logins: log in once inside any environment; share forget
./bin/regent tailnet setup                 # connect to your tailnet (create runs this when needed)
./bin/regent rex install                   # regent's commands in Rex's command palette (New, Open, Reset, Remove…)
./bin/regent create web --desktop          # with a Linux desktop (Xfce, Chromium); DISPLAY=:1 for agents and Playwright
./bin/regent desktop web                   # open that desktop in your browser (Screen Relay; through Rex, else ssh)
./bin/regent screen web screenshot s.png    # see and use its screen from scripts and agents: click, type, key
./bin/regent skill setup                   # teach agents (Claude Code, Codex, OpenCode, Pi) to use regent
./bin/regent ls
./bin/regent ssh dev                       # or: rex -S dev ls, or add the tailnet URL in Rex.app
./bin/regent stop dev && ./bin/regent start dev
./bin/regent idle dev 30m                   # stop it after 30 minutes unused; connecting (ssh, Rex) starts it again
./bin/regent reset dev                     # fresh system from the profile; home kept (--agents …, --wipe)
./bin/regent forward dev 3000              # the environment's port 3000 on http://localhost:3000 (--open)
./bin/regent rm dev                        # asks you to type the name; --yes for scripts, --keep-home
./bin/regent tailnet prune                 # delete leftover tag:regent devices
./bin/regent dashboard                     # (or dash) every environment, live: enter opens a shell, o its desktop
```

`-q` shows one live line instead of every step. `ls` and `doctor` take `--json` for scripts and agents.
Results go to stdout and progress to stderr. Output follows `NO_COLOR`, `TERM=dumb` and `REGENT_ASCII=1`.

Inside, you are `regent` with passwordless sudo. `/home/regent` is a persistent volume: files, agent
logins, shell history and the tailnet identity survive `reset`. Regent's tools live in `/opt/regent`
and come from the image; put your own in `~/.local/bin`. The image has git, gh, build tools, ripgrep, fd, jq,
tmux, sqlite3, Python 3 with [uv](https://docs.astral.sh/uv/), and one Node.js (the current LTS; `npm i -g` works
without sudo). Other languages and versions are up to each project: apt, `uv python install`, or a version manager
in `~/.local/bin` (`curl https://mise.run | sh`), which survives `reset`.

## Agents

`regent create` can install coding agents: Claude Code, Codex CLI, opencode, pi and Antigravity CLI (`agy`).
The first time, it shows a checklist (arrows to move, space to toggle, enter to confirm) with the agents it
finds on your Mac pre-selected, and can save your choice as the default.

```sh
./bin/regent agents ls                       # what's available, what's on this Mac, your default
./bin/regent agents default claude,codex     # or: detected, none
./bin/regent create dev --agents opencode    # override for one environment
```

Each selection is built into an image once (a few minutes) and reused, so the next `create` with the
same agents starts in seconds. Regent never copies agent logins or API keys from your Mac. Log in inside
the environment (`claude`, `codex login`, …).

Adding an agent takes one script in `profiles/linux/features/` and one entry in `profiles/features.go`.

## Development

```sh
make build      # bin/regent
make check      # gofmt, vet, staticcheck, go test -race, govulncheck: the gate before every commit
make e2e        # boots real VMs on this Mac (REGENT_E2E_TAILSCALE=1 adds tailnet tests)
REGENT_TRACE=1 ./bin/regent create dev && ./bin/regent trace   # where the time went
```

The website and docs are in [site/](site/) (Astro and Nimbus, local only): `make site`.

Architecture and decisions: [docs/adr](docs/adr). Code style: [docs/STYLE.md](docs/STYLE.md).

## License

Apache-2.0
