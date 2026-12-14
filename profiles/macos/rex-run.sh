#!/bin/bash
# Runs the Rex server for regent's LaunchAgent, which restarts it when it exits. Once the
# machine has joined the tailnet (regent writes the marker), Rex starts with its
# built-in Tailscale. Only the person who signed the node in can reach it (Rex's default).
[ -f /etc/regent/env ] && . /etc/regent/env
[ -f /etc/regent/share.sh ] && . /etc/regent/share.sh
export PATH="$HOME/.local/bin:/opt/regent/bin:/opt/regent/npm/bin:/usr/local/bin:/opt/homebrew/bin:/usr/bin:/bin:/usr/sbin:/sbin"
flags=()
if [ -f "$HOME/.config/regent/tailscale-enrolled" ]; then
  flags+=(--tailscale --tailscale-hostname "${REGENT_TS_HOSTNAME:-regent-$(hostname -s)}")
fi
cd "$HOME"
exec /usr/local/bin/rex server run "${flags[@]}"
