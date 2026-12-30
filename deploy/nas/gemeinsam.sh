# Gemeinsames für umstellen.sh und zurueck.sh (läuft auf dem NAS als root)
# Ordner, Port, Protokoll und Schlüssel sind nur zum Proben mit einer Kopie einstellbar
DIR=${DIR:-/opt/jellyfin}
URL=http://127.0.0.1:${PORT:-8096}
DATA=$DIR/data_stable
YML=$DIR/docker-compose.yml
NAME=$(sed -nE 's/^    container_name: ([a-z]+)$/\1/p' "$YML") # Dienst und Container heißen gleich
[ -n "$NAME" ] || { echo "Kein container_name in $YML"; exit 1; }
LOG=${LOG:-/var/log/jellyfin-instant.log}
ORIGINAL=jellyfin/jellyfin:12.4

log() { echo "$(date '+%F %T') $*" | tee -a "$LOG"; }

# Schlüssel des Frontends; steht nie im Protokoll und nie in einer Prozessliste (curl liest ihn von der Standardeingabe)
KEY=${KEY:-$(python3 -I -c 'import json; print(json.load(open("/opt/warez_frontend/config.json"))["jellyfin"]["apiKey"])')}
api() { printf 'header = "Authorization: MediaBrowser Token=\\"%s\\""\n' "$KEY" | curl -fsS -m "${2:-10}" -K - "$URL$1"; }

# 0 = jemand schaut (ffmpeg läuft oder eine Sitzung hat sich in den letzten 5 Minuten mit laufendem Titel gemeldet), 1 = frei
active() {
  docker top "$NAME" -o pid,args 2>/dev/null | grep -q '[/]ffmpeg ' && return 0
  api /Sessions 2>/dev/null | python3 -I -c '
import sys, json, datetime
try: sessions = json.load(sys.stdin)
except Exception: sys.exit(0)
now = datetime.datetime.now(datetime.timezone.utc)
for s in sessions:
    if not s.get("NowPlayingItem"): continue
    try: t = datetime.datetime.fromisoformat((s.get("LastPlaybackCheckIn") or "")[:19]).replace(tzinfo=datetime.timezone.utc)
    except ValueError: sys.exit(0)
    if (now - t).total_seconds() < 300: sys.exit(0)
sys.exit(1)'
}

healthy() {
  for _ in $(seq 90); do
    [ "$(curl -s -m 5 "$URL/health")" = Healthy ] && return 0
    sleep 2
  done
  return 1
}

# Zahlen, die vor und nach dem Wechsel gleich sein müssen
bestand() {
  { api /Items/Counts 60 && api /Users 60 && api /System/Info/Public; } | python3 -I -c '
import sys, json
d, l, t = json.JSONDecoder(), [], sys.stdin.read()
while t.strip():
    v, n = d.raw_decode(t.lstrip()); t = t.lstrip()[n:]; l.append(v)
z, u, i = l
print("Filme", z["MovieCount"], "Serien", z["SeriesCount"], "Folgen", z["EpisodeCount"], "Benutzer", len(u), "Server", i["Id"], i["Version"])'
}

abbild_setzen() { sed -i -E "s#^(    image: ).*#\1$1#" "$YML" && grep -qx "    image: $1" "$YML"; }
starten() { (cd "$DIR" && docker compose up -d --force-recreate "$NAME") >>"$LOG" 2>&1; }
stoppen() { (cd "$DIR" && docker compose stop -t 60 "$NAME") >>"$LOG" 2>&1; }

# benennt Dienst und Container um; der alte Container muss stehen. Projekt und Netz bleiben: An dessen Adressen hängen die „Bekannten Proxys“.
umbenennen() {
  [ "$NAME" = "$1" ] && return
  (cd "$DIR" && docker compose rm -f "$NAME") >>"$LOG" 2>&1 &&
    sed -i -E "s/^  $NAME:\$/  $1:/; s/^(    container_name: )$NAME\$/\1$1/" "$YML" &&
    grep -qx "  $1:" "$YML" && grep -qx "    container_name: $1" "$YML" && NAME=$1
}

# Daten aus einer Sicherung zurückholen (Server muss stehen)
daten_zurueck() {
  rm -f "$DATA"/data/jellyfin.db "$DATA"/data/jellyfin.db-wal "$DATA"/data/jellyfin.db-shm &&
    cp -a "$1"/db/. "$DATA"/data/ && cp -a "$1"/config/. "$DIR"/config/ && cp -a "$1"/data_stable/. "$DATA"/
}
