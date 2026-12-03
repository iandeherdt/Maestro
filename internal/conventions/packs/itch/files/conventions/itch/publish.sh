#!/bin/sh
# Builds the game for the browser and uploads it to itch.io, from your own
# machine: BUTLER_API_KEY=... sh conventions/itch/publish.sh
# CI does the same on every push to main (.github/workflows/conventions-itch.yml).
set -eu
cd "$(dirname "$0")/../.."
sh conventions/itch/build.sh
sh conventions/itch/push.sh
