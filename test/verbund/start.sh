#!/usr/bin/env bash
# Startet auf PRUEF_HOST einen leeren Instant Server und verbindet ihn mit dem echten Jellyfin aus test/referenz (muss laufen).
set -euo pipefail
cd "$(dirname "$0")"; H=${PRUEF_HOST:-ms-s1-max}
ssh -T -o BatchMode=yes "$H" "docker rm -f -v instant-a >/dev/null 2>&1 || true
docker run -d --name instant-a --memory 2g --cpus 4 -p 127.0.0.1:18097:8096 ${ABBILD:-instant-server:test} >/dev/null
cat > /tmp/instant-pruefe.py; B=\$(docker inspect -f '{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}' instant-ref)
timeout 120 python3 -I /tmp/instant-pruefe.py http://127.0.0.1:18097 http://127.0.0.1:18096 http://\$B:8096 admin test1234; s=\$?; rm /tmp/instant-pruefe.py; docker logs instant-a 2>&1 | grep '\[WRN\]\|\[ERR\]' | tail -20; exit \$s" < pruefe.py
