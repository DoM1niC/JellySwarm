#!/usr/bin/env bash
# Prüft auf PRUEF_HOST, dass das Original die Daten nach unserem Server wieder übernehmen kann. Braucht das Abbild (scripts/abbild.sh) und test/referenz.
set -euo pipefail
cd "$(dirname "$0")"; W=/root/instant-server-test
ssh -T -o BatchMode=yes "${PRUEF_HOST:-ms-s1-max}" "cat > $W/rueckweg.py; timeout 170 python3 -I $W/rueckweg.py $W/ref $W/medien" < pruefe.py
