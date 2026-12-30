#!/usr/bin/env bash
# Vergleicht für jede Route des Vertrags, ob sie ohne Anmeldung und als normaler Benutzer so offen oder zu ist wie im Original.
# Braucht test/referenz und einen mit test/verbund/start.sh gestarteten Instant Server.
set -euo pipefail
cd "$(dirname "$0")"; H=${PRUEF_HOST:-ms-s1-max}; W=/root/instant-server-test
scp -q pruefe.py ../../api/jellyfin-openapi-12.4.json "$H:$W/"
ssh -T -o BatchMode=yes "$H" "timeout 170 python3 -I $W/pruefe.py $W/jellyfin-openapi-12.4.json http://127.0.0.1:18096 http://127.0.0.1:18097 chef test1234"
