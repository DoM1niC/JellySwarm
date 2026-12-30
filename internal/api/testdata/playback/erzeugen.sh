#!/bin/bash
# Nimmt auf PRUEF_HOST auf, was ein echtes Jellyfin 12.4 auf PlaybackInfo und Dateiabrufe antwortet. Vorher test/referenz/start.sh ausführen.
set -euo pipefail
cd "$(dirname "$0")"; H=${PRUEF_HOST:-ms-s1-max}; W=/root/instant-server-test
Z=$(ssh -T -o BatchMode=yes "$H" mktemp -d "$W/wiedergabe.XXXXXX")
trap 'ssh -T -o BatchMode=yes "$H" "docker rm -f instant-wiedergabe >/dev/null 2>&1; rm -rf $Z"' EXIT
tar -C . -cf - erzeugen.py -C ../../../stream/testdata $(cd ../../../stream/testdata && ls DeviceProfile-*.json) | ssh -T -o BatchMode=yes "$H" "tar -xf - -C $Z"
ssh -T -o BatchMode=yes "$H" "python3 $Z/erzeugen.py $W/ref $W/medien $Z"
scp -q -o BatchMode=yes "$H:$Z/original.tar.gz" original.tar.gz
ls -la original.tar.gz
