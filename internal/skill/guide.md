# regent

regent makes disposable machines on this Mac: Linux (Debian, on Apple container) and macOS
(Tart; with Xcode and the simulators if you want). Each one is a full machine you reach over
ssh: install anything, run builds, tests, servers and browsers, open its desktop. Use one
when the work needs a clean or isolated machine, a different OS, root, or a screen.

The installed binary is the authority: `regent --help` and `regent COMMAND --help`.

## Rules

- Never run `regent dashboard`: it's a full-screen TUI for people. Never run a command that
  asks a question: pass every choice as a flag (below). Without a terminal regent
  doesn't ask; a missing choice fails with the flag to add.
- regent must run outside any command sandbox: it starts VMs (Apple container, Tart),
  writes its state and ssh config, and connects to the VM network. If your shell commands
  run sandboxed (Codex does by default), ask to run regent, ssh and scp without it.
- Read state from `regent ls --json`; don't guess names, states or addresses.
- Delete what you create when the task is done (`regent rm NAME --yes`), unless the user
  wants to keep it. Never delete an environment you didn't create unless asked.
- A protected environment (`"protected": true` in `ls --json`) refuses `rm`, `reset --wipe` and
  `snapshot restore`. That's the user's choice: don't work around it, and don't ask to unprotect
  it unless the user wants it gone. `regent unprotect` is for the user to run (it asks them).
- Long commands (create, reset) print progress on stderr; add `-q` for one line. The first
  create with a new combination of profile, agents and desktop builds an image: give it a
  10-minute timeout. Later ones take seconds.
- If regent says something it needs is missing (Apple container, Tart, a macOS image), run
  the `regent setup ... --yes` it names: it installs without asking (Homebrew is needed).
- If something else fails, read the error and run `regent doctor`; tell the user what it says
  rather than working around regent (its ssh entry is what wakes stopped environments).

## See what exists

```bash
regent ls --json      # name, state (running/stopped), profile, ip, agents, tailnet_url, cpus, memory, desktop, protected, auto_ports, ports
```

## Create

```bash
regent create NAME --profile linux --agents none --network ssh --share none --idle-stop off -q
```

- `--profile`: `linux` (default; about a minute, seconds once its image is built), `macos`,
  or `xcode` (macOS with Xcode and the simulators; the first one downloads tens of GB).
- `--desktop` (Linux): adds a desktop (Xfce, Chromium) you can see and control (Screen, below).
  macOS always has one.
- `--agents`: coding agents to install inside (`claude-code`, `codex`, ... see `regent agents ls`), or `none`.
- `--share`: the user's logins and settings to share with it (`regent share ls`), or `none`.
- `--network ssh` (this Mac only) or `tailnet` (also from the user's other devices). `tailnet`
  needs the user to sign in to Tailscale: without a terminal, create makes the environment, then
  fails with a sign-in link. Don't create it again: it runs, and ssh works. Give the user the
  link, and once they signed in run `regent start NAME`.
- `--ports auto` (Linux): servers in it show up at http://localhost:PORT on this Mac by themselves.
- `--protect`: `rm`, `reset --wipe` and `snapshot restore` refuse it.
- `--cpus 4 --memory 8G`, `--egress guarded` (internet only through regent's allowlist proxy),
  `--mount ~/code/app:/home/regent/app` (share a host folder; add `:ro` for read-only).

NAME: lowercase letters, digits and dashes. The ssh host is `regent-NAME`.

When the project has a `regent.toml`, use it instead of flags: `regent up` (in the repo; or
`regent up NAME`) creates or starts its environment, runs its `provision` commands (create,
reset), its `boot` commands (every start) and waits for its `ready` check. If one fails, the
environment stays up: read the error, look inside with `regent ssh`, fix `regent.toml`, then
`regent reset NAME`. `regent create NAME --file PATH` works too; flags win over the file.
An environment from a project file gets no shared logins, ssh only and no forwarded ports
unless the user asks: then pass `--share`, `--network tailnet` or `--ports auto` to `regent up`.

## Run commands and move files

```bash
ssh regent-NAME 'cd ~/app && make test'        # or: regent ssh NAME -- COMMAND
scp ./file regent-NAME:~/                       # rsync -az -e ssh ./dir/ regent-NAME:~/dir/
ssh regent-NAME 'sudo apt-get install -y jq'    # Linux: user regent, passwordless sudo
regent ssh NAME --detach -- 'cd ~/app && npm run dev'   # in the background: prints the pid
```

For servers and watchers use `--detach`, not `&` over ssh (that keeps ssh waiting). It runs
the command in a login shell and its own process group, with its output in
~/.local/state/regent/background/ in the environment; stop it with
`regent ssh NAME -- kill -- -PID`.

The user is `regent` on Linux (home /home/regent, kept by `regent reset`) and `admin` on
macOS; both have passwordless sudo. Non-interactive ssh commands don't read login files:
for tools installed by regent (node, npm globals, screen-relay) use `bash -lc '...'`.

## Ports

If `regent ls --json` shows `"auto_ports": true`, servers you start in the environment are
already at http://localhost:PORT on this Mac within a few seconds; its `ports` lists them.
Otherwise forward by hand, or turn it on with `regent ports NAME auto` (Linux).

```bash
regent forward NAME 3000            # http://localhost:3000 on this Mac until stopped; run it in the background
regent forward NAME 5432:15432      # the environment's 5432 on this Mac's 15432
```

## Screen (desktop environments, macOS)

```bash
regent open NAME 3000                      # http://localhost:3000 in its own browser (or any http(s) URL)
regent screen NAME run -- chromium https://example.com   # start an app on its desktop
regent screen NAME screenshot shot.png     # a PNG of its screen, saved on this Mac; then look at it
regent screen NAME click 0.5 0.25          # coordinates are fractions of the screen, 0 to 1
regent screen NAME type 'hello'
regent screen NAME key ctrl+l
regent screen NAME status
```

`regent screen` runs Screen Relay's commands in the environment; `regent screen NAME help` lists
them, and `ssh regent-NAME "bash -lc 'screen-relay skills get core'"` is its full guide
(see, then act, then look again). Pages take a few seconds to load: wait, take a screenshot,
look at it before acting. On Linux, Chromium is the desktop's one browser (whoever opens it,
the user sees the same window). To show the desktop to the user: `regent desktop NAME`
(opens it in their browser).

## Lifecycle

```bash
regent stop NAME / regent start NAME
regent reset NAME                 # fresh system from the image; Linux keeps the home
regent reset NAME --refresh       # same, from a newly built image: latest packages and agents
# ls --json marks environments an older regent built with "outdated": true
regent reset NAME --wipe --yes    # also a fresh home (macOS always needs this: its home is
                                  # inside the machine)
regent snapshot create NAME LABEL # also: snapshot ls NAME, snapshot restore NAME LABEL --yes
regent fork NAME NEW              # a copy of NAME as it is now; --from LABEL: as in a snapshot
regent protect NAME               # rm, reset --wipe and snapshot restore refuse it from now on
regent rm NAME --yes --keep-image # deletes the machine and its home; keeping the image makes
                                  # the next create of the same kind take seconds (regent prune
                                  # deletes images nothing uses)
regent doctor                     # what's installed and what's missing
```

## Where environments also show

When Rex is installed each environment is a Rex host (`rex -S NAME ...`); when herdr is
installed it's a saved herdr machine. Both are for the user to watch and take over; use
them only when the user asks.
