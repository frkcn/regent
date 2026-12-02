#!/bin/bash
# regent's macOS profiles (macos, xcode): provisions the image once, at build, as the
# image's auto-login user (admin) with passwordless sudo. The build context is in
# /tmp/regent-build.
set -euo pipefail
B=/tmp/regent-build

# regent's directories, as on Linux: tools in /opt/regent, owned by the user.
sudo mkdir -p /opt/regent/bin /opt/regent/agents /opt/regent/npm /usr/local/bin /usr/local/libexec /etc/regent
sudo chown -R "$USER" /opt/regent

# Rex's server, which carries the built-in Tailscale, as on Linux: the macOS build from
# Rex's release feed, checked against the feed's SHA-256. It doesn't need Rex on the Mac.
# (no jq on a fresh macOS: plutil reads the feed's JSON)
feed=/tmp/rex-release.json
curl -fsSL "https://blob.superlogical.com/api/releases/rex/${REX_CHANNEL:-preview}" -o "$feed"
i=0 url="" sum=""
while name=$(plutil -extract "artifacts.$i.filename" raw -o - "$feed" 2>/dev/null); do
  if [ "$name" = rex-darwin-arm64.zip ]; then
    url=$(plutil -extract "artifacts.$i.downloadUrl" raw -o - "$feed")
    sum=$(plutil -extract "artifacts.$i.sha256" raw -o - "$feed")
    break
  fi
  i=$((i + 1))
done
[ -n "$url" ] || { echo "regent: Rex's release feed has no rex-darwin-arm64.zip" >&2; exit 1; }
curl -fsSL "$url" -o /tmp/rex.zip
echo "$sum  /tmp/rex.zip" | shasum -a 256 -c - >/dev/null
sudo unzip -o -q /tmp/rex.zip rex -d /usr/local/bin
sudo chmod 0755 /usr/local/bin/rex
rm -f /tmp/rex.zip "$feed"
/usr/local/bin/rex version | head -1

# The boot script (every start) and the Rex server, kept running by a LaunchAgent in the
# auto-login session (which the iOS Simulator and other GUI tools also need).
sudo install -m 0755 "$B/boot.sh" /usr/local/libexec/regent-boot
sudo install -m 0755 "$B/rex-run.sh" /usr/local/libexec/regent-rex-run
mkdir -p "$HOME/Library/LaunchAgents"
install -m 0644 "$B/dev.regent.rex.plist" "$HOME/Library/LaunchAgents/dev.regent.rex.plist"

# ssh with keys only, and no Screen Sharing: the image's admin/admin password would
# otherwise let other machines on the VM network in.
sudo tee /etc/ssh/sshd_config.d/100-regent.conf >/dev/null <<'EOF'
PasswordAuthentication no
KbdInteractiveAuthentication no
PermitRootLogin no
SetEnv PATH=/opt/regent/bin:/opt/regent/npm/bin:/usr/local/bin:/opt/homebrew/bin:/usr/bin:/bin:/usr/sbin:/sbin
EOF
# No Screen Sharing: it accepts the image's admin/admin from the VM network. regent desktop
# uses Screen Relay instead (below).
sudo launchctl disable system/com.apple.screensharing 2>/dev/null || true
sudo launchctl bootout system/com.apple.screensharing 2>/dev/null || true

# The simulator app in /Applications, where people and open -a find it: the image's Xcode is
# named by version (Xcode_27.2.app), and Xcode 27 calls it DeviceHub (earlier: Simulator,
# in Contents/Developer/Applications).
if dev=$(xcode-select -p 2>/dev/null); then
  xcode="${dev%/Contents/Developer}"
  for app in "$xcode/Contents/Applications/DeviceHub.app" "$dev/Applications/Simulator.app"; do
    [ -d "$app" ] && sudo ln -sfn "$app" "/Applications/$(basename "$app")"
  done
fi

# Never sleep: it's a server.
sudo pmset -a sleep 0 displaysleep 0 disksleep 0 >/dev/null 2>&1 || true

# One Node.js, the current LTS from nodejs.org, checked against its checksums, with global
# npm packages in /opt/regent/npm; plus uv. As on Linux: other versions are each project's.
# (no python3 or jq on a fresh macOS: the first release whose "lts" is a name)
curl -fsSL https://nodejs.org/dist/index.json -o /tmp/node-index.json
v=$(grep -m1 -oE '"version":"v[0-9.]+"[^}]*"lts":"' /tmp/node-index.json | cut -d'"' -f4)
rm /tmp/node-index.json
f="node-$v-darwin-arm64.tar.gz"
(cd /tmp && curl -fsSLO "https://nodejs.org/dist/$v/$f" && curl -fsSL "https://nodejs.org/dist/$v/SHASUMS256.txt" | grep " $f\$" | shasum -a 256 -c -)
sudo tar -xzf "/tmp/$f" -C /usr/local --strip-components=1 --exclude='*.md' --exclude=LICENSE --exclude=doc
rm "/tmp/$f"
sudo mkdir -p /usr/local/etc /opt/regent/npm && sudo chown "$(id -un)" /opt/regent/npm
printf 'prefix=/opt/regent/npm\nupdate-notifier=false\nfund=false\n' | sudo tee /usr/local/etc/npmrc >/dev/null
curl -LsSf https://astral.sh/uv/install.sh | sudo env UV_INSTALL_DIR=/usr/local/bin UV_NO_MODIFY_PATH=1 sh >/dev/null

