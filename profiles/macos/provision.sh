#!/bin/bash
# regent's macOS profiles (macos, xcode): provisions the image once, at build, as the
# image's auto-login user (admin) with passwordless sudo. The build context is in
# /tmp/regent-build; the Rex app has been copied to /Applications.
set -euo pipefail
B=/tmp/regent-build

# regent's directories, as on Linux: tools in /opt/regent, owned by the user.
sudo mkdir -p /opt/regent/bin /opt/regent/agents /opt/regent/mise /usr/local/bin /usr/local/libexec /etc/regent
sudo chown -R "$USER" /opt/regent

# Rex, from the app bundle (a lone binary out of a bundle isn't guaranteed to run).
sudo xattr -dr com.apple.quarantine "/Applications/Rex Server.app" 2>/dev/null || true
sudo ln -sf "/Applications/Rex Server.app/Contents/MacOS/rex" /usr/local/bin/rex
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
SetEnv PATH=/opt/regent/bin:/opt/regent/mise/shims:/usr/local/bin:/opt/homebrew/bin:/usr/bin:/bin:/usr/sbin:/sbin
EOF
# Screen Sharing (VNC) stays, for regent desktop: boot.sh sets a random VNC-only password
# at each start, and the firewall below only lets the guest itself (Rex's forward)
# connect, so other machines on the VM network can't try the admin password.
sudo launchctl enable system/com.apple.screensharing 2>/dev/null || true
sudo tee /etc/pf.anchors/dev.regent >/dev/null <<'EOF'
pass in quick on lo0 proto tcp from any to any port 5900
block drop in quick proto tcp from any to any port 5900
EOF
grep -q 'dev.regent' /etc/pf.conf || printf '\nanchor "dev.regent"\nload anchor "dev.regent" from "/etc/pf.anchors/dev.regent"\n' | sudo tee -a /etc/pf.conf >/dev/null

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

# mise for language runtimes (Node for npm-based agents), as on Linux.
curl -fsSL https://mise.run | MISE_INSTALL_PATH=/opt/regent/bin/mise sh
sudo ln -sf /opt/regent/bin/mise /usr/local/bin/mise

# Login shells (zsh is the default; bash for regent's scripts): regent's PATH and mise,
# then what boot.sh writes for the shared items.
profile='export MISE_DATA_DIR=/opt/regent/mise MISE_CACHE_DIR=/opt/regent/mise/cache MISE_GLOBAL_CONFIG_FILE=/opt/regent/mise/config.toml
export PATH="$HOME/.local/bin:/opt/regent/bin:/opt/regent/mise/shims:/usr/local/bin:/opt/homebrew/bin:$PATH"
[ -f /etc/regent/share.sh ] && . /etc/regent/share.sh'
for f in "$HOME/.zprofile" "$HOME/.bash_profile"; do
  grep -q 'regent' "$f" 2>/dev/null || printf '\n# regent\n%s\n' "$profile" >> "$f"
done
echo "provisioned"
