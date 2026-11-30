#!/bin/bash
# pi coding agent from npm. Runs as the regent user.
set -euo pipefail
mise exec -- npm install --global @earendil-works/pi-coding-agent
mise reshim
mise exec -- pi --version
