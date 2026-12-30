#!/usr/bin/env bash
# Führt Go-Tests zusätzlich gegen eine frische PostgreSQL auf PRUEF_HOST aus: scripts/pg.sh ./internal/db ./internal/store
set -euo pipefail
cd "$(dirname "$0")/.."; H=${PRUEF_HOST:-ms-s1-max}; N=instant-pg-$$
trap 'ssh -o BatchMode=yes "$H" "docker rm -f $N >/dev/null 2>&1; docker network rm $N >/dev/null 2>&1" || true' EXIT
ssh -o BatchMode=yes "$H" "docker network create $N >/dev/null && docker run -d --name $N --network $N --memory 1g --cpus 4 --tmpfs /var/lib/postgresql -e POSTGRES_PASSWORD=pruef -e POSTGRES_DB=jellyfin postgres:18-alpine >/dev/null && for i in \$(seq 40); do docker exec $N pg_isready -h 127.0.0.1 -U postgres >/dev/null 2>&1 && break; sleep .5; done"
NETZ=$N UMGEBUNG="-e TEST_POSTGRES=postgres://postgres:pruef@$N:5432/jellyfin" scripts/fern.sh go test -count=1 -p 1 "$@"
