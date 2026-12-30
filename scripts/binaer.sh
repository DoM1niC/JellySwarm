#!/usr/bin/env bash
# Baut das Programm auf PRUEF_HOST und legt es unter $1 ab.
set -euo pipefail
cd "$(dirname "$0")/.."
ziel=$1; mkdir -p "$(dirname "$ziel")"
HOLEN=.bau/instant-server scripts/fern.sh sh -c 'mkdir -p .bau && CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o .bau/instant-server ./cmd/instant-server'
mv .bau/instant-server "$ziel"; rmdir .bau