# Login shells (zsh is the default; bash for regent's scripts): regent's PATH,
# then what boot.sh writes for the shared items.
profile='export PATH="$HOME/.local/bin:/opt/regent/bin:/opt/regent/npm/bin:/usr/local/bin:/opt/homebrew/bin:$PATH"
[ -f /etc/regent/share.sh ] && . /etc/regent/share.sh'
profile="$profile
export SCREEN_RELAY_URL=http://127.0.0.1:8080 SCREEN_RELAY_TOKEN_FILE=\$HOME/.local/state/screen-relay/regent/token"
for f in "$HOME/.zprofile" "$HOME/.bash_profile"; do
  grep -q 'regent' "$f" 2>/dev/null || printf '\n# regent\n%s\n' "$profile" >> "$f"
done
# Screen Relay (screen-relay.dev): streams the screen to a browser on 127.0.0.1:8080 (regent
# desktop forwards it through Rex) and gives agents screenshot/click/type commands. Its
# engine is built here and started directly by a LaunchAgent, so macOS attributes Screen
# Recording and Accessibility to that one binary, which we grant here (by its code hash:
# no other program can use the grant).
export PATH="/opt/regent/bin:/opt/regent/npm/bin:/usr/local/bin:$PATH"
npm install -g --no-fund --no-audit --loglevel=error screen-relay
HOME=/opt/regent/screen-relay/build screen-relay install --backend macos --yes >/dev/null
mv /opt/regent/screen-relay/build/.local/share/screen-relay/engine /opt/regent/screen-relay/engine
rm -rf /opt/regent/screen-relay/build

# Open the viewer at Actual size (1:1 pixels), not Screen Relay's default Fit; choosing
# Fit in its Scaling menu is remembered (per address: regent desktop keeps one per
# environment). A viewer that has changed keeps Fit, with a note in the build log.
viewer_js="$(npm root -g)/screen-relay/dist/viewer/viewer.js"
sed -i '' 's/stored("relay.scale") === "actual" ? "actual" : "fit"/stored("relay.scale") === "fit" ? "fit" : "actual"/' "$viewer_js"
grep -q 'stored("relay.scale") === "fit" ? "fit" : "actual"' "$viewer_js" || echo "regent: Screen Relay's viewer has changed; it opens at Fit" >&2
engine=$(ls -d /opt/regent/screen-relay/engine/*/relay-engine | tail -1)
viewer="$(npm root -g)/screen-relay/dist/viewer"
req=$(codesign -d -r- "$engine" 2>&1 | sed -n 's/^# designated => //p')
printf '%s\n' "$req" | csreq -r- -b /tmp/relay.csreq
hex=$(xxd -p /tmp/relay.csreq | tr -d '\n')
db="/Library/Application Support/com.apple.TCC/TCC.db"
for s in kTCCServiceScreenCapture kTCCServiceAccessibility kTCCServicePostEvent; do
  sudo sqlite3 "$db" "insert or replace into access (service, client, client_type, auth_value, auth_reason, auth_version, csreq, flags) values ('$s', '$engine', 1, 2, 4, 1, X'$hex', 0)"
done
cat > "$HOME/Library/LaunchAgents/dev.regent.screen-relay.plist" <<EOF
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
  <key>Label</key><string>dev.regent.screen-relay</string>
  <key>ProgramArguments</key><array>
    <string>$engine</string><string>--backend</string><string>macos</string>
    <string>--bind</string><string>127.0.0.1</string><string>--port</string><string>8080</string>
    <string>--viewer-dir</string><string>$viewer</string>
    <string>--token-file</string><string>$HOME/.local/state/screen-relay/regent/token</string>
  </array>
  <key>WorkingDirectory</key><string>$(dirname "$engine")</string>
  <key>RunAtLoad</key><true/>
  <key>KeepAlive</key><true/>
  <key>ThrottleInterval</key><integer>10</integer>
  <key>ProcessType</key><string>Interactive</string>
  <key>StandardOutPath</key><string>/tmp/screen-relay.log</string>
  <key>StandardErrorPath</key><string>/tmp/screen-relay.log</string>
</dict></plist>
EOF
echo "provisioned"
