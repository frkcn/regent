#!/bin/bash
# Node.js LTS through mise, for npm-based agents. Runs as the regent user.
set -euo pipefail
mise use --global node@lts
mise exec -- node --version
