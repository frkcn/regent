#!/bin/bash
# opencode, official installer, into /opt/regent/agents/opencode. Runs as regent.
set -euo pipefail
export HOME=/opt/regent/agents/opencode
mkdir -p "$HOME"
curl -fsSL https://opencode.ai/install | bash -s -- --no-modify-path
ln -sf "$HOME/.opencode/bin/opencode" /opt/regent/bin/opencode
/opt/regent/bin/opencode --version
