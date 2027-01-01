# JellySwarm

**English** · [Deutsch](README.de.md)

The Jellyfin server by 3DNS, rewritten in Go. It is a drop-in replacement for Jellyfin **12.4**: same API, same `jellyfin.db`, same settings, same IDs.
Clients, sign-ins and watch progress survive the switch, and the original can take over again with the same data at any time. [How to switch.](MIGRATION.md)

JellySwarm is based on [Jellyfin](https://jellyfin.org) and would not exist without the work of its [contributors](#credits-and-license). Thank you!

> [!NOTE]
> The web interface and the apps are available in English and German. The administration pages under `/admin` and the server's log messages are currently in German only, so this page gives their labels in German with a translation.

## Download
All files are hosted on [git.3dns.eu](https://git.3dns.eu/dom1nic). The links always lead to the latest build.

**Server**

| System | Download |
|---|---|
| Docker (x64 and arm64) | `docker pull git.3dns.eu/dom1nic/jellyswarm:nightly` · [image page](https://git.3dns.eu/dom1nic/-/packages/container/jellyswarm/nightly) |
| Linux without Docker | [x64](https://git.3dns.eu/dom1nic/JellySwarm/releases/download/nightly/jellyswarm-linux-x64.tar.gz) · [arm64](https://git.3dns.eu/dom1nic/JellySwarm/releases/download/nightly/jellyswarm-linux-arm64.tar.gz) · [checksums](https://git.3dns.eu/dom1nic/JellySwarm/releases/download/nightly/SHA256SUMS) |

How to set it up is described under [Installation](#installation); if you already run Jellyfin, see [How to switch](MIGRATION.md).

**Apps**

| Device | Download |
|---|---|
| Android, Android TV and Google TV | [JellySwarm.apk](https://git.3dns.eu/dom1nic/JellySwarm_android/releases/download/nightly/JellySwarm.apk) |
| Windows | [x64](https://git.3dns.eu/dom1nic/JellySwarm_webclient/releases/download/nightly/JellySwarm-windows-x64.exe) · [arm64](https://git.3dns.eu/dom1nic/JellySwarm_webclient/releases/download/nightly/JellySwarm-windows-arm64.exe) |
| macOS | [Apple silicon](https://git.3dns.eu/dom1nic/JellySwarm_webclient/releases/download/nightly/JellySwarm-mac-arm64.zip) · [Intel](https://git.3dns.eu/dom1nic/JellySwarm_webclient/releases/download/nightly/JellySwarm-mac-x64.zip) |
| Linux, AppImage | [x64](https://git.3dns.eu/dom1nic/JellySwarm_webclient/releases/download/nightly/JellySwarm-linux-x64.AppImage) · [arm64](https://git.3dns.eu/dom1nic/JellySwarm_webclient/releases/download/nightly/JellySwarm-linux-arm64.AppImage) |
| Debian and Ubuntu | [x64](https://git.3dns.eu/dom1nic/JellySwarm_webclient/releases/download/nightly/JellySwarm-linux-x64.deb) · [arm64](https://git.3dns.eu/dom1nic/JellySwarm_webclient/releases/download/nightly/JellySwarm-linux-arm64.deb) |
| Arch Linux | [x64](https://git.3dns.eu/dom1nic/JellySwarm_webclient/releases/download/nightly/JellySwarm-linux-x64.pacman) · [arm64](https://git.3dns.eu/dom1nic/JellySwarm_webclient/releases/download/nightly/JellySwarm-linux-arm64.pacman) |

x64 is the ordinary PC; arm64 means computers with Snapdragon or a Raspberry Pi. All files at a glance: [server](https://git.3dns.eu/dom1nic/JellySwarm/releases/tag/nightly), [desktop apps](https://git.3dns.eu/dom1nic/JellySwarm_webclient/releases/tag/nightly), [Android](https://git.3dns.eu/dom1nic/JellySwarm_android/releases/tag/nightly).

## What it adds to the original
- **LDAP and SSO (OpenID Connect) built in.** It reads your existing `LDAP-Auth.xml` and `SSO-Auth.xml`, and the settings pages are the same.
- **Metadata providers** for movies, shows and music: TMDb, OMDb, TVDB, TVmaze, AniList, Fanart.tv, MusicBrainz and TheAudioDB, selectable per
  library, plus NFO files.
- **Connected servers** (Dashboard → Plugins → “Verbundene Server”): libraries of other Jellyfin servers appear here as your own. The client fetches the
  title directly from the other server if it can reach it, otherwise through this one (mode: automatic, direct or proxy). Direct access to transcoded titles only works if
  the other side runs JellySwarm as well; it then issues a ticket that is valid for just one title and twelve hours.
- **Connect any number of servers with a single key**, see below.
- **Administration and statistics under `/admin`**, see below.
- **Display names from LDAP and SSO:** users appear with their full name (`displayName` or `name`) but still sign in with their user name. The name can be changed under `/admin/users`.
- **Its own interface under `/app`** in the style of the Apple TV app, plus [apps](#clients) for Android, Android TV, Windows, macOS and Linux.
- **Watching together (SyncPlay) survives dropouts:** if someone loses the connection, their place in the group is kept for 30 seconds. Anyone joining later drops in without pausing it for the others (the original pauses). `GET /Instant/Groups`
  tells the JellySwarm interface the title, the participants and who everyone is waiting for. The usual clients can join in unchanged.
- **PostgreSQL** instead of SQLite, see below.

## Clients
All Jellyfin apps keep working. There are also dedicated ones that make full use of JellySwarm:

| Device | Client | Get it |
|---|---|---|
| Browser on computer, phone and tablet | [JellySwarm Web](https://git.3dns.eu/dom1nic/JellySwarm_webclient) | already included: `http://<server>:8096/app/` |
| Android, Android TV and Google TV | [JellySwarm for Android](https://git.3dns.eu/dom1nic/JellySwarm_android), without Google services | [Download](#download), updates itself |
| Windows, macOS and Linux | [JellySwarm Desktop](https://git.3dns.eu/dom1nic/JellySwarm_webclient#desktop-app) | [Download](#download), updates itself |
| iPhone, iPad, Apple TV, Samsung, LG, Roku … | [the Jellyfin apps](https://jellyfin.org/downloads/clients/) | in the respective store |

The same downloads are available in the interface under Settings → About, with your own device at the top. The desktop apps fetch the latest version themselves on start (`.deb` and `.pacman` ask for your password first). Notes on the first start (Windows and
macOS show a warning because the packages are not signed with a certificate) are in the [web client's guide](https://git.3dns.eu/dom1nic/JellySwarm_webclient#desktop-app).

## Administration and statistics
`http://<server>:8096/admin` opens a second web interface for administrators alongside the usual one (in the dashboard under Plugins → “Verwaltung und Statistik”).
If you are signed in to the web interface, you are signed in there too; otherwise use your user name and password (LDAP works as well) or SSO. It is open to administrators only. Every page has its own address, such as `/admin/settings/network` or `/admin/stats`.
All lists can be searched, filtered, sorted and paged through (25 to 200 entries). Selection and page are part of the address, so they survive reloads and bookmarks.
Right-clicking an entry (a long press on phones, or “⋯” on cards) shows what you can do with it, such as disabling an account or scanning a library. Hold Shift to get the browser's own menu.
- **Overview:** what is playing right now and by which method, load, disk space, latest events.
- **Statistics:** which movie or show was watched how often, for how long and by whom, whether it was finished or only started and how far; plus times of day, clients, transcodes
  with their reason, titles never watched, and CSV export.
- **Movies and shows:** find individual titles, including specifically the unidentified ones, and match them to the right entry by title, IMDb ID or a link from TMDb, IMDb, TVDB or AniList. Details, cast and crew, and images can be edited
  and protected from the next scan, for seasons and episodes too.
- **All server settings** that have an effect: users and permissions, libraries and providers, transcoding, network, LDAP, SSO, connected servers, tasks, logs,
  API keys, backups, restart. Ctrl+K searches them.

Without administrator rights, every signed-in user still gets their own statistics (`/Instant/Me/Stats`, `/Instant/Me/History`), what was added recently and how much (`/Instant/News`,
`/Instant/News/Items`), and what is currently popular on the server, without names or numbers (`/Instant/Popular`). Everyone only sees titles they are allowed to open.

A title counts as finished if it ran up to the mark set under Einstellungen → Wiedergabe → “Gesehen ab” (Settings → Playback → Watched from) and at least 40% of it was actually played, so skipping ahead is not enough.
On first start, earlier plays are imported from the “Playback Reporting” plugin and the activity log. Recording can be turned off, skipped for individual users,
limited in time and deleted (Einstellungen → Statistik). It is stored in a separate table, `InstantPlaybacks`, which the original ignores.

![Statistics in the administration](docs/statistik.webp)

## Live TV
Channels come from M3U playlists (URL or file) and HDHomeRun devices, the program guide from XMLTV (gzip works too). Both are set up under `/admin/livetv`, where you can also assign which channel gets which guide data;
recording folders and the padding before and after recordings are under `/admin/settings/livetv`. `livetv.xml`, `timers.json`, `seriestimers.json` and the database entries are the same as in the original.
Several viewers of a channel share one stream, also with a recording. Provider addresses (which often contain credentials) are visible to administrators only; clients always play through this server.
From HLS channels, the server fetches only the best picture size and its audio, so tuning in takes one to two seconds; “In Echtzeit einlesen” (read in real time) is not needed for real channels.
Live TV can be watched by anyone who has the permission for it; recording is a separate permission. Both can be set for many accounts at once under `/admin/users` with “Mehrere auswählen” (select several).
Recordings belong in a folder of their own, not in an existing TV library: as in the original, the rule “keep only the last n episodes” deletes older episodes in the entire folder of the series.

## Problem reports
In the new interface, the “…” menu of every title has the item “Report a problem” (picture, audio, subtitles, playback, details, missing episode, other); in the player, the current position is included. Under
`/admin/reports`, reports can be filtered, answered and closed; the menu shows how many are open. Users find the reply and status under Settings → Reports. Via the API:
`/Instant/Me/Reports` (your own) and `/Instant/Reports` (all, administrators only). Reports are stored in a separate table, `InstantReports`.

![Handling a report](docs/meldung.webp)

## New interface and desktop app
JellySwarm's own interface (`/app/`) is included everywhere, in the Docker image as well as in the packages, and opens by default after setup. If you prefer the familiar Jellyfin interface, change it under `/admin/settings/branding`
(“Die Adresse des Servers öffnet”, what the server address opens). With “Neue Oberfläche” (new interface, the default), bookmarks and shared links to `/web/` lead there as well: they open the same title, and anyone signed in in the browser stays signed in (via Quick Connect). The Jellyfin apps that load `/web/`
in their own window (Android, iPhone, Windows, Mac, Linux, Xbox, LG) still get the familiar interface; in the browser, `/web/?classic=1` does the same. With “Nur die neue Oberfläche” (new interface only), that is blocked in the browser too; old addresses
then always lead to the matching page of the new one.
When someone shares the address in a messenger, the preview shows the server's name, description and a picture (`/app/og.jpg`; if the splash screen is enabled, it is used as the background). The name also appears in the title of the
browser window. Description and picture: `/admin/settings/branding`, “Linkvorschau” (link preview). The preview never reveals titles from your library.
The files are in the folder `jellyswarm-web` next to the binary (to use another location: `JELLYSWARM_APP_DIR` or `--appdir`). Source code and the apps for Windows, macOS and
Linux (x64 and arm64): [JellySwarm_webclient](https://git.3dns.eu/dom1nic/JellySwarm_webclient).

## Connecting servers
Dashboard → Plugins → “Verbundene Server” (connected servers):
1. On one server, choose “Schlüssel erstellen” (create key; valid for 1 hour to 30 days, can be revoked at any time).
2. Enter the same key on all other servers under “Schlüssel einlösen” (redeem key).

After that, every server sees the libraries of all the others, and they see each other's too. If one was unreachable when another joined, the sync (every 30 minutes) catches up.
- Both sides authenticate each other. The secret in the key never travels over the wire; exchanged credentials are encrypted with it and bound to that one request.
- Each connection gets its own account “Server …” on each side, without administrator rights. It only sees the local libraries you have shared, never those of a third server;
  you can change this in the user management.
- “Trennen” (disconnect) takes effect on both sides and lasts until someone redeems a new key. Revoking a key does not end existing connections.
- An original Jellyfin does not understand keys and is connected with a user name and password.

Between servers on the internet, use `https://` only: once connected, the credentials are part of the requests, as with any Jellyfin client.

## Installation
**Already running Jellyfin?** [Switching from Jellyfin to JellySwarm](MIGRATION.md) takes you there in four steps, and back again if needed.

**Starting fresh with Docker**, new interface included:
```bash
docker run -d --name jellyswarm --hostname jellyswarm --restart unless-stopped -p 8096:8096 \
  -v ./config:/config -v ./cache:/cache -v /srv/media:/media:ro git.3dns.eu/dom1nic/jellyswarm:nightly
```
Then open `http://<server>:8096` and set it up. With Compose, Caddy and a certificate: see the `compose.yaml` template below.

Every push to `main` rebuilds “nightly” and replaces the previous one, for **x64 and arm64**:
- **Docker:** `git.3dns.eu/dom1nic/jellyswarm:nightly` instead of `jellyfin/jellyfin:12.4`; folders and port stay the same. Docker picks the right platform by itself.
- **Without Docker:** `jellyswarm-linux-x64.tar.gz` or `jellyswarm-linux-arm64.tar.gz` from the [nightly](https://git.3dns.eu/dom1nic/JellySwarm/releases/tag/nightly) release.
  You also need `jellyfin-ffmpeg` and `jellyfin-web` (`--ffmpeg`, `--webdir`), and `rsvg-convert` for logos in SVG format (package `librsvg2-bin`).

Templates in [`deploy/beispiele`](deploy/beispiele) (comments in German):

| File | Purpose |
|---|---|
| `compose.yaml`, `.env.beispiel` | JellySwarm behind Caddy, certificate included |
| `compose.postgres.yaml` | adds PostgreSQL |
| `Caddyfile` | Caddy, in a container or directly on the machine |
| `nginx.conf` | nginx |
| `jellyswarm.conf` | JellySwarm in the service of the Debian or Ubuntu package `jellyfin`; deleting the file takes you back to the original |
| `jellyswarm.service` | separate systemd service without that package |

Behind Caddy or nginx, add the proxy's address under `/admin/settings/network` in “Bekannte Proxys” (known proxies) and restart. Otherwise the server takes all requests to be the proxy's own, and
rules for the home network and the internet are applied incorrectly; the log then contains a hint. After 20 failed sign-ins, the server turns away addresses from the internet for
at most five minutes. Caddyfile and nginx.conf also show how to make `/admin` reachable from the home network only.

## Running
Like the original: same switches (`--datadir`, `--configdir` …) and environment variables (`JELLYFIN_DATA_DIR` …). Each of them also works with
`JELLYSWARM_` as the prefix; if both are set, that name wins. If you want to keep the way back open, stay with `JELLYFIN_`, because that is the only one the original understands. From
`jellyfin/jellyfin:12.4`, the `Dockerfile` takes ffmpeg, graphics drivers, fonts and the old interface, but not the .NET server. In addition:

| Variable | Meaning |
|---|---|
| `JELLYSWARM_DATABASE_URL` | `postgres://…` instead of `jellyfin.db` |
| `JELLYSWARM_APP_DIR` | folder of JellySwarm's own interface, by default `jellyswarm-web` next to the binary |
| `JELLYSWARM_LOG_LEVEL` | `debug`, `info`, `warn`, `error` |
| `JELLYSWARM_SLOW_QUERY` | log queries that take at least this long, e.g. `50ms` |

The former names of these four (`INSTANT_…`) still work.

**Moving to PostgreSQL:** create a backup in the dashboard, then start the server once with `JELLYSWARM_DATABASE_URL=…` and `--restore-archive <zip>`. The SQLite file is left in place.
After that, going back to the original is only possible with the state of the SQLite file.

## Development
Builds and tests run on `ms-s1-max` in throwaway containers:

| Command | Purpose |
|---|---|
| `scripts/fern.sh go test ./internal/dto` | single command |
| `scripts/teile.sh './internal/api' './internal/store'` | several checks at once, shows only what matters |
| `scripts/pg.sh ./internal/db ./internal/store` | tests against PostgreSQL |
| `scripts/binaer.sh <target>` / `scripts/abbild.sh` | build the binary or the image |
| `test/referenz/start.sh` | real Jellyfin 12.4 with a test library; required by `verbund/start.sh`, `rechte` and `rueckweg` |
| `test/verbund/start.sh` | connects a JellySwarm server to the original |
| `test/verbund/schluessel.sh` | connects three JellySwarm servers with one key (`PG=1`: with PostgreSQL); only needs `scripts/abbild.sh` and the test library |
| `test/rechte/start.sh` | compares the access rights of all routes with the original |
| `test/rueckweg/start.sh` | verifies that the original can take over the data afterwards |

## Deploying to the NAS
`scripts/nas.sh` fetches the finished image from the registry (it must belong to the current commit) and switches over as soon as nobody is watching (`scripts/nas.sh vorbereiten` only prepares the image; then run `SOFORT=1 ./umstellen.sh <image>` on the NAS if it should not wait). A newer switchover replaces one that is still waiting. The container is called `jellyswarm`; the folder remains `/opt/jellyfin` because its paths are stored in the database. For the switchover, the database and settings are backed up to
`/opt/jellyfin/backup-vor-instant-…`: if something is wrong afterwards, the old state is restored automatically, otherwise the backup is deleted right away. History: `/var/log/jellyfin-instant.log`.

Back to the original: run `/opt/jellyfin/instant/zurueck.sh` on the NAS. This downloads the image `jellyfin/jellyfin:12.4`; the data stays, including progress made since the switch.

## What is missing
Schedules Direct and discovery of HDHomeRun devices without HTTP, plugin installation (.NET plugins do not run, so Trakt and Webhook have no function), SAML, Swagger pages, metrics, metadata from OPF/ComicInfo/EPUB,
EXIF data, creation of missing episodes, ListenBrainz. Not tested: DVD/Blu-ray folders, HEIC.

## Credits and license
JellySwarm is a derivative work of [**Jellyfin**](https://github.com/jellyfin/jellyfin), the free media system, which itself descends from Emby 3.5.2. The server was rewritten in Go in December 2026 using the
source code of [version 12.4](https://github.com/jellyfin/jellyfin/tree/v12.4) as the model. The credit for the original goes to the Jellyfin team and [everyone who contributed to it](https://github.com/jellyfin/jellyfin/blob/v12.4/CONTRIBUTORS.md).

| From | What JellySwarm uses |
|---|---|
| [Jellyfin Server](https://github.com/jellyfin/jellyfin) (GPL-2.0) | behavior, API description and database schema; translations, parental ratings, settings pages of the built-in plugins, and many tests with their test data |
| [Jellyfin Web](https://github.com/jellyfin/jellyfin-web) (GPL-2.0) | the classic interface under `/web/`, included in the Docker image |
| [jellyfin-ffmpeg](https://github.com/jellyfin/jellyfin-ffmpeg) | ffmpeg with the graphics drivers, included in the Docker image |
| [LDAP plugin](https://github.com/jellyfin/jellyfin-plugin-ldapauth) ([MIT](internal/api/system_assets/ldap.LICENSE)) | settings page and format of `LDAP-Auth.xml` |
| [SSO plugin](https://github.com/9p4/jellyfin-plugin-sso) by 9p4 | format of `SSO-Auth.xml`; the settings page is our own |
| [ListenBrainz logo](internal/api/system_assets/listenbrainz-notice.md) (CC BY-SA 4.0), [Inter](https://github.com/rsms/inter) typeface ([OFL 1.1](internal/images/font/OFL.txt)) | logo and font |

JellySwarm is an independent project by 3DNS. It is not affiliated with the Jellyfin project or endorsed by it. Please report problems with JellySwarm [here](https://git.3dns.eu/dom1nic/JellySwarm/issues), not to Jellyfin.
If you would like to support the original: [contribute to Jellyfin](https://jellyfin.org/contribute).

License: [GPL-2.0](LICENSE), like Jellyfin.
