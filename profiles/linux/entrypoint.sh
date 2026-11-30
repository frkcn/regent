#!/bin/sh
# regent guest entrypoint (runs as root under tini).
#  1. Installs the public key from REGENT_AUTHORIZED_KEY for the "regent" user.
#  2. Starts sshd. ssh is the backup connection and the provisioning channel.
#  3. Runs the Rex server as "regent" and restarts it if it exits. Once the node has been
#     enrolled (regent creates ~/.config/regent/tailscale-enrolled), the server starts
#     with Rex's built-in Tailscale.
set -eu

home=/home/regent
# The home is a persistent volume: empty and root-owned the first time. Seed it once.
if [ ! -e "$home/.regent-home" ]; then
  cp -a /etc/skel/. "$home/" 2>/dev/null || true
  touch "$home/.regent-home"
  chown -R regent:regent "$home"
fi
chown regent:regent "$home"
chmod 0755 "$home"

if [ -n "${REGENT_AUTHORIZED_KEY:-}" ]; then
  install -d -m 0700 -o regent -g regent "$home/.ssh"
  printf '%s\n' "$REGENT_AUTHORIZED_KEY" > "$home/.ssh/authorized_keys"
  chown regent:regent "$home/.ssh/authorized_keys"
  chmod 0600 "$home/.ssh/authorized_keys"
fi

ssh-keygen -A >/dev/null
/usr/sbin/sshd -e

rex_loop() {
  while :; do
    flags=""
    if [ -f "$home/.config/regent/tailscale-enrolled" ]; then
      # Keep the advertised tags identical to enrollment: a change in advertised tags makes
      # Tailscale force a re-login, which expires the node key.
      flags="--tailscale --tailscale-hostname ${REGENT_TS_HOSTNAME:-regent-$(hostname)} --tailscale-allow-tailnet-members"
      for tag in ${REGENT_TS_TAGS:-tag:regent}; do flags="$flags --tailscale-advertise-tag $tag"; done
    fi
    # shellcheck disable=SC2086
    runuser -l regent -c "exec /usr/local/bin/rex server run $flags" || true
    echo "regent: rex server exited; restarting in 2s" >&2
    sleep 2
  done
}

rex_loop &
# Keep PID 1's child alive as long as sshd runs; sshd is the backup path.
while pgrep -x sshd >/dev/null; do sleep 5; done
echo "regent: sshd exited" >&2
exit 1
