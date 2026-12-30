#!/usr/bin/env bash
# Führt einen Befehl mit dem Stand der Arbeitskopie auf PRUEF_HOST (ssh + Docker) in einem Wegwerf-Container aus:
#   scripts/fern.sh go test ./...
#   HOLEN="go.mod go.sum" scripts/fern.sh go mod tidy     # Dateien danach zurückholen
# Mitgeschickt wird nur, was git kennt oder kennen würde. Dort bleiben nur das Abbild und das Volume mit dem Go-Cache.
# Höchstens PLAETZE Läufe gleichzeitig: Alle Container dort teilen sich eine knappe Speichergrenze, mehr macht alle langsam.
set -euo pipefail
cd "$(dirname "$0")/.."
PRUEF_HOST="${PRUEF_HOST:-ms-s1-max}"
sperre="${XDG_RUNTIME_DIR:-/tmp}/instant-server-fern"
platz=""
for ((runde = 0; ; runde++)); do
  for ((n = 1; n <= ${PLAETZE:-2}; n++)); do
    exec 9>"$sperre.$n"
    if flock -n 9; then platz=$n; break 2; fi
  done
  ((runde)) || echo "Warte auf einen freien Platz auf $PRUEF_HOST …" >&2
  sleep 2
done
abbild=instant-server-pruef:$(sha256sum test/Dockerfile | cut -c1-12)
name=instant-pruef-$$
ssh -T -o BatchMode=yes "$PRUEF_HOST" "docker image inspect $abbild >/dev/null 2>&1 || { echo 'Prüf-Umgebung wird eingerichtet …' >&2; docker build -q -t $abbild - >&2; }" < test/Dockerfile
trap 'ssh -n -T -o BatchMode=yes "$PRUEF_HOST" "docker rm -f $name" >/dev/null 2>&1 || true' EXIT
trap 'exit 130' INT TERM HUP
netz=${NETZ:+--network $NETZ}
holen=""
if [[ -n "${HOLEN:-}" ]]; then holen="; s=\$?; tar -czf - $HOLEN >&3; exit \$s"; fi
befehl="tar -xzf - --no-same-owner && { ( $(printf '%q ' "$@") ) </dev/null${holen:+ >&2}; }$holen"
lauf="docker run -i --rm --init --name $name --cpus ${CPUS:-6} --cpu-shares 512 --memory ${SPEICHER:-4g} $netz -v instant-server-cache:/cache ${UMGEBUNG:-} $abbild bash -c $(printf %q "exec 3>&1; $befehl")"
packen() { git ls-files -co --exclude-standard -z | while IFS= read -r -d '' f; do [ ! -e "$f" ] || printf '%s\0' "$f"; done | tar -czf - --null -T -; }
{ if [[ -n "${HOLEN:-}" ]]; then packen | ssh -T -o BatchMode=yes "$PRUEF_HOST" "$lauf" | tar -xzf -; else packen | ssh -T -o BatchMode=yes "$PRUEF_HOST" "$lauf"; fi; } &
wait $!
