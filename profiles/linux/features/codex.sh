#!/bin/bash
# OpenAI Codex CLI from npm, into /opt/regent/npm (the image's Node). Runs as regent.
set -euo pipefail
npm install --global @openai/codex
codex --version
