#!/bin/bash
# Claude Code, Anthropic's native installer (installs to ~/.local/bin). Runs as the regent user.
set -euo pipefail
curl -fsSL https://claude.ai/install.sh | bash
~/.local/bin/claude --version
