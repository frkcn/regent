#!/bin/bash
# opencode, official installer (installs to ~/.opencode/bin). Runs as the regent user.
set -euo pipefail
curl -fsSL https://opencode.ai/install | bash -s -- --no-modify-path
~/.opencode/bin/opencode --version
