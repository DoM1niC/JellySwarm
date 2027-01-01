# Switching from Jellyfin to JellySwarm

**English** · [Deutsch](MIGRATION.de.md)

JellySwarm works with the same data as Jellyfin **12.4**. Nothing is converted or copied: you only swap the program, and the folders stay where they are.
And if you don't like it, you swap it back the same way.

**What is kept:** users, passwords and permissions, sign-ins on all devices, watched and partly watched titles, favorites, libraries with their images and descriptions,
collections, playlists, Live TV, settings, API keys, and the settings of the LDAP and SSO plugins (both are built in).

**What does not work:** SAML and all other plugins. They stay in place and work again if you go back.

**Linux only** (x64 and arm64, with or without Docker). A server on Windows or macOS cannot be taken over this way, because its data contains paths such as `C:\Movies`.

## 1. Bring Jellyfin to 12.4
The dashboard shows which version is running.

| Your version | What to do |
|---|---|
| 12.4 | nothing, continue with step 2 |
| 10.10.7 or later | update to 12.4 |
| older than 10.10.7 | update to 10.10.7 first, then to 12.4 |
| newer than 12.4 | not possible yet |

After updating, start Jellyfin once, wait until the web interface is back, and briefly check that everything is in order. JellySwarm does not start with older data.

## 2. Back up
**Docker:** back up the folder that is called `/config` inside the container. Here it sits next to `compose.yaml` and is called `config`:
```bash
docker compose stop
sudo cp -a config config-backup
```
If your `compose.yaml` names a volume instead of a folder, find it with `docker volume ls`; `docker volume inspect <name>` shows its folder under “Mountpoint”.

**Debian or Ubuntu:**
```bash
sudo systemctl stop jellyfin
sudo tar -cf /var/lib/jellyfin-backup.tar /var/lib/jellyfin /etc/jellyfin
```

## 3. Switch
### Docker, image `jellyfin/jellyfin`
This one line in `compose.yaml` is enough, everything else stays. The new interface is already included in the image:
```yaml
    image: git.3dns.eu/dom1nic/jellyswarm:nightly   # before: jellyfin/jellyfin:12.4
```
```bash
docker compose up -d
```
**Renaming the container as well** (optional): first remove the old one with `docker compose down`, then also change these names in `compose.yaml` and run `docker compose up -d` again:
```yaml
services:
  jellyswarm:                    # before: jellyfin
    container_name: jellyswarm   # before: jellyfin; if the line is missing, just leave it out
```
Folders and paths keep their names, they are stored in the database. If a proxy in the same Docker network addresses the server as `jellyfin:8096`, change that to `jellyswarm:8096` too.

Without Compose: `docker rm jellyfin`, then the same `docker run …` with the new image name and `--name jellyswarm`. In Portainer, Unraid or on a Synology NAS, it is the field with the name of the image.

### Docker, image `linuxserver/jellyfin`
There, the folders inside the container are laid out differently. So also set the four variables and replace `PUID`/`PGID` with `user`:
```yaml
    image: git.3dns.eu/dom1nic/jellyswarm:nightly   # before: lscr.io/linuxserver/jellyfin
    user: "1000:1000"                               # your previous PUID:PGID; if there was none, 911:911
    environment:
      TZ: Europe/Berlin
      JELLYFIN_DATA_DIR: /config/data
      JELLYFIN_CONFIG_DIR: /config
      JELLYFIN_CACHE_DIR: /config/cache
      JELLYFIN_LOG_DIR: /config/log
```
`volumes`, `ports` and `devices` stay. Then run `docker compose up -d`.

If you transcode with Intel or AMD, also add the group of the graphics card; `getent group render` shows its number:
```yaml
    group_add:
      - "992"
```

### Debian or Ubuntu, package `jellyfin`
```bash
curl -fL "https://git.3dns.eu/dom1nic/JellySwarm/releases/download/nightly/jellyswarm-linux-$(dpkg --print-architecture | sed s/amd64/x64/).tar.gz" | sudo tar -xz -C /usr/local/bin
sudo curl -fL --create-dirs -o /etc/systemd/system/jellyfin.service.d/jellyswarm.conf https://git.3dns.eu/dom1nic/JellySwarm/raw/branch/main/deploy/beispiele/jellyswarm.conf
sudo apt-mark hold jellyfin jellyfin-server jellyfin-web
sudo systemctl daemon-reload
sudo systemctl start jellyfin
```
The service is still called `jellyfin` and still uses the package's ffmpeg and web interface. `apt-mark hold` keeps the package at 12.4 so that the two match.

## 4. Check
- At the usual address, the new interface opens in the browser and you are still signed in. Jellyfin's own is still available at `/web/?classic=1`; which one opens is set under
  `http://<server>:8096/admin/settings/branding`. The Jellyfin apps for phones, TVs and computers stay as they are.
- “Continue Watching” looks the same as before, and a movie plays.
- New: `http://<server>:8096/admin`, administration and statistics (in German). Earlier plays are already there, as far as Jellyfin recorded them.

Done. To update later, run `docker compose pull && docker compose up -d`; on Debian and Ubuntu, use the first line from above and `sudo systemctl restart jellyfin`.

## Back to Jellyfin
Whatever was watched or changed since the switch is kept on the way back, too.

**Docker:** put the old lines back into `compose.yaml`, with `jellyfin/jellyfin:12.4`, then run `docker compose up -d`.

**Debian or Ubuntu:**
```bash
sudo rm /etc/systemd/system/jellyfin.service.d/jellyswarm.conf
sudo systemctl daemon-reload
sudo systemctl restart jellyfin
sudo apt-mark unhold jellyfin jellyfin-server jellyfin-web
```

You only need the backup if something is wrong with the data. It restores the state from step 2:
```bash
# Docker
docker compose stop
sudo mv config config-broken
sudo cp -a config-backup config
docker compose start

# Debian or Ubuntu
sudo systemctl stop jellyfin
sudo mv /var/lib/jellyfin /var/lib/jellyfin-broken
sudo mv /etc/jellyfin /etc/jellyfin-broken
sudo tar -xpf /var/lib/jellyfin-backup.tar -C /
sudo systemctl start jellyfin
```

## Troubleshooting
Messages are in `docker compose logs` or `journalctl -u jellyfin`. The server logs in German.

| What you see | What it means |
|---|---|
| “die Datenbank ist älter als Jellyfin …” (the database is older than Jellyfin …) | Step 1 is missing. Your data was not changed: put the old image back and update to 12.4 first. |
| “die Datenbank stammt von einem neueren Jellyfin …” (the database comes from a newer Jellyfin …) | Jellyfin was already newer than 12.4. Stay with the original or restore a backup from when it was at 12.4. |
| “… ist als .jellyfin-config gekennzeichnet” (… is marked as .jellyfin-config) | LinuxServer image without the four variables from step 3. |
| The setup wizard appears | JellySwarm sees an empty folder. Do not run the setup; stop it and compare `volumes` with what you had before. |
| “permission denied” | `user` does not match the owner of the folder; `ls -ln config` shows the numbers. |
| Libraries are there, but nothing plays | The media must be at the same path inside the container as before. |

Moving to another machine and switching to JellySwarm: best done one after the other. Connecting several servers, PostgreSQL and the templates for Caddy and nginx are covered in the [README](README.md).
