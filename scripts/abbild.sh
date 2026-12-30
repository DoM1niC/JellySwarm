#!/usr/bin/env bash
# Baut das Abbild auf PRUEF_HOST:  scripts/abbild.sh [name]   (Vorgabe instant-server:test)
set -euo pipefail
cd "$(dirname "$0")/.."
PRUEF_HOST="${PRUEF_HOST:-ms-s1-max}"
git ls-files -co --exclude-standard -z Dockerfile go.mod go.sum api cmd internal | while IFS= read -r -d '' f; do case $f in *_test.go | */testdata/*) ;; *) [ -e "$f" ] && printf '%s\0' "$f" ;; esac; done |
  tar -czf - --null -T - | ssh -T -o BatchMode=yes "$PRUEF_HOST" "DOCKER_BUILDKIT=1 docker build --progress=plain -t ${1:-instant-server:test} -"
