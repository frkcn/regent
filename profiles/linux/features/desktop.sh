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
  adwaita-icon-theme fonts-dejavu-core fonts-noto-core chromium \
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
wait
EOF
chmod 0755 /opt/regent/bin/regent-desktop
chromium --version
