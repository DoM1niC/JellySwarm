# JellySwarm

Der Jellyfin-Server von 3DNS, neu geschrieben in Go (Programmname `instant-server`). Er ist ein Ersatz an Ort und Stelle für Jellyfin **12.4**: gleiche Schnittstelle, gleiche
`jellyfin.db`, gleiche Einstellungen, gleiche Kennungen. Clients, Anmeldungen und Fortschritte bleiben beim Wechsel erhalten, und das Original kann
mit denselben Daten jederzeit wieder übernehmen.

## Zusätzlich zum Original
- **LDAP und SSO (OpenID Connect) eingebaut.** Gelesen werden die vorhandenen `LDAP-Auth.xml` und `SSO-Auth.xml`, die Einstellungsseiten sind dieselben.
- **Anbieter zum Erkennen** von Filmen, Serien und Musik: TMDb, OMDb, TVDB, TVmaze, AniList, Fanart.tv, MusicBrainz und TheAudioDB, je Bibliothek
  wählbar; dazu NFO-Dateien.
- **Verbundene Server** (Dashboard → Plugins → Verbundene Server): Bibliotheken anderer Jellyfin-Server erscheinen hier als eigene. Der Client holt den
  Titel direkt vom anderen Server, wenn der erreichbar ist, sonst durch diesen (Modus automatisch, direkt oder Proxy). Direkt bei einer Umwandlung geht es nur, wenn
  dort ebenfalls JellySwarm läuft; die Gegenseite gibt dann eine Karte aus, die nur für einen Titel und zwölf Stunden gilt.
- **Beliebig viele Server mit einem Schlüssel verbinden**, siehe unten.
- **PostgreSQL** statt SQLite, siehe unten.

## Server verbinden
Dashboard → Plugins → Verbundene Server:
1. Auf einem Server „Schlüssel erstellen“ (gültig 1 Stunde bis 30 Tage, jederzeit zurückziehbar).
2. Denselben Schlüssel auf allen anderen Servern unter „Schlüssel einlösen“ eintragen.

Danach sieht jeder Server die Bibliotheken aller anderen, auch untereinander. War einer beim Beitritt nicht erreichbar, holt der Abgleich (alle 30 Minuten) das nach.
- Beide Seiten weisen sich gegenseitig aus. Das Geheimnis im Schlüssel geht nie über die Leitung; ausgetauschte Zugänge sind damit verschlüsselt und an die eine Anfrage gebunden.
- Jede Verbindung bekommt auf jeder Seite ein eigenes Konto „Server …“ ohne Verwaltungsrechte. Es sieht nur die freigegebenen eigenen Bibliotheken, nie die eines dritten Servers;
  ändern lässt sich das in der Benutzerverwaltung.
- „Trennen“ wirkt auf beiden Seiten und bleibt, bis jemand einen neuen Schlüssel einlöst. Einen Schlüssel zurückzuziehen, trennt bestehende Verbindungen nicht.
- Ein Original-Jellyfin versteht keine Schlüssel und wird mit Benutzer und Passwort verbunden.

Zwischen Servern über das Internet nur `https://` verwenden: Nach dem Verbinden steht der Zugang wie bei jedem Jellyfin-Client in den Anfragen.

## Installieren
Bei jedem Push auf `main` entsteht der Stand „nightly“ neu und ersetzt den vorigen, für x64 und arm64:
- **Docker:** `git.3dns.eu/dom1nic/jellyswarm:nightly` statt `jellyfin/jellyfin:12.4`, sonst bleibt alles gleich.
- **Ohne Docker:** das Programm aus dem Release [nightly](https://git.3dns.eu/dom1nic/JellySwarm/releases/tag/nightly). Dazu gehören `jellyfin-ffmpeg` und `jellyfin-web` (`--ffmpeg`, `--webdir`).

## Starten
Wie das Original: gleiche Schalter (`--datadir`, `--configdir` …) und Umgebungsvariablen (`JELLYFIN_DATA_DIR` …). Das `Dockerfile` setzt auf `jellyfin/jellyfin:12.4` auf und
übernimmt dessen ffmpeg und Grafiktreiber. Zusätzlich:

| Variable | Bedeutung |
|---|---|
| `INSTANT_DATABASE_URL` | `postgres://…` statt `jellyfin.db` |
| `INSTANT_LOG_LEVEL` | `debug`, `info`, `warn`, `error` |
| `INSTANT_SLOW_QUERY` | Abfragen ab dieser Dauer protokollieren, z. B. `50ms` |

**Umzug auf PostgreSQL:** im Dashboard eine Sicherung anlegen, dann den Server einmal mit `INSTANT_DATABASE_URL=…` und `--restore-archive <zip>` starten. Die SQLite-Datei bleibt liegen.
Zurück zum Original geht es danach nur noch mit dem Stand der SQLite-Datei.

## Entwickeln
Gebaut und getestet wird auf `ms-s1-max` in Wegwerf-Containern:

| Befehl | Zweck |
|---|---|
| `scripts/fern.sh go test ./internal/dto` | einzelner Befehl |
| `scripts/teile.sh './internal/api' './internal/store'` | mehrere Prüfungen gleichzeitig, zeigt nur das Nötige |
| `scripts/pg.sh ./internal/db ./internal/store` | Tests gegen PostgreSQL |
| `scripts/binaer.sh <ziel>` / `scripts/abbild.sh` | Programm bzw. Abbild bauen |
| `test/referenz/start.sh` | echter Jellyfin 12.4 mit Test-Mediathek; Voraussetzung für `verbund/start.sh`, `rechte` und `rueckweg` |
| `test/verbund/start.sh` | verbindet einen Instant Server mit dem Original |
| `test/verbund/schluessel.sh` | verbindet drei Instant Server mit einem Schlüssel (`PG=1`: mit PostgreSQL); braucht nur `scripts/abbild.sh` und die Test-Mediathek |
| `test/rechte/start.sh` | vergleicht die Zugriffsrechte aller Routen mit dem Original |
| `test/rueckweg/start.sh` | prüft, dass das Original die Daten danach übernehmen kann |

## Ausrollen auf dem NAS
`scripts/nas.sh` baut, überträgt und stellt um, sobald niemand mehr schaut (`scripts/nas.sh vorbereiten` legt nur das Abbild bereit). Vorher werden Datenbank und Einstellungen nach
`/opt/jellyfin/backup-vor-instant-…` gesichert; stimmt danach etwas nicht, kommt der alte Stand von selbst zurück. Verlauf: `/var/log/jellyfin-instant.log`.
Alte Sicherungen (je etwa 600 MB) räumt niemand weg.

Zurück zum Original, auf dem NAS:
- `/opt/jellyfin/instant/zurueck.sh` – Daten bleiben, auch die Fortschritte seit der Umstellung
- `/opt/jellyfin/instant/zurueck.sh /opt/jellyfin/backup-vor-instant-…` – mit dem Stand der Sicherung

## Was fehlt
Live-TV-Empfänger, Installation von Plugins (.NET-Plugins laufen nicht; Trakt und Webhook daher ohne Funktion), SAML, Swagger-Seiten, Metriken, Metadaten aus OPF/ComicInfo/EPUB,
EXIF-Angaben, Anlegen fehlender Folgen, ListenBrainz. Nicht getestet: DVD-/Blu-ray-Ordner, HEIC.
