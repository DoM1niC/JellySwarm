#!/usr/bin/env bash
# Baut den Server und rollt ihn auf dem NAS aus: nas.sh [vorbereiten]
# Gewechselt wird erst, wenn niemand schaut; Verlauf auf dem NAS in /var/log/jellyfin-instant.log, zurück mit /opt/jellyfin/instant/zurueck.sh.
set -euo pipefail
cd "$(dirname "$0")/.."; H=${NAS_HOST:-nas}; A=instant-server:12.4-$(date +%Y%m%d-%H%M)
t=$(mktemp -d); trap 'rm -rf "$t"' EXIT
scripts/binaer.sh "$t/instant-server"; cp deploy/nas/* "$t/"; chmod 755 "$t"/*.sh "$t/instant-server"
tar -C "$t" -czf - . | ssh -o BatchMode=yes "$H" "set -e; mkdir -p /opt/jellyfin/instant; cd /opt/jellyfin/instant; tar --no-same-owner -xzf -; bash -n umstellen.sh zurueck.sh; docker build -q -t $A . ; [ '${1:-}' = vorbereiten ] || { setsid nohup ./umstellen.sh $A >/dev/null 2>&1 </dev/null & }; echo $A"
