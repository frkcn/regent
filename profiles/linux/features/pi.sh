#!/bin/bash
# pi coding agent from npm, into mise's Node under /opt/regent/mise. Runs as regent.
set -euo pipefail
mise exec -- npm install --global @earendil-works/pi-coding-agent
mise reshim
mise exec -- pi --version
