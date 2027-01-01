# Von Jellyfin zu JellySwarm wechseln

[English](MIGRATION.md) · **Deutsch**

JellySwarm arbeitet mit denselben Daten wie Jellyfin **12.4**. Es wird also nichts umgewandelt oder kopiert: Du tauschst nur das Programm, die Ordner bleiben, wo sie sind.
Und wenn es dir nicht gefällt, tauschst du es genauso wieder zurück.

**Bleibt erhalten:** Benutzer, Passwörter und Rechte, Anmeldungen auf allen Geräten, Gesehenes und angefangene Titel, Favoriten, Bibliotheken samt Bildern und Beschreibungen,
Sammlungen, Wiedergabelisten, Live-TV, Einstellungen, API-Schlüssel sowie die Einstellungen der Plugins für LDAP und SSO (beides ist fest eingebaut).

**Geht nicht:** SAML und alle übrigen Plugins. Sie bleiben liegen und funktionieren nach einem Rückweg wieder.

**Nur unter Linux** (x64 und arm64, mit oder ohne Docker). Einen Server unter Windows oder macOS kann man so nicht übernehmen, weil in seinen Daten Pfade wie `C:\Filme` stehen.

## 1. Jellyfin auf 12.4 bringen
Welche Version läuft, zeigt das Dashboard an.

| Deine Version | Das ist zu tun |
|---|---|
| 12.4 | nichts, weiter mit Schritt 2 |
| 10.10.7 oder neuer | auf 12.4 aktualisieren |
| älter als 10.10.7 | erst auf 10.10.7, dann auf 12.4 aktualisieren |
| neuer als 12.4 | noch nicht möglich |

Nach dem Aktualisieren Jellyfin einmal starten, warten, bis die Weboberfläche wieder da ist, und kurz nachsehen, ob alles stimmt. Mit älteren Daten startet JellySwarm nicht.

## 2. Sichern
**Docker:** Gesichert wird der Ordner, der im Container `/config` heißt. Hier liegt er neben der `compose.yaml` und heißt `config`:
```bash
docker compose stop
sudo cp -a config config-sicherung
```
Steht in deiner `compose.yaml` statt eines Ordners der Name eines Volumes, findest du es mit `docker volume ls`; `docker volume inspect <name>` zeigt unter „Mountpoint“ den Ordner dazu.

**Debian oder Ubuntu:**
```bash
sudo systemctl stop jellyfin
sudo tar -cf /var/lib/jellyfin-sicherung.tar /var/lib/jellyfin /etc/jellyfin
```

## 3. Umstellen
### Docker, Abbild `jellyfin/jellyfin`
In der `compose.yaml` reicht diese eine Zeile, alles andere bleibt. Die neue Oberfläche ist im Abbild schon dabei:
```yaml
    image: git.3dns.eu/dom1nic/jellyswarm:nightly   # vorher: jellyfin/jellyfin:12.4
```
```bash
docker compose up -d
```
**Auch den Container umbenennen** (freiwillig): erst mit `docker compose down` den alten entfernen, dann in der `compose.yaml` zusätzlich diese Namen ändern und wieder `docker compose up -d`:
```yaml
services:
  jellyswarm:                    # vorher: jellyfin
    container_name: jellyswarm   # vorher: jellyfin; fehlt die Zeile, einfach weglassen
```
Ordner und Pfade behalten ihre Namen, sie stehen in der Datenbank. Spricht ein Proxy im selben Docker-Netz den Server mit `jellyfin:8096` an, dort ebenfalls `jellyswarm:8096` eintragen.

Ohne Compose: `docker rm jellyfin` und denselben `docker run …` mit dem neuen Namen des Abbilds und `--name jellyswarm`. In Portainer, Unraid oder auf einem Synology-NAS ist es das Feld mit dem Namen des Abbilds.

### Docker, Abbild `linuxserver/jellyfin`
Dort liegen die Ordner im Container anders. Deshalb zusätzlich die vier Variablen setzen und `PUID`/`PGID` durch `user` ersetzen:
```yaml
    image: git.3dns.eu/dom1nic/jellyswarm:nightly   # vorher: lscr.io/linuxserver/jellyfin
    user: "1000:1000"                               # PUID:PGID von vorher; stand dort nichts, dann 911:911
    environment:
      TZ: Europe/Berlin
      JELLYFIN_DATA_DIR: /config/data
      JELLYFIN_CONFIG_DIR: /config
      JELLYFIN_CACHE_DIR: /config/cache
      JELLYFIN_LOG_DIR: /config/log
```
`volumes`, `ports` und `devices` bleiben. Danach `docker compose up -d`.

