#!/usr/bin/env bash
# Startet auf PRUEF_HOST drei Instant Server mit je einer eigenen Bibliothek (127.0.0.1:18101 bis 18103) und verbindet sie mit einem Schlüssel.
# Braucht scripts/abbild.sh und die Test-Mediathek aus test/referenz/start.sh. BEHALTEN=1 lässt die Server laufen,
# PG=1 nimmt PostgreSQL statt SQLite.
set -euo pipefail
cd "$(dirname "$0")"; H=${PRUEF_HOST:-ms-s1-max}
ssh -T -o BatchMode=yes "$H" "cat > /tmp/instant-schluessel.py
weg() { docker rm -f -v instant-s1 instant-s2 instant-s3 instant-spg >/dev/null 2>&1 || true; }; weg
p=; if [ -n '${PG:-}' ]; then
  docker run -d --name instant-spg --memory 1g --cpus 2 --tmpfs /var/lib/postgresql -e POSTGRES_PASSWORD=pruef postgres:18-alpine >/dev/null
  for i in \$(seq 40); do docker exec instant-spg pg_isready -h 127.0.0.1 -U postgres >/dev/null 2>&1 && break; sleep .5; done
  for n in 1 2 3; do docker exec instant-spg createdb -U postgres s\$n; done
  p=postgres://postgres:pruef@\$(docker inspect -f '{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}' instant-spg):5432/s; fi
for n in 1 2 3; do docker run -d \${p:+-e INSTANT_DATABASE_URL=\$p\$n} --name instant-s\$n --memory 1g --cpus 2 -p 127.0.0.1:1810\$n:8096 -v /root/instant-server-test/medien:/medien:ro ${ABBILD:-instant-server:test} >/dev/null; done
timeout 120 python3 -I /tmp/instant-schluessel.py \$(for n in 1 2 3; do docker inspect -f '{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}' instant-s\$n; done); s=\$?; rm /tmp/instant-schluessel.py
for n in 1 2 3; do docker logs instant-s\$n 2>&1 | grep '\[WRN\]\|\[ERR\]' | tail -5; done; [ -n '${BEHALTEN:-}' ] || weg; exit \$s" < schluessel.py
