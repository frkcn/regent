#!/bin/bash
# Runs the Rex server for regent's LaunchAgent, which restarts it when it exits. Once the
# machine has joined the tailnet (regent writes the marker), Rex starts with its
# built-in Tailscale, with the same tags as at enrollment.
[ -f /etc/regent/env ] && . /etc/regent/env
[ -f /etc/regent/share.sh ] && . /etc/regent/share.sh
export PATH="$HOME/.local/bin:/opt/regent/bin:/opt/regent/mise/shims:/usr/local/bin:/opt/homebrew/bin:/usr/bin:/bin:/usr/sbin:/sbin"
export MISE_DATA_DIR=/opt/regent/mise MISE_CACHE_DIR=/opt/regent/mise/cache MISE_GLOBAL_CONFIG_FILE=/opt/regent/mise/config.toml
flags=()
if [ -f "$HOME/.config/regent/tailscale-enrolled" ]; then
  flags+=(--tailscale --tailscale-hostname "${REGENT_TS_HOSTNAME:-regent-$(hostname -s)}" --tailscale-allow-tailnet-members)
  for t in ${REGENT_TS_TAGS:-tag:regent}; do flags+=(--tailscale-advertise-tag "$t"); done
fi
cd "$HOME"
exec /usr/local/bin/rex server run "${flags[@]}"
