#!/bin/bash
# OpenAI Codex CLI from npm. Runs as the regent user.
set -euo pipefail
mise exec -- npm install --global @openai/codex
mise reshim
mise exec -- codex --version
