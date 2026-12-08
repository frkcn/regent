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
  # Only what was just copied, not chown -R: a host folder mounted inside the home
  # (--mount, perhaps read-only) isn't the volume's to own, and one over a skel file
  # (a read-only .config) can't be changed: neither may stop the boot.
  (cd /etc/skel && find . -mindepth 1) | while IFS= read -r f; do chown -h regent:regent "$home/${f#./}" 2>/dev/null || true; done
  chown regent:regent "$home/.regent-home"
fi
chown regent:regent "$home"
chmod 0755 "$home"

if [ -n "${REGENT_AUTHORIZED_KEY:-}" ]; then
  install -d -m 0700 -o regent -g regent "$home/.ssh"
  printf '%s\n' "$REGENT_AUTHORIZED_KEY" > "$home/.ssh/authorized_keys"
  chown regent:regent "$home/.ssh/authorized_keys"
  chmod 0600 "$home/.ssh/authorized_keys"
fi

# Shared items (regent share): settings and logins mounted from the Mac at
# /regent-shared/<item>. Point the tools at them for every login shell (profile.d) and
# every ssh session, including a plain `ssh host cmd` (PAM reads /etc/environment), and
# link the directories of tools that have no setting for it. A local copy is moved aside,
# not lost. The /etc/environment block is rewritten on each start, so a changed selection
# replaces the old one.
: > /etc/profile.d/regent-share.sh
sed -i '/^# regent-share begin$/,/^# regent-share end$/d' /etc/environment
if [ -n "${REGENT_SHARE_ENV:-}" ]; then
  printf '%s\n' "$REGENT_SHARE_ENV" | tr ';' '\n' | while IFS= read -r kv; do
    if [ -n "$kv" ]; then printf 'export %s="%s"\n' "${kv%%=*}" "${kv#*=}"; fi
  done > /etc/profile.d/regent-share.sh
  {
    echo '# regent-share begin'
    printf '%s\n' "$REGENT_SHARE_ENV" | tr ';' '\n' | grep -v '^$' || true
    echo '# regent-share end'
  } >> /etc/environment
fi
if [ -n "${REGENT_SHARE_LINKS:-}" ]; then
  printf '%s\n' "$REGENT_SHARE_LINKS" | tr ';' '\n' | while IFS= read -r link; do
    [ -n "$link" ] || continue
    path="$home/${link%%=*}" target="${link#*=}"
    runuser -u regent -- mkdir -p "$target"
    if [ -e "$path" ] && [ ! -L "$path" ]; then mv "$path" "$path.local-$(date +%Y%m%d%H%M%S)"; fi
    runuser -u regent -- mkdir -p "$(dirname "$path")"
    ln -sfn "$target" "$path" && chown -h regent:regent "$path"
  done
fi

# A fork's home is a copy of another environment's: it gets its own tailnet identity (the
# copied one would clash), so a home that belonged to another node forgets it.
if [ -n "${REGENT_NODE_ID:-}" ]; then
  idf="$home/.config/regent/node-id"
  if [ -f "$idf" ] && [ "$(cat "$idf")" != "$REGENT_NODE_ID" ]; then
    rm -rf "$home/.local/share/tailscale" "$home/.config/regent/tailscale-enrolled"
  fi
  install -d -o regent -g regent "$home/.config" "$home/.config/regent" # both: not a root-owned ~/.config
  printf '%s' "$REGENT_NODE_ID" > "$idf"
  chown regent:regent "$idf"
fi

# Guarded egress: the only way out is regent's proxy on the Mac. Every program (and Rex's
# built-in Tailscale) is pointed at it, the proxy's CA is trusted (it signs only the hosts
# whose requests get secrets), and secrets are placeholders the proxy replaces.
sed -i '/^# regent-egress begin$/,/^# regent-egress end$/d' /etc/environment
rm -f /etc/profile.d/regent-egress.sh /etc/apt/apt.conf.d/90regent-proxy
if [ -n "${REGENT_PROXY:-}" ]; then
  ca=/usr/local/share/ca-certificates/regent-egress.crt
  printf '%s\n' "${REGENT_PROXY_CA:-}" > "$ca"
  update-ca-certificates >/dev/null 2>&1 || true
  {
    echo '# regent-egress begin'
    for v in http_proxy https_proxy HTTP_PROXY HTTPS_PROXY; do echo "$v=$REGENT_PROXY"; done
    echo 'no_proxy=localhost,127.0.0.1,::1'
    echo 'NO_PROXY=localhost,127.0.0.1,::1'
    echo "NODE_EXTRA_CA_CERTS=$ca"
    echo 'REQUESTS_CA_BUNDLE=/etc/ssl/certs/ca-certificates.crt'
    echo 'SSL_CERT_FILE=/etc/ssl/certs/ca-certificates.crt'
    # NAME=placeholder pairs only: they end up as export lines in profile.d.
    printf '%s\n' "${REGENT_SECRET_ENV:-}" | tr ';' '\n' | grep -E '^[A-Za-z_][A-Za-z0-9_]*=[A-Za-z0-9_.-]+$' || true
    echo '# regent-egress end'
  } >> /etc/environment
  sed -n '/^# regent-egress begin$/,/^# regent-egress end$/p' /etc/environment | grep -v '^#' |
    sed 's/^/export /' > /etc/profile.d/regent-egress.sh
  printf 'Acquire::http::Proxy "%s";\nAcquire::https::Proxy "%s";\n' "$REGENT_PROXY" "$REGENT_PROXY" > /etc/apt/apt.conf.d/90regent-proxy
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

# Desktop add-on (create --desktop): a virtual display with Xfce, streamed by Screen Relay
# on 127.0.0.1:8080. Programs find it through DISPLAY.
if [ -x /opt/regent/bin/regent-desktop ]; then
  grep -q '^DISPLAY=' /etc/environment || echo 'DISPLAY=:1' >> /etc/environment
  echo 'export DISPLAY=:1' > /etc/profile.d/regent-desktop.sh
  desktop_loop() {
    while :; do
      runuser -u regent -- env HOME="$home" USER=regent /opt/regent/bin/regent-desktop || true
      sleep 2
    done
  }
  desktop_loop &
fi

rex_loop &
# Keep PID 1's child alive as long as sshd runs; sshd is the backup path.
while pgrep -x sshd >/dev/null; do sleep 5; done
echo "regent: sshd exited" >&2
exit 1