Wer mit Intel oder AMD umwandelt, ergänzt noch die Gruppe der Grafikkarte; die Nummer nennt `getent group render`:
```yaml
    group_add:
      - "992"
```

### Debian oder Ubuntu, Paket `jellyfin`
```bash
curl -fL "https://git.3dns.eu/dom1nic/JellySwarm/releases/download/nightly/jellyswarm-linux-$(dpkg --print-architecture | sed s/amd64/x64/).tar.gz" | sudo tar -xz -C /usr/local/bin
sudo curl -fL --create-dirs -o /etc/systemd/system/jellyfin.service.d/jellyswarm.conf https://git.3dns.eu/dom1nic/JellySwarm/raw/branch/main/deploy/beispiele/jellyswarm.conf
sudo apt-mark hold jellyfin jellyfin-server jellyfin-web
sudo systemctl daemon-reload
sudo systemctl start jellyfin
```
Der Dienst heißt weiter `jellyfin` und benutzt weiter ffmpeg und Weboberfläche des Pakets. `apt-mark hold` hält das Paket bei 12.4, damit beides zusammenpasst.

## 4. Nachsehen
- Unter der gewohnten Adresse öffnet sich im Browser die neue Oberfläche, und du bist noch angemeldet. Die von Jellyfin gibt es weiter unter `/web/?classic=1`; welche sich öffnet, steht unter
  `http://<server>:8096/admin/settings/branding`. Die Jellyfin-Apps für Handy, Fernseher und Computer bleiben, wie sie sind.
- „Weiterschauen“ sieht aus wie vorher, und ein Film startet.
- Neu ist `http://<server>:8096/admin`: Verwaltung und Statistik. Frühere Wiedergaben stehen dort schon drin, soweit Jellyfin sie festgehalten hat.

Fertig. Aktualisieren geht später mit `docker compose pull && docker compose up -d`, unter Debian und Ubuntu mit der ersten Zeile von oben und `sudo systemctl restart jellyfin`.

## Zurück zu Jellyfin
Was seit dem Wechsel gesehen oder geändert wurde, bleibt auch auf dem Rückweg erhalten.

**Docker:** die alten Zeilen wieder in die `compose.yaml` eintragen, mit `jellyfin/jellyfin:12.4`, dann `docker compose up -d`.

**Debian oder Ubuntu:**
```bash
sudo rm /etc/systemd/system/jellyfin.service.d/jellyswarm.conf
sudo systemctl daemon-reload
sudo systemctl restart jellyfin
sudo apt-mark unhold jellyfin jellyfin-server jellyfin-web
```

Die Sicherung brauchst du nur, wenn mit den Daten etwas nicht stimmt. Sie bringt den Stand von Schritt 2 zurück:
```bash
# Docker
docker compose stop
sudo mv config config-defekt
sudo cp -a config-sicherung config
docker compose start

# Debian oder Ubuntu
sudo systemctl stop jellyfin
sudo mv /var/lib/jellyfin /var/lib/jellyfin-defekt
sudo mv /etc/jellyfin /etc/jellyfin-defekt
sudo tar -xpf /var/lib/jellyfin-sicherung.tar -C /
sudo systemctl start jellyfin
```

## Wenn etwas hakt
Die Meldungen stehen in `docker compose logs` oder `journalctl -u jellyfin`.

| Was du siehst | Woran es liegt |
|---|---|
| „die Datenbank ist älter als Jellyfin …“ | Schritt 1 fehlt. An den Daten wurde nichts geändert: das alte Abbild wieder eintragen und erst auf 12.4 aktualisieren. |
| „die Datenbank stammt von einem neueren Jellyfin …“ | Jellyfin war schon neuer als 12.4. Beim Original bleiben oder eine Sicherung aus der Zeit von 12.4 einspielen. |
| „… ist als .jellyfin-config gekennzeichnet“ | Abbild von LinuxServer ohne die vier Variablen aus Schritt 3. |
| Der Einrichtungsassistent erscheint | JellySwarm sieht einen leeren Ordner. Nicht einrichten, sondern anhalten und `volumes` mit vorher vergleichen. |
| „permission denied“ | `user` passt nicht zum Besitzer des Ordners; `ls -ln config` zeigt die Nummern. |
| Bibliotheken sind da, aber nichts spielt | Die Medien müssen im Container unter demselben Pfad liegen wie vorher. |

Auf einen anderen Rechner umziehen und zu JellySwarm wechseln: am besten nacheinander. Mehrere Server verbinden, PostgreSQL und die Vorlagen für Caddy und nginx stehen in der [README](README.de.md).
