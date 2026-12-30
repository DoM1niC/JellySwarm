#!/bin/bash
# Nimmt auf PRUEF_HOST echte Antworten von Jellyfin 12.4 auf und holt sie als internal/api/testdata/vergleich.tar.gz. Vorher start.sh ausführen.
set -euo pipefail
cd "$(dirname "$0")"; H=${PRUEF_HOST:-ms-s1-max}; W=/root/instant-server-test
ssh -T -o BatchMode=yes "$H" "cat > $W/vergleich.py && python3 $W/vergleich.py $W/ref $W/medien $W" < vergleich.py
mkdir -p ../../internal/api/testdata
scp -q -o BatchMode=yes "$H:$W/vergleich.tar.gz" ../../internal/api/testdata/vergleich.tar.gz
ls -la ../../internal/api/testdata
