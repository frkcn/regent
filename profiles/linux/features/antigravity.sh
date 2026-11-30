#!/bin/bash
# Google Antigravity CLI (agy), the successor to Gemini CLI: official installer, into
# /opt/regent/agents/antigravity. Runs as regent.
set -euo pipefail
export HOME=/opt/regent/agents/antigravity
mkdir -p "$HOME"
curl -fsSL https://antigravity.google/cli/install.sh | bash
ln -sf "$HOME/.local/bin/agy" /opt/regent/bin/agy
/opt/regent/bin/agy --version
