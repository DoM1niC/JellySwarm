#!/bin/bash
# Ersetzt die Dateien am Release „nightly“ (für .gitea/workflows/programme.yml):
#   scripts/programme-hochladen.sh <Ordner>
# Umgebung: SERVER, REPO, SHA, TOKEN oder AUTO_TOKEN; braucht jq
set -euo pipefail
cd "$1"
API="$SERVER/api/v1/repos/$REPO/releases"
# Das Token steht nie in einer Ausgabe (kein `set -x` in diesem Skript) und nie in der Befehlszeile von curl, die auf dem Rechner jeder lesen kann:
# printf gehört zur Shell, curl bekommt die Kopfzeile als Datei.
kopf() { printf 'header = "Authorization: token %s"\n' "${TOKEN:-$AUTO_TOKEN}"; }
api() { local art=$1 pfad=$2; shift 2; curl -sSf --retry 2 -X "$art" -K <(kopf) "$@" "$API$pfad"; }
json() { api "$1" "$2" -H 'Content-Type: application/json' -d @-; }

sha256sum -- * > SHA256SUMS
git -C "$OLDPWD" push -q -f origin "$SHA:refs/tags/nightly"
TEXT="Der Server für Linux ohne Docker, aus Commit ${SHA:0:8}: entpacken und \`instant-server\` starten, siehe [README]($SERVER/$REPO/src/branch/main/README.de.md). Braucht jellyfin-ffmpeg und jellyfin-web. Entsteht bei jedem Push auf main neu."
angaben() { jq -n --arg t "$TEXT" '{tag_name: "nightly", name: "Nightly", body: $t, draft: false, prerelease: true}'; }
R=$(api GET /tags/nightly 2>/dev/null) || R=$(angaben | json POST '')
ID=$(jq .id <<<"$R")
for f in *; do
  for alt in $(jq --arg n "$f" '.assets[]? | select(.name == $n) | .id' <<<"$R"); do api DELETE "/$ID/assets/$alt"; done
  api POST "/$ID/assets?name=$f" -F "attachment=@$f" >/dev/null
  echo "hochgeladen: $f"
done
angaben | json PATCH "/$ID" >/dev/null
