#!/usr/bin/env bash
# Rollt den gepushten Stand auf dem NAS aus: nas.sh [vorbereiten]
# Genommen wird das fertige Abbild aus der Registry, und nur, wenn es zum Commit hier gehört.
# Gewechselt wird erst, wenn niemand schaut, mit SOFORT=1 gleich (laufende Wiedergaben brechen dann kurz ab); Verlauf auf dem NAS in /var/log/jellyfin-instant.log, zurück mit /opt/jellyfin/instant/zurueck.sh.
set -euo pipefail
cd "$(dirname "$0")/.."; H=${NAS_HOST:-nas}; A=jellyswarm:12.4-$(date +%Y%m%d-%H%M)
Q=${QUELLE:-git.3dns.eu/dom1nic/jellyswarm:nightly}; S=$(git rev-parse HEAD)
[ -z "$(git status --porcelain)" ] || { echo "Es gibt ungespeicherte Änderungen; ausgerollt wird nur, was im Abbild steckt." >&2; exit 1; }
tar -C deploy/nas -czf - . | ssh -o BatchMode=yes "$H" "set -e; mkdir -p /opt/jellyfin/instant; cd /opt/jellyfin/instant; tar --no-same-owner -xzf -; chmod 755 *.sh; bash -n umstellen.sh zurueck.sh; rm -f Dockerfile instant-server
docker pull -q $Q >/dev/null; ist=\$(docker inspect -f '{{index .Config.Labels \"org.opencontainers.image.revision\"}}' $Q)
[ \"\$ist\" = $S ] || { echo \"Das Abbild gehört zu \${ist:0:8}, hier ist ${S:0:8}: Workflow „image“ abwarten oder erst pushen.\" >&2; exit 1; }
docker tag $Q $A; docker rmi $Q >/dev/null; [ '${1:-}' = vorbereiten ] || { ${SOFORT:+SOFORT=1 }setsid nohup ./umstellen.sh $A >/dev/null 2>&1 </dev/null & }; echo $A"
