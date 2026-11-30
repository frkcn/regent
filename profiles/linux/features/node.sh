#!/bin/bash
# Node.js LTS through mise, for npm-based agents. Installed under /opt/regent/mise (see the
# Containerfile), not in the home volume. Runs as the regent user.
set -euo pipefail
mise use --global node@lts
mise exec -- node --version
