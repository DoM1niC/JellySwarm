#!/bin/bash
# umstellen.sh <abbild>: wartet, bis niemand mehr schaut, sichert Datenbank und Einstellungen, wechselt den Container auf das Abbild
# (er heißt danach „jellyswarm“) und prüft ihn. Stimmt etwas nicht, kommt der alte Stand samt Daten zurück;
# geht alles gut, wird die Sicherung gleich wieder gelöscht. Wartet schon eine Umstellung, löst
# diese sie ab. Mit SOFORT=1 wird nicht gewartet, laufende Wiedergaben brechen kurz ab.
set -u
cd "$(dirname "$0")" && . ./gemeinsam.sh
NEU=${1:?Abbild fehlt}
docker image inspect "$NEU" >/dev/null 2>&1 || { log "Abbild $NEU fehlt — nichts geändert"; exit 1; }
SPERRE=/run/$(basename "$DIR")-instant.lock; WARTET=/run/$(basename "$DIR")-instant.wartet
exec 9>"$SPERRE"
# Wer die Datei mit der Nummer wegnimmt, darf handeln: hier der Neue, unten der Wartende selbst. So trifft es nie eine, die schon umstellt.
if mv "$WARTET" "$WARTET.$$" 2>/dev/null; then kill "$(cat "$WARTET.$$")" 2>/dev/null; rm -f "$WARTET.$$"; fi
flock -w 5 9 || { log "Umstellung läuft schon"; exit 1; }
VORNAME=$NAME; ALT=$(sed -nE 's/^    image: (.*)$/\1/p' "$YML"); SICHER=$DIR/backup-vor-instant-$(date +%Y%m%d-%H%M%S)
[ "$(df --output=avail -k "$DIR" | tail -1)" -gt 6000000 ] || { log "Zu wenig Platz für die Sicherung — nichts geändert"; exit 1; }

log "Umstellung $ALT → $NEU $([ -n "${SOFORT:-}" ] && echo "beginnt sofort" || echo "wartet, bis niemand mehr schaut")"
echo $$ >"$WARTET"
ENDE=$(($(date +%s) + 24 * 3600)); frei=0
while [ -z "${SOFORT:-}" ] && [ "$frei" -lt 2 ]; do
  [ "$(date +%s)" -lt "$ENDE" ] || { rm -f "$WARTET"; log "24 Stunden ohne freie Minute — abgebrochen, nichts geändert"; exit 1; }
  if active; then frei=0; else frei=$((frei + 1)); fi
  [ "$frei" -lt 2 ] && sleep "${PAUSE:-60}" 9>&- # ohne die Sperre, sonst bliebe sie nach einem Abbruch noch eine Minute
done
rm "$WARTET" 2>/dev/null || exit 1 # inzwischen abgelöst
VORHER=$(bestand) || { log "Bestand vorher nicht lesbar — abgebrochen, nichts geändert"; exit 1; }
log "frei — $VORHER"

zurueck() {
  log "FEHLER: $1 — alter Stand kommt zurück"
  docker logs --tail 60 "$NAME" >>"$LOG" 2>&1
  stoppen; [ -e "$SICHER/fertig" ] && { daten_zurueck "$SICHER" || log "ACHTUNG: Daten aus $SICHER nicht zurückgespielt"; }
  [ "$NAME" = "$VORNAME" ] || umbenennen "$VORNAME" || log "ACHTUNG: Der Container heißt nicht wieder $VORNAME"
  abbild_setzen "$ALT"; starten
  if healthy; then log "alter Stand läuft wieder: $(bestand)"; else log "ACHTUNG: JellySwarm nach dem Rückweg nicht gesund"; fi
  exit 1
}

stoppen || zurueck "Stoppen fehlgeschlagen"
umask 077
mkdir -p "$SICHER"/{db,data_stable} && cp -a "$DATA"/data/jellyfin.db* "$SICHER/db/" && cp -a "$DIR/config" "$SICHER/config" && cp -a "$YML" "$SICHER/" &&
  (cd "$DATA" && cp -a root plugins playlists system.xml migrations.xml "$SICHER/data_stable/") || zurueck "Sicherung fehlgeschlagen"
[ "$(sqlite3 "file:$SICHER/db/jellyfin.db?mode=ro" 'pragma quick_check')" = ok ] || zurueck "Sicherung der Datenbank beschädigt"
touch "$SICHER/fertig"; log "gesichert in $SICHER ($(du -sh "$SICHER" | cut -f1))"

umbenennen jellyswarm || zurueck "Container ließ sich nicht umbenennen"
abbild_setzen "$NEU" || zurueck "Abbild in docker-compose.yml nicht gesetzt"
starten || zurueck "Container ließ sich nicht starten"
healthy || zurueck "wird nicht gesund"
NACHHER=$(bestand) || zurueck "Bestand nicht lesbar"
[ "$VORHER" = "$NACHHER" ] || zurueck "Bestand anders: $NACHHER"
[ "$(docker inspect -f '{{.Config.Image}}' "$NAME")" = "$NEU" ] || zurueck "falsches Abbild"
curl -fsS -m 10 -o /dev/null "$URL/web/" || zurueck "Weboberfläche fehlt"
api '/Items?Recursive=true&IncludeItemTypes=Movie&Limit=5&SortBy=Random&Fields=MediaSources' 20 | grep -q '"MediaSources":\[{' || zurueck "Filme ohne Medienangaben"
docker exec "$NAME" test -w "$(sed -nE 's#.*<TranscodingTempPath>(.*)</TranscodingTempPath>.*#\1#p' "$DIR/config/encoding.xml")" || zurueck "Transcode-Ordner nicht beschreibbar"
rm -rf -- "$SICHER" # galt nur dem Wechsel
log "fertig: $NEU läuft — $NACHHER; zurück mit $PWD/zurueck.sh"
