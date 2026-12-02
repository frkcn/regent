#!/bin/bash
# A Linux desktop: Xfce on a virtual display (Xvfb :1), Chromium, and Screen Relay
# (screen-relay.dev), which streams it as H.264 to a browser from 127.0.0.1:8080 and gives
# agents screenshot/click/type commands. regent desktop NAME forwards that port through Rex.
# Also scrot, xdotool, wmctrl and xclip. Runs as regent (sudo for apt).
set -euo pipefail
sudo apt-get update
sudo DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends \
  xvfb xauth x11-xserver-utils x11-utils dbus-x11 at-spi2-core \
  xfce4-session xfwm4 xfce4-panel xfdesktop4 xfce4-terminal xfce4-settings thunar \
  adwaita-icon-theme fonts-dejavu-core fonts-noto-core fonts-noto-cjk fonts-noto-color-emoji chromium \
  xdotool scrot wmctrl xclip
sudo rm -rf /var/lib/apt/lists/*

# Xfce's default bottom dock: it auto-hides behind maximised windows and leaves a thin
# strip on screen. The top panel has the app menu and the window list, so drop the dock.
sudo python3 - <<'PY'
import xml.etree.ElementTree as ET
path = "/etc/xdg/xfce4/panel/default.xml"
tree = ET.parse(path)
panels = tree.getroot().find("./property[@name='panels']")
for v in list(panels.findall("value")):
    if v.get("value") == "2":
        panels.remove(v)
for p in list(panels.findall("property")):
    if p.get("name") == "panel-2":
        panels.remove(p)
tree.write(path, encoding="UTF-8", xml_declaration=True)
PY
grep -q 'name="panel-2"' /etc/xdg/xfce4/panel/default.xml && { echo "regent: Xfce's panel layout has changed; the dock is still there" >&2; exit 1; } || true

# Screen Relay: the CLI from npm, and its engine built here (it installs its build
# packages with apt) into /opt/regent/screen-relay. The engine normally lives in the home,
# which is a separate volume at run time: regent-desktop links it there.
npm install -g --no-fund --no-audit --loglevel=error screen-relay
HOME=/opt/regent/screen-relay/build screen-relay install --backend x11 --desktop none --yes
mkdir -p /opt/regent/screen-relay
mv /opt/regent/screen-relay/build/.local/share/screen-relay/engine /opt/regent/screen-relay/engine
rm -rf /opt/regent/screen-relay/build

# Open the viewer at Actual size (1:1 pixels), not Screen Relay's default Fit; choosing
# Fit in its Scaling menu is remembered (per address: regent desktop keeps one per
# environment). A viewer that has changed keeps Fit, with a note in the build log.
viewer_js="$(npm root -g)/screen-relay/dist/viewer/viewer.js"
sed -i 's/stored("relay.scale") === "actual" ? "actual" : "fit"/stored("relay.scale") === "fit" ? "fit" : "actual"/' "$viewer_js"
grep -q 'stored("relay.scale") === "fit" ? "fit" : "actual"' "$viewer_js" || echo "regent: Screen Relay's viewer has changed; it opens at Fit" >&2
sudo rm -rf /var/lib/apt/lists/*

cat > /opt/regent/bin/regent-desktop <<'EOF'
#!/bin/sh
# Started by the entrypoint (as regent) and restarted if it exits.
export DISPLAY=:1
. /etc/profile.d/regent.sh 2>/dev/null
rm -f /tmp/.X1-lock /tmp/.X11-unix/X1
Xvfb :1 -screen 0 1920x1080x24 -nolisten tcp &
for i in 1 2 3 4 5 6 7 8 9 10; do [ -e /tmp/.X11-unix/X1 ] && break; sleep 0.3; done
dbus-launch --exit-with-session startxfce4 >/dev/null 2>&1 &

# Screen Relay on the environment's loopback (no token needed there; regent desktop
# reaches it through Rex). The engine built into the image, linked into the home.
mkdir -p "$HOME/.local/share/screen-relay"
link="$HOME/.local/share/screen-relay/engine"
if [ -e "$link" ] && [ ! -L "$link" ]; then mv "$link" "$link.local-$(date +%s)"; fi
ln -sfn /opt/regent/screen-relay/engine "$link"
(
  while :; do
    screen-relay down >/dev/null 2>&1
    screen-relay up --backend x11 --display :1 --bind 127.0.0.1 --port 8080 >/dev/null 2>&1
    sleep 2
  done
) &

# Tell Claude Code about it (once; its user settings may be shared with other environments).
(
  . /etc/profile.d/regent-share.sh 2>/dev/null
  if command -v claude >/dev/null 2>&1 && ! claude mcp get browser >/dev/null 2>&1; then
    claude mcp add --scope user browser -- /opt/regent/bin/regent-browser-mcp >/dev/null 2>&1
  fi
) &
wait
EOF
chmod 0755 /opt/regent/bin/regent-desktop

# The shared browser. Chromium isn't started with the desktop: you open it (menu, link,
# chromium in a terminal) or an agent does, and closing it closes it. Every Chromium here is
# the same one, so an agent sees and drives what you see: one profile, and debugging on the
# environment's localhost.
sudo tee /etc/chromium.d/regent >/dev/null <<'EOF'
# regent: the desktop's shared browser (see regent-browser-mcp).
export CHROMIUM_FLAGS="$CHROMIUM_FLAGS --user-data-dir=$HOME/.config/regent-browser --remote-debugging-address=127.0.0.1 --remote-debugging-port=9222 --no-first-run --start-maximized --hide-crash-restore-bubble"
EOF

# No sign-in, sync or default-browser prompts: they cover pages in screenshots and get in
# an agent's way.
sudo mkdir -p /etc/chromium/policies/managed
sudo tee /etc/chromium/policies/managed/regent.json >/dev/null <<'EOF'
{
  "BrowserSignin": 0,
  "SyncDisabled": true,
  "DefaultBrowserSettingEnabled": false,
  "MetricsReportingEnabled": false,
  "PrivacySandboxPromptEnabled": false
}
EOF

# Its MCP server for agents (Google's Chrome DevTools MCP): it attaches to the Chromium that's
# open, or else opens it on the desktop the first time the agent uses the browser and closes
# it when the agent's session ends.
npm install -g --no-fund --no-audit --loglevel=error chrome-devtools-mcp
cat > /opt/regent/bin/regent-browser-mcp <<'EOF'
#!/bin/sh
export DISPLAY="${DISPLAY:-:1}"
if curl -fsS -m 1 http://127.0.0.1:9222/json/version >/dev/null 2>&1; then
  exec chrome-devtools-mcp --browserUrl http://127.0.0.1:9222 "$@"
fi
exec chrome-devtools-mcp --executablePath /usr/bin/chromium --userDataDir "$HOME/.config/regent-browser" "$@"
EOF
chmod 0755 /opt/regent/bin/regent-browser-mcp
chromium --version
chrome-devtools-mcp --version 2>/dev/null || command -v chrome-devtools-mcp
