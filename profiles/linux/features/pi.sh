#!/bin/bash
# pi coding agent from npm, into /opt/regent/npm (the image's Node). Runs as regent.
set -euo pipefail
npm install --global @earendil-works/pi-coding-agent
pi --version
