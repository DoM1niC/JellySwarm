#!/bin/bash
# zurueck.sh                 → sofort zurück zum Original; Daten bleiben (auch Fortschritte seit der Umstellung), das Original kann sie lesen
# zurueck.sh <sicherung>     → dazu Datenbank und Einstellungen aus /opt/jellyfin/backup-vor-instant-… einspielen
set -u
cd "$(dirname "$0")" && . ./gemeinsam.sh
S=${1:-}
[ -z "$S" ] || [ -e "$S/fertig" ] || { echo "Keine vollständige Sicherung: $S"; exit 1; }
# Das Original liegt nicht mehr auf dem NAS. Erst holen, dann stoppen: Ohne Netz bliebe der Server sonst stehen.
docker image inspect "$ORIGINAL" >/dev/null 2>&1 || docker pull -q "$ORIGINAL" >/dev/null || { log "$ORIGINAL lässt sich nicht laden — nichts geändert"; exit 1; }
log "Rückweg zu $ORIGINAL${S:+ mit Daten aus $S}"
stoppen || { log "Stoppen fehlgeschlagen"; exit 1; }
[ -z "$S" ] || daten_zurueck "$S" || { log "ACHTUNG: Einspielen fehlgeschlagen, Server steht"; exit 1; }
abbild_setzen "$ORIGINAL" && starten && healthy && log "Original läuft: $(bestand)" || { log "ACHTUNG: Original nicht gesund"; exit 1; }
