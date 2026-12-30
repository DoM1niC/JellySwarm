#!/bin/bash
# Startet auf PRUEF_HOST einen echten Jellyfin 12.4 mit der Test-Mediathek (nur 127.0.0.1:18096 dort) und richtet ihn ein.
set -euo pipefail
cd "$(dirname "$0")"; H=${PRUEF_HOST:-ms-s1-max}; W=/root/instant-server-test
ssh -T -o BatchMode=yes "$H" "mkdir -p $W/medien $W/ref && cat > $W/medien.sh" < medien.sh
ssh -T -o BatchMode=yes "$H" "docker run --rm --memory 6g --cpus 12 --entrypoint bash -v $W:/w jellyfin/jellyfin:12.4 /w/medien.sh /w/medien
docker rm -f instant-ref >/dev/null 2>&1 || true
docker run -d --name instant-ref --memory 3g --cpus 4 -p 127.0.0.1:18096:8096 -v $W/ref:/config -v $W/medien:/medien jellyfin/jellyfin:12.4 >/dev/null
for i in \$(seq 60); do curl -fsS -o /dev/null http://127.0.0.1:18096/health 2>/dev/null && break; sleep 1; done; curl -s http://127.0.0.1:18096/System/Info/Public"
