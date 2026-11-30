# regent

Disposable Linux environments on your Mac, each one a [Rex](https://www.superlogical.com/rex) host.
Let agents install and run anything inside them, and keep your Mac clean.

- **Apple `container`:** each environment is a lightweight Linux VM (Debian), and boots in under a second.
- **Rex built in:** Regent registers every environment as a Rex host.
- **Tailscale first:** Rex's built-in Tailscale makes the environment reachable from any of your devices.
  ssh is the backup on this Mac and the way Regent provisions the guest.
- **Isolated by default:** no host folders mounted, no ssh agent or credentials forwarded, one ssh key per environment.

> Status: early. Linux environments work. macOS VMs (Xcode) and k3s are planned; see [docs/PLAN.md](docs/PLAN.md).

## Requirements

- An Apple silicon Mac, with `brew install container` then `container system start`
- [Rex](https://www.superlogical.com/rex)
- A Tailscale tailnet with MagicDNS and HTTPS certificates, Tailscale on the Mac, and a reusable auth key
  tagged `tag:regent` (see [Tailscale setup](docs/PLAN.md#tailscale-default---no-tailscale-or-tailscale--false-in-config-to-skip)).
  Or use `--no-tailscale`.

## Use

```sh
go build -o bin/regent ./cmd/regent

export REGENT_TS_AUTHKEY_REF='op://Vault/Item/field'   # or REGENT_TS_AUTHKEY_FILE, or the Keychain
./bin/regent doctor
./bin/regent create dev                    # --cpus 4 --memory 8G --mount ~/code/app[:ro] --no-tailscale
./bin/regent ls
./bin/regent ssh dev                       # or: rex -S dev ls, or add the tailnet URL in Rex.app
./bin/regent stop dev && ./bin/regent start dev
./bin/regent rm dev
```

Inside, you are `regent` with passwordless sudo.

## License

Apache-2.0
