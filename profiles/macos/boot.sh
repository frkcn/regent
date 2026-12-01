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
    [ -n "$kv" ] && printf 'export %s="%s"\n' "${kv%%=*}" "${kv#*=}"
  done
} | sudo tee /etc/regent/share.sh >/dev/null
printf '%s\n' "${REGENT_SHARE_LINKS:-}" | tr ';' '\n' | while IFS= read -r link; do
  [ -n "$link" ] || continue
  path="$HOME/${link%%=*}" target="${link#*=}"
  mkdir -p "$target" "$(dirname "$path")"
  if [ -e "$path" ] && [ ! -L "$path" ]; then mv "$path" "$path.local-$(date +%Y%m%d%H%M%S)"; fi
  ln -sfn "$target" "$path"
done

# Screen Sharing for regent desktop: a VNC-only password (the environment's, from regent),
# reachable only through Rex's forward (pf, set up at provisioning).
if [ -n "${REGENT_VNC_PASSWORD:-}" ]; then
  # The legacy VNC password file: the password XORed with Apple's fixed key, as hex.
  key=1734516E8BA8C5E2FF1C39567390ADCA
  hex=$(printf '%s' "$REGENT_VNC_PASSWORD" | xxd -p | tr -d '\n')
  enc=""
  for i in 0 1 2 3 4 5 6 7 8 9 10 11 12 13 14 15; do
    p=$(( 16#${hex:$((i*2)):2} + 0 )) 2>/dev/null || p=0
    [ -z "${hex:$((i*2)):2}" ] && p=0
    k=$(( 16#${key:$((i*2)):2} ))
    enc+=$(printf '%02X' $(( p ^ k )))
  done
  printf '%s' "$enc" | sudo tee /Library/Preferences/com.apple.VNCSettings.txt >/dev/null
  sudo chmod 600 /Library/Preferences/com.apple.VNCSettings.txt
  sudo defaults write /Library/Preferences/com.apple.RemoteManagement VNCLegacyConnectionsEnabled -bool true
  sudo pfctl -E -f /etc/pf.conf >/dev/null 2>&1 || true
  sudo launchctl kickstart -k system/com.apple.screensharing 2>/dev/null || true
fi

# Restart Rex with these settings (its LaunchAgent starts it again).
pkill -f "rex server run" 2>/dev/null || true
echo "booted"
