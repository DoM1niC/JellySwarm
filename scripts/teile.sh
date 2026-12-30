#!/usr/bin/env bash
# Lässt mehrere Prüfungen gleichzeitig laufen und zeigt von jeder nur Fehler:  scripts/teile.sh './internal/api -run TestA' './internal/store ./internal/library'
set -uo pipefail
cd "$(dirname "$0")/.."
o=$(mktemp -d); trap 'rm -rf "$o"' EXIT
n=0
for t in "$@"; do n=$((n + 1)); scripts/fern.sh sh -c "go test -timeout 150s $t" >"$o/$n" 2>&1 & done
wait
for f in $(seq "$n"); do grep -v 'level=INFO\|INFO Datenbank' "$o/$f" | cut -c1-"${BREITE:-600}" | tail -"${ZEILEN:-60}"; done
