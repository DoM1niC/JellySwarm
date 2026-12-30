"""Instant Server arbeitet mit einer Kopie der Daten von Jellyfin, danach übernimmt das Original dieselben Daten wieder.
Aufruf (auf dem Rechner mit Docker): pruefe.py <Datenordner des Originals> <Medienordner>"""
import json, os, shutil, sqlite3, subprocess, sys, time, urllib.error, urllib.request

REF, MEDIEN = sys.argv[1:3]
ZIEL = REF.rstrip("/") + "-rueckweg"
ADRESSE = "http://127.0.0.1:18098"
fehler = 0


def soll(was, ok, *rest):
    global fehler
    print("ok  " if ok else "FEHL", was, *([] if ok else rest))
    fehler += not ok


def docker(*a):
    return subprocess.run(["docker", *a], capture_output=True, text=True, check=True).stdout


def starte(abbild):
    subprocess.run(["docker", "rm", "-f", "instant-rueck"], capture_output=True)
    docker("run", "-d", "--name", "instant-rueck", "--memory", "2g", "--cpus", "4", "-p", "127.0.0.1:18098:8096", "-v", ZIEL + ":/config", "-v", MEDIEN + ":/medien:ro", abbild)
    t = time.time()
    while time.time() - t < 90:
        try:
            if frage("GET", "/System/Info/Public")[0] == 200:
                return round(time.time() - t, 1)
        except OSError:
            pass
        time.sleep(0.2)
    sys.exit(f"{abbild} startet nicht: " + docker("logs", "--tail", "30", "instant-rueck"))


def frage(methode, weg, token="", daten=None):
    r = urllib.request.Request(ADRESSE + weg, method=methode, data=None if daten is None else json.dumps(daten).encode())
    r.add_header("Authorization", 'MediaBrowser Client="P", Device="x", DeviceId="rueckweg", Version="1"' + (f', Token="{token}"' if token else ""))
    if daten is not None:
        r.add_header("Content-Type", "application/json")
    try:
        a = urllib.request.urlopen(r, timeout=60)
    except urllib.error.HTTPError as e:
        a = e
    b = a.read()
    return a.status, json.loads(b) if "json" in (a.headers.get("Content-Type") or "") and b else b


shutil.rmtree(ZIEL, ignore_errors=True)
shutil.copytree(REF, ZIEL, symlinks=True, ignore=lambda d, l: [n for n in l if n.startswith("jellyfin.db") or n in ("log", "SQLiteBackups")])
q, z = sqlite3.connect(f"file:{REF}/data/jellyfin.db?mode=ro", uri=True), sqlite3.connect(ZIEL + "/data/jellyfin.db")
q.backup(z)
z.close()

print("Instant Server bereit nach", starte("instant-server:test"), "s")
st, a = frage("POST", "/Users/AuthenticateByName", daten={"Username": "admin", "Pw": "test1234"})
soll("Anmeldung mit altem Passwort", st == 200, st, a)
t, ich = a["AccessToken"], a["User"]["Id"]
filme = frage("GET", "/Items?recursive=true&includeItemTypes=Movie&sortBy=SortName", t)[1]["Items"]
folgen = frage("GET", "/Items?recursive=true&includeItemTypes=Episode&sortBy=SeriesSortName,ParentIndexNumber,IndexNumber", t)[1]["Items"]

# alles, was in die Datenbank oder die Einstellungen schreibt
soll("Benutzer anlegen", frage("POST", "/Users/New", t, {"Name": "neu", "Password": "geheim-9"})[0] == 200)
soll("Gesehen", frage("POST", f"/UserPlayedItems/{folgen[1]['Id']}", t)[0] == 200)
soll("Favorit", frage("POST", f"/UserFavoriteItems/{filme[0]['Id']}", t)[0] == 200)
soll("Stelle merken", frage("POST", f"/UserItems/{filme[1]['Id']}/UserData", t, {"PlaybackPositionTicks": 120000000, "PlayCount": 1})[0] == 200)
st, k = frage("POST", f"/Collections?name=Rückweg".replace("ü", "%C3%BC") + f"&ids={filme[0]['Id']},{filme[1]['Id']}", t)
soll("Sammlung", st == 200, st, k)
st, k = frage("POST", "/Playlists", t, {"Name": "Liste", "Ids": [folgen[0]["Id"], folgen[1]["Id"]], "UserId": ich, "MediaType": "Video"})
soll("Wiedergabeliste", st == 200, st, k)
voll = frage("GET", f"/Items/{filme[2]['Id']}", t)[1]
soll("Titel ändern", frage("POST", f"/Items/{filme[2]['Id']}", t, voll | {"Overview": "Geändert vom Instant Server", "Tags": ["rückweg"], "LockedFields": ["Overview"]})[0] == 204)
soll("Anzeige merken", frage("POST", f"/DisplayPreferences/usersettings?userId={ich}&client=emby", t, {"Id": "usersettings", "SortBy": "SortName", "Client": "emby", "CustomPrefs": {"homesection0": "resume"}, "ScrollDirection": "Horizontal", "SortOrder": "Ascending"})[0] == 204)
srv = frage("GET", "/System/Configuration", t)[1]
soll("Einstellungen", frage("POST", "/System/Configuration", t, srv | {"ServerName": "Hin und zurück"})[0] == 204)
soll("API-Schlüssel", frage("POST", "/Auth/Keys?app=rueckweg", t)[0] == 204)
soll("Scan starten", frage("POST", "/Library/Refresh", t)[0] == 204)
for _ in range(150):
    time.sleep(0.3)
    x = next(x for x in frage("GET", "/ScheduledTasks", t)[1] if x["Key"] == "RefreshLibrary")
    if x["State"] == "Idle":
        break
