#!/bin/bash
# Google Gemini CLI from npm. Runs as the regent user.
set -euo pipefail
mise exec -- npm install --global @google/gemini-cli
mise reshim
mise exec -- gemini --version
