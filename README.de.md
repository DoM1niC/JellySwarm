# JellySwarm

[English](README.md) · **Deutsch**

Der Jellyfin-Server von 3DNS, neu geschrieben in Go. Er ist ein Ersatz an Ort und Stelle für Jellyfin **12.4**: gleiche Schnittstelle, gleiche
`jellyfin.db`, gleiche Einstellungen, gleiche Kennungen. Clients, Anmeldungen und Fortschritte bleiben beim Wechsel erhalten, und das Original kann
mit denselben Daten jederzeit wieder übernehmen. [So geht der Wechsel.](MIGRATION.de.md)

JellySwarm beruht auf [Jellyfin](https://jellyfin.org) und wäre ohne die Arbeit der [Mitwirkenden](#credits-und-lizenz) dort nicht möglich. Danke!

## Download
Alle Dateien liegen auf [git.3dns.eu](https://git.3dns.eu/dom1nic). Die Links führen immer zum neuesten Stand.

**Server**

| System | Download |
|---|---|
| Docker (x64 und arm64) | `docker pull git.3dns.eu/dom1nic/jellyswarm:nightly` · [Seite des Abbilds](https://git.3dns.eu/dom1nic/-/packages/container/jellyswarm/nightly) |
| Linux ohne Docker | [x64](https://git.3dns.eu/dom1nic/JellySwarm/releases/download/nightly/jellyswarm-linux-x64.tar.gz) · [arm64](https://git.3dns.eu/dom1nic/JellySwarm/releases/download/nightly/jellyswarm-linux-arm64.tar.gz) · [Prüfsummen](https://git.3dns.eu/dom1nic/JellySwarm/releases/download/nightly/SHA256SUMS) |

Wie man ihn einrichtet, steht unter [Installieren](#installieren); wer schon Jellyfin hat, liest [So geht der Wechsel](MIGRATION.de.md).

**Apps**

| Gerät | Download |
|---|---|
| Android, Android TV und Google TV | [JellySwarm.apk](https://git.3dns.eu/dom1nic/JellySwarm_android/releases/download/nightly/JellySwarm.apk) |
| Windows | [x64](https://git.3dns.eu/dom1nic/JellySwarm_webclient/releases/download/nightly/JellySwarm-windows-x64.exe) · [arm64](https://git.3dns.eu/dom1nic/JellySwarm_webclient/releases/download/nightly/JellySwarm-windows-arm64.exe) |
| macOS | [Apple-Chip](https://git.3dns.eu/dom1nic/JellySwarm_webclient/releases/download/nightly/JellySwarm-mac-arm64.zip) · [Intel](https://git.3dns.eu/dom1nic/JellySwarm_webclient/releases/download/nightly/JellySwarm-mac-x64.zip) |
| Linux, AppImage | [x64](https://git.3dns.eu/dom1nic/JellySwarm_webclient/releases/download/nightly/JellySwarm-linux-x64.AppImage) · [arm64](https://git.3dns.eu/dom1nic/JellySwarm_webclient/releases/download/nightly/JellySwarm-linux-arm64.AppImage) |
| Debian und Ubuntu | [x64](https://git.3dns.eu/dom1nic/JellySwarm_webclient/releases/download/nightly/JellySwarm-linux-x64.deb) · [arm64](https://git.3dns.eu/dom1nic/JellySwarm_webclient/releases/download/nightly/JellySwarm-linux-arm64.deb) |
| Arch Linux | [x64](https://git.3dns.eu/dom1nic/JellySwarm_webclient/releases/download/nightly/JellySwarm-linux-x64.pacman) · [arm64](https://git.3dns.eu/dom1nic/JellySwarm_webclient/releases/download/nightly/JellySwarm-linux-arm64.pacman) |

x64 ist der gewöhnliche PC, arm64 sind Rechner mit Snapdragon oder Raspberry Pi. Alle Dateien im Überblick: [Server](https://git.3dns.eu/dom1nic/JellySwarm/releases/tag/nightly), [Desktop-Apps](https://git.3dns.eu/dom1nic/JellySwarm_webclient/releases/tag/nightly), [Android](https://git.3dns.eu/dom1nic/JellySwarm_android/releases/tag/nightly).

## Zusätzlich zum Original
- **LDAP und SSO (OpenID Connect) eingebaut.** Gelesen werden die vorhandenen `LDAP-Auth.xml` und `SSO-Auth.xml`, die Einstellungsseiten sind dieselben.
- **Anbieter zum Erkennen** von Filmen, Serien und Musik: TMDb, OMDb, TVDB, TVmaze, AniList, Fanart.tv, MusicBrainz und TheAudioDB, je Bibliothek
  wählbar; dazu NFO-Dateien.
- **Verbundene Server** (Dashboard → Plugins → Verbundene Server): Bibliotheken anderer Jellyfin-Server erscheinen hier als eigene. Der Client holt den
  Titel direkt vom anderen Server, wenn der erreichbar ist, sonst durch diesen (Modus automatisch, direkt oder Proxy). Direkt bei einer Umwandlung geht es nur, wenn
  dort ebenfalls JellySwarm läuft; die Gegenseite gibt dann eine Karte aus, die nur für einen Titel und zwölf Stunden gilt.
- **Beliebig viele Server mit einem Schlüssel verbinden**, siehe unten.
- **Verwaltung und Statistik unter `/admin`**, siehe unten.
- **Anzeigenamen aus LDAP und SSO:** Benutzer erscheinen mit vollem Namen (`displayName` bzw. `name`), angemeldet wird sich weiter mit dem Benutzernamen. Unter `/admin/users` lässt sich der Name ändern.
- **Eigene Oberfläche unter `/app`** im Stil der Apple-TV-App, dazu [Apps](#clients) für Android, Android TV, Windows, macOS und Linux.
- **Zusammen schauen (SyncPlay) übersteht Aussetzer:** Reißt bei jemandem die Verbindung ab, bleibt der Platz in der Gruppe 30 Sekunden frei. Wer später dazukommt, steigt ein, ohne dass es bei den anderen anhält (im Original hält es an). `GET /Instant/Groups`
  nennt der eigenen Oberfläche Titel, Teilnehmer und auf wen gerade gewartet wird. Die gewohnten Clients schauen unverändert mit.
- **PostgreSQL** statt SQLite, siehe unten.

## Clients
Alle Jellyfin-Apps funktionieren weiter. Dazu gibt es eigene, die JellySwarm ganz ausnutzen:

| Gerät | Client | Bekommen |
|---|---|---|
| Browser am Rechner, Handy und Tablet | [JellySwarm Web](https://git.3dns.eu/dom1nic/JellySwarm_webclient) | schon dabei: `http://<server>:8096/app/` |
| Android, Android TV und Google TV | [JellySwarm für Android](https://git.3dns.eu/dom1nic/JellySwarm_android), ohne Google-Dienste | [Download](#download), aktualisiert sich selbst |
| Windows, macOS und Linux | [JellySwarm Desktop](https://git.3dns.eu/dom1nic/JellySwarm_webclient/src/branch/main/README.de.md#desktop-app) | [Download](#download), aktualisiert sich selbst |
| iPhone, iPad, Apple TV, Samsung, LG, Roku … | [die Apps von Jellyfin](https://jellyfin.org/downloads/clients/) | im jeweiligen Store |

Dieselben Downloads stehen in der Oberfläche unter Einstellungen → Info, das eigene Gerät zuoberst. Die Desktop-Apps holen beim Start selbst die neueste Fassung (`.deb` und `.pacman` fragen vorher nach dem Passwort). Hinweise zum ersten Start (Windows und
macOS warnen, weil die Pakete kein Zertifikat tragen) stehen in der [Anleitung des Webclients](https://git.3dns.eu/dom1nic/JellySwarm_webclient/src/branch/main/README.de.md#desktop-app).

## Verwaltung und Statistik
`http://<server>:8096/admin` öffnet neben der gewohnten Weboberfläche eine zweite für Administratoren (im Dashboard unter Plugins → „Verwaltung und Statistik“).
Wer in der Weboberfläche angemeldet ist, ist es auch dort; sonst geht es mit Benutzername und Passwort (auch LDAP) oder per SSO hinein, jeweils nur für Administratoren. Jede Seite hat eine eigene Adresse, etwa `/admin/settings/network` oder `/admin/stats`.
Alle Listen lassen sich durchsuchen, filtern, sortieren und seitenweise blättern (25 bis 200 Einträge). Auswahl und Seite stehen in der Adresse und überstehen Neuladen und Lesezeichen.
Ein Rechtsklick auf einen Eintrag (am Handy ein langer Druck, auf Karten auch „⋯“) zeigt, was sich damit tun lässt, etwa ein Konto sperren oder eine Bibliothek einlesen. Mit Umschalt kommt das Menü des Browsers.
- **Übersicht:** was gerade läuft und auf welchem Weg, Auslastung, Speicherplatz, letzte Ereignisse.
- **Statistik:** welcher Film und welche Serie wie oft, wie lange und von wem gesehen wurde, ob zu Ende oder nur angebrochen und bis wohin; dazu Zeiten, Programme, Umwandlungen
  mit Grund, nie Gesehenes und CSV zum Mitnehmen.
- **Filme und Serien:** einzelne Titel suchen, auch gezielt die nicht erkannten, und dem richtigen Eintrag zuordnen, per Titel, IMDb-Kennung oder Link von TMDb, IMDb, TVDB, AniList. Angaben, Mitwirkende und Bilder lassen sich ändern
  und vor dem nächsten Einlesen schützen, auch für Staffeln und Folgen.
- **Alle Einstellungen des Servers,** die etwas bewirken: Benutzer und Rechte, Bibliotheken und Anbieter, Umwandlung, Netzwerk, LDAP, SSO, verbundene Server, Aufgaben, Protokolle,
  API-Schlüssel, Sicherungen, Neustart. Strg+K sucht darin.

Auch ohne Verwaltungsrecht gibt es für jeden Angemeldeten: die eigene Statistik (`/Instant/Me/Stats`, `/Instant/Me/History`), was neu dazugekommen ist und wie viel (`/Instant/News`,
`/Instant/News/Items`) und was auf dem Server gerade beliebt ist, ohne Namen und Zahlen (`/Instant/Popular`). Jeder sieht nur Titel, die er öffnen darf.

Als zu Ende gesehen gilt ein Titel, wenn er bis zur Marke unter Einstellungen → Wiedergabe → „Gesehen ab“ lief und mindestens 40 % davon wirklich abgespielt wurden; Vorspulen reicht also nicht.
Beim ersten Start werden frühere Wiedergaben aus dem Plugin „Playback Reporting“ und dem Aktivitätsprotokoll übernommen. Die Aufzeichnung lässt sich abschalten, je Benutzer auslassen,
zeitlich begrenzen und löschen (Einstellungen → Statistik). Sie liegt in der eigenen Tabelle `InstantPlaybacks`, das Original übergeht sie.

![Statistik in der Verwaltung](docs/statistik.webp)

## Live-TV
Sender kommen aus M3U-Listen (Adresse oder Datei) und von HDHomeRun-Geräten, das Programm aus XMLTV (auch gzip). Eingerichtet wird beides unter `/admin/livetv`, dort lässt sich auch zuordnen, welcher Sender welches Programm bekommt;
Aufnahmeordner, Vor- und Nachlauf stehen unter `/admin/settings/livetv`. `livetv.xml`, `timers.json`, `seriestimers.json` und die Einträge in der Datenbank sind dieselben wie beim Original.
Mehrere Zuschauer eines Senders teilen sich einen Strom, auch mit einer Aufnahme. Adressen von Anbietern (oft mit Zugangsdaten) sehen nur Administratoren, Clients spielen immer über diesen Server.
Von HLS-Sendern holt der Server nur die beste Bildgröße und ihren Ton. Das Einschalten dauert so ein bis zwei Sekunden; „In Echtzeit einlesen“ ist für echte Sender nicht nötig.
Sehen darf Live-TV, wer das Recht dazu hat; Aufnehmen ist ein eigenes Recht. Beides lässt sich unter `/admin/users` mit „Mehrere auswählen“ für viele Konten auf einmal setzen.
Aufnahmen gehören in einen eigenen Ordner, nicht in eine vorhandene Serienbibliothek: Die Regel „nur die letzten n Folgen behalten“ löscht wie beim Original ältere Folgen im ganzen Ordner der Serie.

## Problemmeldungen
In der neuen Oberfläche hat jeder Titel im Menü „…“ den Punkt „Problem melden“ (Bild, Ton, Untertitel, Wiedergabe, Angaben, fehlende Folge, Anderes), im Abspieler steht die laufende Stelle gleich dabei. Unter
`/admin/reports` lassen sich Meldungen filtern, beantworten und erledigen; wie viele offen sind, steht im Menü. Antwort und Stand liest der Benutzer unter Einstellungen → Meldungen. Über die Schnittstelle:
`/Instant/Me/Reports` (eigene) und `/Instant/Reports` (alle, nur Verwaltung). Gespeichert wird in der eigenen Tabelle `InstantReports`.

![Eine Meldung bearbeiten](docs/meldung.webp)

## Neue Oberfläche und Desktop-App
Die eigene Oberfläche (`/app/`) ist überall dabei, im Docker-Abbild wie in den Paketen, und öffnet sich nach der Einrichtung von selbst. Wer lieber die gewohnte von Jellyfin hat, stellt das unter `/admin/settings/branding`
um („Die Adresse des Servers öffnet“). Mit „Neue Oberfläche“ (Vorgabe) führen dort auch Lesezeichen und geteilte Links auf `/web/` hin: Sie öffnen denselben Titel, und wer im Browser angemeldet war, bleibt es (über Quick Connect). Die Jellyfin-Apps, die `/web/`
in ihr eigenes Fenster laden (Android, iPhone, Windows, Mac, Linux, Xbox, LG), bekommen weiter die gewohnte Oberfläche; im Browser geht das mit `/web/?classic=1`. Mit „Nur die neue Oberfläche“ ist im Browser auch das gesperrt; alte Adressen führen
immer zur passenden Seite der neuen.
Teilt jemand die Adresse in einem Messenger, zeigt die Vorschau Namen, Beschreibung und ein Bild des Servers (`/app/og.jpg`; mit eingeschaltetem Startbild liegt dieses darunter). Der Name steht auch im Titel des
Browserfensters. Beschreibung und Bild: `/admin/settings/branding`, „Linkvorschau“. Titel aus der Mediathek verrät die Vorschau nie.
Ihre Dateien liegen im Ordner `jellyswarm-web` neben dem Programm (anderer Ort: `JELLYSWARM_APP_DIR` oder `--appdir`). Quelltext und die Apps für Windows, macOS und
Linux (x64 und arm64): [JellySwarm_webclient](https://git.3dns.eu/dom1nic/JellySwarm_webclient).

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
**Du hast schon Jellyfin?** [Von Jellyfin zu JellySwarm wechseln](MIGRATION.de.md) führt in vier Schritten hin und bei Bedarf wieder zurück.

**Neu anfangen mit Docker**, die neue Oberfläche ist dabei:
```bash
docker run -d --name jellyswarm --hostname jellyswarm --restart unless-stopped -p 8096:8096 \
  -v ./config:/config -v ./cache:/cache -v /srv/medien:/medien:ro git.3dns.eu/dom1nic/jellyswarm:nightly
```
Danach `http://<server>:8096` öffnen und einrichten. Mit Compose, Caddy und Zertifikat: die Vorlage `compose.yaml` unten.

Bei jedem Push auf `main` entsteht der Stand „nightly“ neu und ersetzt den vorigen, für **x64 und arm64**:
- **Docker:** `git.3dns.eu/dom1nic/jellyswarm:nightly` statt `jellyfin/jellyfin:12.4`, Ordner und Port bleiben gleich. Docker wählt die passende Plattform selbst.
- **Ohne Docker:** `jellyswarm-linux-x64.tar.gz` oder `jellyswarm-linux-arm64.tar.gz` aus dem Release [nightly](https://git.3dns.eu/dom1nic/JellySwarm/releases/tag/nightly).
  Dazu gehören `jellyfin-ffmpeg` und `jellyfin-web` (`--ffmpeg`, `--webdir`), für Logos im SVG-Format `rsvg-convert` (Paket `librsvg2-bin`).

Vorlagen in [`deploy/beispiele`](deploy/beispiele):

| Datei | Zweck |
|---|---|
| `compose.yaml`, `.env.beispiel` | JellySwarm mit Caddy davor, Zertifikat inbegriffen |
| `compose.postgres.yaml` | dazu PostgreSQL |
| `Caddyfile` | Caddy, im Container wie direkt auf dem Rechner |
| `nginx.conf` | nginx |
| `jellyswarm.conf` | JellySwarm im Dienst des Debian- oder Ubuntu-Pakets `jellyfin`; Löschen der Datei führt zurück zum Original |
| `jellyswarm.service` | eigener systemd-Dienst ohne dieses Paket |

Hinter Caddy oder nginx gehört dessen Adresse unter `/admin/settings/network` in „Bekannte Proxys“ (danach neu starten). Sonst hält der Server alle Zugriffe für solche des Proxys, und
Regeln für Heimnetz und Internet greifen falsch; im Protokoll steht dann ein Hinweis. Adressen aus dem Internet weist der Server nach 20 falschen Anmeldungen für höchstens
fünf Minuten ab. Caddyfile und nginx.conf zeigen auch, wie `/admin` nur aus dem Heimnetz erreichbar ist.

## Starten
Wie das Original: gleiche Schalter (`--datadir`, `--configdir` …) und Umgebungsvariablen (`JELLYFIN_DATA_DIR` …). Jede davon gilt auch mit
`JELLYSWARM_` am Anfang; steht beides da, geht dieser Name vor. Wer sich den Rückweg offenhalten will, bleibt bei `JELLYFIN_`, denn nur das versteht auch das Original. Das `Dockerfile` übernimmt aus
`jellyfin/jellyfin:12.4` ffmpeg, Grafiktreiber, Schriften und die alte Oberfläche, nicht aber den .NET-Server. Zusätzlich:

| Variable | Bedeutung |
|---|---|
| `JELLYSWARM_DATABASE_URL` | `postgres://…` statt `jellyfin.db` |
| `JELLYSWARM_APP_DIR` | Ordner der eigenen Oberfläche, sonst `jellyswarm-web` neben dem Programm |
| `JELLYSWARM_LOG_LEVEL` | `debug`, `info`, `warn`, `error` |
| `JELLYSWARM_SLOW_QUERY` | Abfragen ab dieser Dauer protokollieren, z. B. `50ms` |

Die früheren Namen dieser vier (`INSTANT_…`) gelten weiter.

**Umzug auf PostgreSQL:** im Dashboard eine Sicherung anlegen, dann den Server einmal mit `JELLYSWARM_DATABASE_URL=…` und `--restore-archive <zip>` starten. Die SQLite-Datei bleibt liegen.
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
`scripts/nas.sh` holt das fertige Abbild aus der Registry (es muss zum aktuellen Commit gehören) und stellt um, sobald niemand mehr schaut (`scripts/nas.sh vorbereiten` legt nur das Abbild bereit; danach auf dem NAS `SOFORT=1 ./umstellen.sh <abbild>`, wenn es nicht warten soll). Eine neuere Umstellung löst eine noch wartende ab. Der Container heißt `jellyswarm`; der Ordner bleibt `/opt/jellyfin`, weil seine Pfade in der Datenbank stehen. Für den Wechsel werden Datenbank und Einstellungen nach
`/opt/jellyfin/backup-vor-instant-…` gesichert: Stimmt danach etwas nicht, kommt der alte Stand von selbst zurück, sonst wird die Sicherung gleich gelöscht. Verlauf: `/var/log/jellyfin-instant.log`.

Zurück zum Original: auf dem NAS `/opt/jellyfin/instant/zurueck.sh`. Das Abbild `jellyfin/jellyfin:12.4` wird dabei geladen, die Daten bleiben, auch die Fortschritte seit der Umstellung.

## Was fehlt
Schedules Direct und Suche nach HDHomeRun-Geräten ohne HTTP, Installation von Plugins (.NET-Plugins laufen nicht; Trakt und Webhook daher ohne Funktion), SAML, Swagger-Seiten, Metriken, Metadaten aus OPF/ComicInfo/EPUB,
EXIF-Angaben, Anlegen fehlender Folgen, ListenBrainz. Nicht getestet: DVD-/Blu-ray-Ordner, HEIC.

## Credits und Lizenz
JellySwarm ist ein abgeleitetes Werk von [**Jellyfin**](https://github.com/jellyfin/jellyfin), dem freien Mediensystem, das selbst auf Emby 3.5.2 zurückgeht. Der Server wurde im Dezember 2026 in Go neu geschrieben, Vorlage war der
Quelltext der [Version 12.4](https://github.com/jellyfin/jellyfin/tree/v12.4). Das Verdienst am Original gebührt dem Jellyfin-Team und [allen, die daran mitgewirkt haben](https://github.com/jellyfin/jellyfin/blob/v12.4/CONTRIBUTORS.md).

| Woher | Was JellySwarm davon nutzt |
|---|---|
| [Jellyfin Server](https://github.com/jellyfin/jellyfin) (GPL-2.0) | Verhalten, Beschreibung der Schnittstelle und Aufbau der Datenbank; Übersetzungen, Altersfreigaben, Einstellungsseiten der eingebauten Plugins und viele Tests samt Testdaten |
| [Jellyfin Web](https://github.com/jellyfin/jellyfin-web) (GPL-2.0) | die klassische Oberfläche unter `/web/`, im Docker-Abbild enthalten |
| [jellyfin-ffmpeg](https://github.com/jellyfin/jellyfin-ffmpeg) | ffmpeg mit den Grafiktreibern, im Docker-Abbild enthalten |
| [LDAP-Plugin](https://github.com/jellyfin/jellyfin-plugin-ldapauth) ([MIT](internal/api/system_assets/ldap.LICENSE)) | Einstellungsseite und Format der `LDAP-Auth.xml` |
| [SSO-Plugin](https://github.com/9p4/jellyfin-plugin-sso) von 9p4 | Format der `SSO-Auth.xml`; die Einstellungsseite ist eigen |
| [ListenBrainz-Logo](internal/api/system_assets/listenbrainz-notice.md) (CC BY-SA 4.0), Schrift [Inter](https://github.com/rsms/inter) ([OFL 1.1](internal/images/font/OFL.txt)) | Logo und Schrift |

JellySwarm ist ein eigenständiges Projekt von 3DNS, es gehört nicht zum Jellyfin-Projekt und wird von ihm nicht unterstützt. Probleme mit JellySwarm bitte [hier](https://git.3dns.eu/dom1nic/JellySwarm/issues) melden, nicht bei Jellyfin.
Wer das Original unterstützen möchte: [bei Jellyfin mitmachen](https://jellyfin.org/contribute).

Lizenz: [GPL-2.0](LICENSE), wie Jellyfin.
