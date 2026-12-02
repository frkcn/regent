#!/bin/bash
# regent's boot script for macOS environments: run (as the auto-login user) each time the
# machine starts, with the environment's settings in its environment, like the Linux
# entrypoint: REGENT_AUTHORIZED_KEY, REGENT_TS_HOSTNAME, REGENT_TS_TAGS,
# REGENT_SHARE_ENV and REGENT_SHARE_LINKS.
set -euo pipefail

# A fork is a copy of another environment's machine: it gets its own tailnet identity.
if [ -n "${REGENT_NODE_ID:-}" ]; then
  idf="$HOME/.config/regent/node-id"
  if [ -f "$idf" ] && [ "$(cat "$idf")" != "$REGENT_NODE_ID" ]; then
    rm -rf "$HOME/.local/share/tailscale" "$HOME/.config/regent/tailscale-enrolled" "$HOME/Library/Application Support/rex/tailscale"
  fi
  mkdir -p "$HOME/.config/regent"
  printf '%s' "$REGENT_NODE_ID" > "$idf"
fi

if [ -n "${REGENT_AUTHORIZED_KEY:-}" ]; then
  install -d -m 0700 "$HOME/.ssh"
  printf '%s\n' "$REGENT_AUTHORIZED_KEY" > "$HOME/.ssh/authorized_keys"
  chmod 0600 "$HOME/.ssh/authorized_keys"
fi

# The tailnet name and tags, for the Rex launcher.
printf 'REGENT_TS_HOSTNAME=%q\nREGENT_TS_TAGS=%q\n' "${REGENT_TS_HOSTNAME:-}" "${REGENT_TS_TAGS:-tag:regent}" |
  sudo tee /etc/regent/env >/dev/null

# Shared items: tart mounts them in /Volumes/My Shared Files/<item>.
{
  printf '%s\n' "${REGENT_SHARE_ENV:-}" | tr ';' '\n' | while IFS= read -r kv; do
    if [ -n "$kv" ]; then printf 'export %s="%s"\n' "${kv%%=*}" "${kv#*=}"; fi
  done
} | sudo tee /etc/regent/share.sh >/dev/null
printf '%s\n' "${REGENT_SHARE_LINKS:-}" | tr ';' '\n' | while IFS= read -r link; do
  [ -n "$link" ] || continue
  path="$HOME/${link%%=*}" target="${link#*=}"
  mkdir -p "$target" "$(dirname "$path")"
  if [ -e "$path" ] && [ ! -L "$path" ]; then mv "$path" "$path.local-$(date +%Y%m%d%H%M%S)"; fi
  ln -sfn "$target" "$path"
done

# The desktop's access token (regent desktop puts it in the viewer link), then restart
# Screen Relay so it reads it.
if [ -n "${REGENT_DESKTOP_TOKEN:-}" ]; then
  install -d -m 0700 "$HOME/.local/state/screen-relay/regent"
  (umask 077; printf '%s\n' "$REGENT_DESKTOP_TOKEN" > "$HOME/.local/state/screen-relay/regent/token")
  launchctl kickstart -k "gui/$(id -u)/dev.regent.screen-relay" 2>/dev/null || true
fi

# Restart Rex with these settings (its LaunchAgent starts it again).
pkill -f "rex server run" 2>/dev/null || true
echo "booted"