soll("Scan fertig", x["State"] == "Idle" and x["LastExecutionResult"]["Status"] == "Completed", x)
time.sleep(1.5)

F = "&fields=Genres,People,Studios,Overview,ProviderIds,Tags,MediaSources,Chapters,Path,DateCreated,SortName,ParentId"
WEGE = ["/Items?recursive=true&sortBy=SortName,DateCreated&includeItemTypes=" + x + F for x in ("Movie", "Series", "Season", "Episode", "MusicAlbum", "Audio", "BoxSet", "Playlist", "Photo")] + [
    "/UserViews", "/Items/Counts", "/UserItems/Resume", "/Shows/NextUp", "/Genres", "/Studios", "/Persons?limit=50", "/Users", "/Auth/Keys", "/Library/VirtualFolders", "/System/Configuration", "/System/Configuration/network",
    "/System/Configuration/encoding", f"/DisplayPreferences/usersettings?userId={ich}&client=emby", "/Items/Latest", "/Playlists/" + k["Id"] + "/Items"]
ist = {w: frage("GET", w, t) for w in WEGE}
db = lambda: dict(sqlite3.connect(f"file:{ZIEL}/data/jellyfin.db?mode=ro", uri=True).execute("SELECT Type, COUNT(*) FROM BaseItems GROUP BY 1"))
vorher = db()
docker("stop", "-t", "15", "instant-rueck")
soll("Datenbank heil", sqlite3.connect(ZIEL + "/data/jellyfin.db").execute("PRAGMA integrity_check").fetchone()[0] == "ok")
soll("Fremdschlüssel", not sqlite3.connect(ZIEL + "/data/jellyfin.db").execute("PRAGMA foreign_key_check").fetchall())

print("Original bereit nach", starte("jellyfin/jellyfin:12.4"), "s")
time.sleep(3)
soll("Token gilt weiter", frage("GET", "/Users/Me", t)[0] == 200)
soll("neuer Benutzer kann sich anmelden", frage("POST", "/Users/AuthenticateByName", daten={"Username": "neu", "Pw": "geheim-9"})[0] == 200)
EGAL = {"PrimaryImageItemId", "LastLoginDate", "LastActivityDate", "Key", "CustomPrefs", "ExternalIdInfos", "Etag", "DateLastMediaAdded", "RefreshStatus", "IsStartupWizardCompleted"}


def vergleiche(weg, a, b):
    if isinstance(a, dict) and isinstance(b, dict):
        for k in sorted(set(a) | set(b)):
            if k not in EGAL and not (k == "PremiereDate" and str(b.get(k)).startswith("0001")):
                yield from vergleiche(f"{weg}.{k}", a.get(k), b.get(k))
    elif isinstance(a, list) and isinstance(b, list) and len(a) == len(b):
        for k in ("Id", "ItemId"):
            if a and isinstance(a[0], dict) and k in a[0]:
                a, b = (sorted(l, key=lambda x: x[k]) for l in (a, b))
        for x, y in zip(a, b):
            yield from vergleiche(weg + "[]", x, y)
    elif a != b:
        yield weg, a, b


for w in WEGE:
    (sa, a), (sb, b) = ist[w], frage("GET", w, t)
    anders = {}
    if sa == sb:
        for p, x, y in vergleiche("", a, b):
            anders.setdefault(p, (x, y))
    soll(w.split("&fields")[0], sa == sb and not anders, sa, sb, *(f"\n       {p}\n         wir {str(x)[:250]}\n         Original {str(y)[:250]}" for p, (x, y) in list(anders.items())[:6]))
soll("Bestand gleich", db() == vorher, vorher, db())
soll("Scan im Original", frage("POST", "/Library/Refresh", t)[0] == 204)
for _ in range(150):
    time.sleep(0.3)
    x = next(x for x in frage("GET", "/ScheduledTasks", t)[1] if x["Key"] == "RefreshLibrary")
    if x["State"] == "Idle":
        break
nachher = db()
soll("Scan im Original ändert den Bestand nicht", nachher == vorher, {k: (vorher.get(k), nachher.get(k)) for k in set(vorher) | set(nachher) if vorher.get(k) != nachher.get(k)})
log = subprocess.run(["docker", "logs", "instant-rueck"], capture_output=True, text=True)
schlimm = [z for z in (log.stdout + log.stderr).splitlines() if "[ERR]" in z or "[FTL]" in z]
soll("keine Fehler im Protokoll des Originals", not schlimm, "\n".join(schlimm[:10]))
docker("rm", "-f", "instant-rueck")
print(fehler, "Fehler")
sys.exit(fehler > 0)
