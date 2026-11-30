#!/bin/bash
# Google Antigravity CLI (agy), the successor to Gemini CLI. Official installer, which puts
# the binary in ~/.local/bin. Runs as the regent user.
set -euo pipefail
curl -fsSL https://antigravity.google/cli/install.sh | bash
~/.local/bin/agy --version
