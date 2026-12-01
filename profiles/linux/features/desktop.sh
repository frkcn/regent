#!/bin/bash
# A Linux desktop: Xfce on a virtual display (Xvfb :1), Chromium, tools agents use to see
# and drive it (scrot screenshots, xdotool input, wmctrl windows, xclip), and a VNC server that
# only listens inside the environment, served to browsers by noVNC on 127.0.0.1:6080.
# regent desktop NAME forwards that port through Rex. Runs as regent (sudo for apt).
set -euo pipefail
sudo apt-get update
sudo DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends \
  xvfb x11vnc novnc websockify xauth x11-xserver-utils dbus-x11 at-spi2-core \
  xfce4-session xfwm4 xfce4-panel xfdesktop4 xfce4-terminal xfce4-settings thunar \
  adwaita-icon-theme fonts-dejavu-core fonts-noto-core fonts-noto-cjk chromium \
  xdotool scrot wmctrl xclip
sudo rm -rf /var/lib/apt/lists/*

cat > /opt/regent/bin/regent-desktop <<'EOF'
#!/bin/sh
# Started by the entrypoint (as regent) and restarted if it exits.
export DISPLAY=:1
mkdir -p "$HOME/.vnc"
rm -f /tmp/.X1-lock /tmp/.X11-unix/X1
Xvfb :1 -screen 0 1920x1080x24 -nolisten tcp &
for i in 1 2 3 4 5 6 7 8 9 10; do [ -e /tmp/.X11-unix/X1 ] && break; sleep 0.3; done
dbus-launch --exit-with-session startxfce4 >/dev/null 2>&1 &
if [ -n "${REGENT_VNC_PASSWORD:-}" ]; then
  x11vnc -storepasswd "$REGENT_VNC_PASSWORD" "$HOME/.vnc/passwd" >/dev/null 2>&1
  auth="-rfbauth $HOME/.vnc/passwd"
else
  auth="-nopw"
fi
# shellcheck disable=SC2086
x11vnc -display :1 -localhost -rfbport 5900 -forever -shared -quiet -noxdamage $auth >/dev/null 2>&1 &
websockify --web /usr/share/novnc 127.0.0.1:6080 127.0.0.1:5900 >/dev/null 2>&1 &

# The shared browser: what agents drive (through regent-browser-mcp) is what you see.
# Debugging only on the environment's localhost; started again if it's closed.
(
  while :; do
    chromium --no-first-run --no-default-browser-check --start-maximized \
      --remote-debugging-address=127.0.0.1 --remote-debugging-port=9222 \
      --user-data-dir="$HOME/.config/regent-browser" about:blank >/dev/null 2>&1
    sleep 2
  done
) &

# Tell Claude Code about it (once; its user settings may be shared with other environments).
(
  . /etc/profile.d/regent.sh 2>/dev/null
  . /etc/profile.d/regent-share.sh 2>/dev/null
  if command -v claude >/dev/null 2>&1 && ! claude mcp get browser >/dev/null 2>&1; then
    claude mcp add --scope user browser -- /opt/regent/bin/regent-browser-mcp >/dev/null 2>&1
  fi
) &
wait
EOF
chmod 0755 /opt/regent/bin/regent-desktop

# The shared browser's MCP server (Google's Chrome DevTools MCP), for agents: it attaches to
# the Chromium the desktop shows, so you watch what the agent does and can take over.
npm install -g chrome-devtools-mcp >/dev/null 2>&1
mise reshim
cat > /opt/regent/bin/regent-browser-mcp <<'EOF'
#!/bin/sh
# Chrome DevTools MCP, attached to the desktop's browser (started by regent-desktop).
exec chrome-devtools-mcp --browserUrl http://127.0.0.1:9222 "$@"
EOF
chmod 0755 /opt/regent/bin/regent-browser-mcp
chromium --version
chrome-devtools-mcp --version 2>/dev/null || ls /opt/regent/mise/shims | grep chrome
