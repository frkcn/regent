#!/bin/bash
# OpenAI Codex CLI from npm, into mise's Node under /opt/regent/mise. Runs as regent.
set -euo pipefail
mise exec -- npm install --global @openai/codex
mise reshim
mise exec -- codex --version
