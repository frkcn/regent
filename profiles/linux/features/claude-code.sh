#!/bin/bash
# Claude Code, Anthropic's native installer, into /opt/regent/agents/claude-code (the
# installer writes under $HOME, so HOME points there while it runs). Runs as regent.
set -euo pipefail
export HOME=/opt/regent/agents/claude-code
mkdir -p "$HOME"
curl -fsSL https://claude.ai/install.sh | bash
ln -sf "$HOME/.local/bin/claude" /opt/regent/bin/claude
/opt/regent/bin/claude --version
