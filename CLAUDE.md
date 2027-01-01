# instant-server

Neubau des Jellyfin-Servers in Go für 3DNS („Instant Streaming“). Vorbild ist Jellyfin **12.4**; der Quelltext liegt daneben in
`../server-upstream` (Tag v12.4), Web-Oberfläche in `../web`, Android in `../Instant-Video-android`.

## Grundsätze
- **Drop-in:** gleiche `jellyfin.db` (SQLite, Schema 12.4), gleiche XML-Konfiguration, gleiche Item-IDs, gleiche API. Das Original muss
  mit denselben Daten jederzeit wieder starten können. Eigene Tabellen heißen `Instant…`, fremde Tabellen werden nicht verändert.
- **Verhalten kommt aus dem Original, nicht aus dem Gedächtnis:** vor dem Schreiben die C#-Stelle lesen und die xUnit-Tests mit portieren.
- PostgreSQL läuft über dieselben Abfragen (`internal/db`): `TRUE`/`FALSE`, `NULLS FIRST`, `ON CONFLICT`, Bezeichner in "…", Platzhalter `?`.
- Fremdes (Dateinamen, NFO, Antworten aus dem Netz, URL-Parameter) ist nicht vertrauenswürdig: Größen begrenzen, ffmpeg nur mit
  Argumentliste starten (nie über eine Shell), Pfade nie ungeprüft aus Anfragen übernehmen. Passwörter/Token nie ins Log.

## Stil
- Bezeichner englisch wie im Original, Kommentare und Logtexte deutsch und knapp. `log/slog`, `context`, kleine Schnittstellen beim Verwender.
- Keine neuen Abhängigkeiten ohne Not; `go.mod` enthält alles Nötige (siehe `internal/deps`).
- Grundtypen in `internal/dto`: `ID`, `Time`, `List`, `P`/`V`/`NonZero`; `types_gen.go`/`routes_gen.go` sind erzeugt (`tools/gendto`).

## Verwaltung (`/admin`) und Statistik
`internal/api/admin/` ist die zweite Weboberfläche: ES-Module ohne Bauschritt, per `go:embed` im Programm. Fremde Texte nur über `h(…)`/`textContent`, nie als HTML.
Listen immer über `listing(…)` aus `js/core.js` (Suche, Filter, Sortierung, Seiten, Stand in der Adresse), Kontextmenüs über `h(…, { menu })` bzw. `table(…, { menu })` (`js/menu.js`). Das Aussehen (`app.css`) folgt dem Webclient: Glas, Pillen, Inter; hell und dunkel. Neue Einstellungen in `js/settings.js` nur, wenn der Server sie auswertet; die Suche (Strg+K) findet sie von selbst. Die Aufzeichnung steht in `internal/stats`, die Tabelle ist `InstantPlaybacks`.
`deploy/beispiele/` sind öffentliche Vorlagen: neutrale Namen, nach Änderungen wirklich starten.

## Bauen und testen
Nur über `scripts/fern.sh <befehl>` (Container auf ms-s1-max), z. B. `scripts/fern.sh go test ./internal/dto`. Nicht lokal bauen.
Im Container gibt es ffmpeg/ffprobe und sqlite3. Laufzeit einzelner Tests kurz halten (`t.Parallel()`), nichts Unbegrenztes.
`test/referenz/start.sh` startet einen echten Jellyfin 12.4 mit Test-Mediathek zum Vergleichen.
Weitere Skripte (parallel testen, PostgreSQL, Verbund, Rechte, Rückweg) stehen in der `README.de.md`.
Ein Scan ohne Änderungen an den Dateien darf am Bestand nichts ändern (`TestScanUnchanged`); Entscheidungen dazu nur nach dem C#-Vorbild.

## Repository
`https://git.3dns.eu/dom1nic/JellySwarm` ist **öffentlich**, nur Branch `main`. Jeder Push baut dort das Image und die Programme „nightly“ (`.gitea/workflows`, Aufbau wie 3DNS/meet_server).
Die eigene Oberfläche (`/app`) und die Desktop-Apps liegen in `../webclient` (`dom1nic/JellySwarm_webclient`, pnpm). Das `Dockerfile` nimmt sie aus deren Release „nightly“: nach Änderungen dort erst
diesen Lauf abwarten, dann hier pushen oder den Workflow „image“ starten.
`README.md` und `MIGRATION.md` sind englisch (GitHub zeigt sie zuerst), die deutschen Fassungen heißen `….de.md`: immer beide ändern.
Keine Zugangsdaten, Kundennamen oder Auszüge aus der Produktion einchecken.

## Produktion
Läuft auf `nas` als Container `jellyswarm` (Compose in `/opt/jellyfin`; der Ordner heißt weiter so, seine Pfade stehen in der Datenbank), rund 30 Leute schauen dort. Ausrollen nur mit `scripts/nas.sh` (nimmt das fertige Abbild zum aktuellen Commit aus der Registry): wartet auf Leerlauf, mit `SOFORT=1` nicht,
sichert, prüft, rollt bei Fehlern selbst zurück. Zurück zum Original: `/opt/jellyfin/instant/zurueck.sh`.
