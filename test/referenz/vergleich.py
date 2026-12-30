#!/usr/bin/env python3
"""Nimmt Antworten eines echten Jellyfin 12.4 auf. Läuft auf dem Prüfrechner (siehe vergleich.sh): vergleich.py <ref> <medien> <ziel>

Startet eine Kopie des Referenzservers, legt Wiedergabestände, Sammlung, Wiedergabeliste und eingeschränkte Benutzer an und sichert
danach Datenbank, Einstellungen und Antworten im selben Zustand als vergleich.tar.gz.
"""
import json, os, shutil, subprocess, sys, tarfile, time, urllib.error, urllib.parse, urllib.request

ref, medien, ziel = sys.argv[1:4]
B, N = "http://127.0.0.1:18097", "instant-vergleich"
W = os.path.join(ziel, "vergleich-daten")


def sh(*a):
    subprocess.run(a, check=True, stdout=subprocess.DEVNULL)


def ruf(m, p, tok="", body=None, roh=False):
    r = urllib.request.Request(B + p, method=m, data=None if body is None else json.dumps(body).encode())
    r.add_header("Authorization", f'MediaBrowser Client="Test", Device="Test", DeviceId="{ruf.geraet}", Version="1", Token="{tok}"')
    if body is not None:
        r.add_header("Content-Type", "application/json")
    try:
        with urllib.request.urlopen(r, timeout=60) as a:
            b, s = a.read(), a.status
    except urllib.error.HTTPError as e:
        b, s = e.read(), e.code
    if roh:
        try:
            return s, json.loads(b)
        except ValueError:
            return s, b.decode("utf-8", "replace")
    if s >= 400:
        raise SystemExit(f"{m} {p}: {s} {b[:300]}")
    return json.loads(b) if b else None


ruf.geraet = "vergleich"


def start():
    subprocess.run(["docker", "rm", "-f", N], stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
    sh("docker", "run", "-d", "--name", N, "--memory", "3g", "--cpus", "4", "-p", "127.0.0.1:18097:8096", "-v", f"{W}:/config", "-v", f"{medien}:/medien:ro", "jellyfin/jellyfin:12.4")
    for _ in range(90):
        try:
            urllib.request.urlopen(B + "/health", timeout=2).read()
            return
        except OSError:
            time.sleep(1)
    raise SystemExit("Server startet nicht")


shutil.rmtree(W, ignore_errors=True)
shutil.copytree(ref, W, ignore=shutil.ignore_patterns("cache", "log", "transcodes", "*.db*"))
with open(os.path.join(ref, "data/jellyfin.db"), "rb"):
    subprocess.run([sys.executable, "-c", "import sqlite3,sys\na=sqlite3.connect('file:'+sys.argv[1]+'?mode=ro',uri=True);b=sqlite3.connect(sys.argv[2]);a.backup(b);b.close()",
                    os.path.join(ref, "data/jellyfin.db"), os.path.join(W, "data/jellyfin.db")], check=True)
start()
try:
    # Keine Änderungen von selbst während der Aufnahme.
    a = ruf("POST", "/Users/AuthenticateByName", body={"Username": "admin", "Pw": "test1234"})
    tok, admin = a["AccessToken"], a["User"]["Id"]
    alle = ruf("GET", "/Items?recursive=true&fields=Path&includeItemTypes=Movie,Series,Season,Episode,MusicAlbum,Audio,Photo,MusicArtist,PhotoAlbum,CollectionFolder,BoxSet,Playlist,Folder", tok)["Items"]
    nach = {}
    for i in alle:
        nach.setdefault(i["Type"], []).append(i)

    def id_(typ, teil=""):
        return next(i["Id"] for i in nach[typ] if teil.lower() in (i["Name"] + " " + i.get("Path", "")).lower())

    I = dict(matrix=id_("Movie", "matrix"), inception=id_("Movie", "inception"), heat=id_("Movie", "heat"), fight=id_("Movie", "fight club"), interstellar=id_("Movie", "interstellar"),
             bb=id_("Series", "breaking"), bojack=id_("Series", "bojack"), dark=id_("Series", "dark"), album=id_("MusicAlbum"), lied=id_("Audio", "lied 1"), kuenstler=id_("MusicArtist"), foto=id_("Photo"))
    V = {v["Name"]: v["Id"] for v in ruf("GET", "/UserViews", tok)["Items"]}
    I.update(filme=V["Filme"], serien=V["Serien"], musik=V["Musik"], fotos=V["Fotos"])
    st = ruf("GET", f"/Shows/{I['bb']}/Seasons", tok)["Items"]
    I.update(bb1=next(s["Id"] for s in st if s.get("IndexNumber") == 1), bb0=next(s["Id"] for s in st if s.get("IndexNumber") == 0))
    folgen = ruf("GET", f"/Shows/{I['bb']}/Episodes", tok)["Items"]
    F = {(f.get("ParentIndexNumber"), f.get("IndexNumber")): f["Id"] for f in folgen}
    I.update(f11=F[1, 1], f12=F[1, 2], f21=F[2, 1])

    if "BoxSet" not in nach:
        I["sammlung"] = ruf("POST", f"/Collections?name=Klassiker&ids={I['matrix']},{I['heat']}", tok)["Id"]
        I["liste"] = ruf("POST", "/Playlists", tok, {"Name": "Abendprogramm", "Ids": [I["heat"], I["f11"], I["matrix"]], "UserId": admin, "MediaType": "Video"})["Id"]
        ruf("POST", "/Playlists", tok, {"Name": "Lieder", "Ids": [I["lied"]], "UserId": admin, "MediaType": "Audio"})

    leute = {"admin": (tok, admin)}
    for name, regel in {
        "kind": dict(EnableAllFolders=False, EnabledFolders=[I["filme"], I["serien"]], MaxParentalRating=12, EnableContentDownloading=False),
        "gast": dict(EnableVideoPlaybackTranscoding=False, EnablePlaybackRemuxing=False, BlockedTags=["raub"], BlockUnratedItems=["Series"]),
    }.items():
        u = ruf("POST", "/Users/New", tok, {"Name": name, "Password": "test1234"})
        p = dict(u["Policy"], **regel)
        ruf("POST", f"/Users/{u['Id']}/Policy", tok, p)
        ruf.geraet = "vergleich-" + name
        leute[name] = (ruf("POST", "/Users/AuthenticateByName", body={"Username": name, "Pw": "test1234"})["AccessToken"], u["Id"])
        ruf.geraet = "vergleich"

    def gesehen(name, item, datum):
        t, u = leute[name]
        ruf("POST", f"/UserPlayedItems/{item}?datePlayed={datum}", t)

    gesehen("admin", F[1, 1], "20260101200000")
    gesehen("admin", F[1, 2], "20260102200000")
    gesehen("admin", I["fight"], "20260103200000")
    gesehen("gast", F[2, 1], "20260104200000")
    for name, item, ticks, datum in [("admin", I["inception"], 150000000, "2026-01-05T20:00:00Z"), ("admin", F[1, 3], 100000000, "2026-01-06T20:00:00Z"), ("kind", I["interstellar"], 90000000, "2026-01-07T20:00:00Z")]:
        t, u = leute[name]
        ruf("POST", f"/UserItems/{item}/UserData", t, {"PlaybackPositionTicks": ticks, "LastPlayedDate": datum, "PlayCount": 1})
    for item in (I["heat"], I["bb"], I["album"], F[1, 2]):
        ruf("POST", f"/UserFavoriteItems/{item}", tok)
    ruf("POST", f"/UserItems/{I['heat']}/Rating?likes=true", tok)
    time.sleep(8)

    karte = "fields=PrimaryImageAspectRatio,BasicSyncInfo,Path&imageTypeLimit=1&enableImageTypes=Primary,Backdrop,Thumb"
    viel = "fields=AirTime,CanDelete,CanDownload,ChildCount,CumulativeRunTimeTicks,DateCreated,DateLastMediaAdded,Etag,ExternalUrls,Genres,ItemCounts,MediaSourceCount,MediaSources,OriginalTitle,Overview,ParentId,Path,People,PlayAccess,ProductionLocations,ProviderIds,PrimaryImageAspectRatio,RecursiveItemCount,Settings,SeriesStudio,SortName,SpecialEpisodeNumbers,Studios,Taglines,Tags,RemoteTrailers,MediaStreams,Width,Height,ExtraIds,LocalTrailerCount,IsHD,SpecialFeatureCount,Trickplay,Chapters"
    wege = ["/UserViews", "/Users/{u}/Views?includeExternalContent=false", "/UserViews/GroupingOptions", "/Items/Root", "/Items/Counts", "/Items?" + karte,
            "/Library/VirtualFolders", "/Library/MediaFolders", "/Library/PhysicalPaths", "/Users/Me", "/Users", "/Users/Public", "/Persons?limit=20&fields=PrimaryImageAspectRatio",
            "/Persons?searchTerm=pac", "/Persons?personTypes=Director", "/Persons/Al%20Pacino", "/Persons/Niemand", "/Studios?fields=ItemCounts", "/Studios?parentId={serien}", "/Genres?fields=ItemCounts",
            "/Genres?parentId={filme}&sortBy=SortName", "/Genres/Drama", "/Genres/GibtEsNicht", "/MusicGenres?fields=ItemCounts", "/MusicGenres/Rock", "/Artists?fields=ItemCounts", "/Artists/AlbumArtists?parentId={musik}",
            "/Artists/Testk%C3%BCnstler", "/Years?parentId={filme}", "/Years?sortOrder=Descending", "/Years/1999", "/Trailers", "/Search/Hints?searchTerm=ma", "/Search/Hints?searchTerm=pacino&includePeople=true",
            "/Search/Hints?searchTerm=drama&includeGenres=true&limit=5", "/Search/Hints?searchTerm=heat&includeItemTypes=Movie", "/Items/Latest?limit=16&" + karte, "/Items/Latest?groupItems=false&limit=30",
            "/Shows/NextUp?limit=24&" + karte + "&enableTotalRecordCount=false&disableFirstEpisode=false&enableResumable=false", "/Shows/NextUp?seriesId={bb}", "/Shows/NextUp?enableResumable=true", "/Shows/NextUp?enableRewatching=true",
            "/Shows/Upcoming", "/UserItems/Resume?limit=12&recursive=true&" + karte + "&enableTotalRecordCount=false&mediaTypes=Video", "/Users/{u}/Items/Resume?mediaTypes=Audio", "/UserItems/Resume?parentId={serien}",
            "/Items/Filters?parentId={filme}&includeItemTypes=Movie", "/Items/Filters2?parentId={filme}&includeItemTypes=Movie", "/Items/Filters2?parentId={serien}&includeItemTypes=Series", "/Items/Filters?parentId={serien}",
            "/Items?ids={matrix},{heat},{bb},{f11}&" + viel, "/Items?ids={heat},{matrix}", "/Items?recursive=true&filters=IsFavorite&includeItemTypes=Movie,Series,Episode,MusicAlbum&" + karte,
            "/Items?recursive=true&isPlayed=true&includeItemTypes=Movie,Episode", "/Items?recursive=true&filters=IsUnplayed&includeItemTypes=Movie,Series", "/Items?recursive=true&filters=IsResumable", "/Items?recursive=true&filters=Likes",
            "/Items?recursive=true&searchTerm=breaking&limit=24&includeItemTypes=Series,Episode&" + karte, "/Items?searchTerm=heat", "/Items?recursive=true&person=Al%20Pacino", "/Items?recursive=true&genres=Drama|Krimi&includeItemTypes=Movie,Series&sortBy=SortName",
            "/Items?recursive=true&years=1999,1995&sortBy=ProductionYear,SortName&sortOrder=Descending,Ascending", "/Items?recursive=true&officialRatings=FSK-16", "/Items?recursive=true&studios=Warner", "/Items?recursive=true&tags=raub",
            "/Items?recursive=true&nameStartsWith=h&includeItemTypes=Movie", "/Items?recursive=true&nameLessThan=A&includeItemTypes=Movie,Series", "/Items?recursive=true&isHd=true&includeItemTypes=Movie", "/Items?recursive=true&hasSubtitles=true",
            "/Items?recursive=true&hasTrailer=true", "/Items?recursive=true&hasTmdbId=true&includeItemTypes=Movie&fields=ProviderIds", "/Items?recursive=true&videoTypes=VideoFile&limit=3&startIndex=2&sortBy=SortName", "/Items?recursive=true&isMissing=true",
            "/Items?recursive=true&minCommunityRating=8&includeItemTypes=Movie", "/Items?recursive=true&includeItemTypes=Movie&collapseBoxSetItems=true", "/Items?parentId={filme}&sortBy=SortName&startIndex=1&limit=2&" + karte,
            "/Items?recursive=true&includeItemTypes=BoxSet&fields=ChildCount", "/Items?recursive=true&includeItemTypes=Playlist&fields=ChildCount", "/Items?recursive=true&excludeItemTypes=Audio,Photo,Movie&sortBy=DateCreated,SortName&limit=10",
            "/Items?recursive=true&mediaTypes=Audio&sortBy=AlbumArtist,Album,ParentIndexNumber,IndexNumber,SortName", "/Items?recursive=true&mediaTypes=Photo", "/Items?artistIds={kuenstler}&recursive=true", "/Items?albumIds={album}&recursive=true",
            "/Items?albumArtistIds={kuenstler}&recursive=true&includeItemTypes=MusicAlbum", "/Items?recursive=true&imageTypes=Thumb", "/Items?adjacentTo={f12}&parentId={bb1}", "/Items/{gibtsnicht}", "/Items?parentId={gibtsnicht}",
            "/Shows/{bb}/Seasons?fields=ItemCounts,PrimaryImageAspectRatio,ChildCount", "/Shows/{bb}/Seasons?isSpecialSeason=true", "/Shows/{bb}/Episodes?seasonId={bb1}&" + karte + ",Overview", "/Shows/{bb}/Episodes?season=1", "/Shows/{bb}/Episodes",
            "/Shows/{bb}/Episodes?startItemId={f12}&limit=2", "/Shows/{bb}/Episodes?adjacentTo={f12}", "/Shows/{bb}/Episodes?isMissing=true", "/Shows/{gibtsnicht}/Seasons", "/Shows/{bb}/Episodes?sortBy=Random&limit=0",
            "/Playlists/{liste}", "/Playlists/{liste}/Items?" + karte, "/Playlists/{liste}/Users", "/Items/{f11}/Ancestors", "/Items/{lied}/Ancestors", "/Items/{matrix}/Collections", "/Items/{fight}/LocalTrailers", "/Items/{fight}/SpecialFeatures",
            "/Items/{matrix}/Intros", "/Items/{bb1}/ThemeMedia?inheritFromParent=true", "/Items/{matrix}/ThemeSongs", "/Items/{matrix}/ThemeVideos", "/Videos/{matrix}/AdditionalParts", "/Items/{heat}/Similar?limit=12", "/Items/{bb}/Similar?limit=12",
            "/Artists/{kuenstler}/Similar", "/Albums/{album}/Similar", "/Movies/Recommendations", "/Items/Suggestions?limit=6&type=Movie", "/Items/{album}/InstantMix?limit=10", "/UserItems/{matrix}/UserData", "/UserItems/{bb}/UserData",
            "/MediaSegments/{matrix}", "/Items/{heat}/ExternalIdInfos", "/Items/{heat}/MetadataEditor", "/Items/{bb}/MetadataEditor", "/Items/{heat}/Images", "/DisplayPreferences/usersettings?userId={u}&client=emby"]
    for k in ("filme", "serien", "musik", "fotos", "sammlung", "liste", "album", "kuenstler", "bb", "bb1", "dark"):
        wege.append("/Items?parentId={%s}&%s" % (k, karte + ",ChildCount,RecursiveItemCount"))
        wege.append("/Items?parentId={%s}&recursive=true&sortBy=SortName" % k)
    for k in list(I):
        wege.append("/Items/{%s}" % k)
        if k in ("matrix", "bb", "f11", "filme", "sammlung"):
            wege.append("/Users/{u}/Items/{%s}" % k)
    I["gibtsnicht"] = "0123456789abcdef0123456789abcdef"

    erg = {"ids": I, "benutzer": {k: v[1] for k, v in leute.items()}, "antworten": {}}
    for name, (t, u) in leute.items():
        ruf.geraet = "vergleich" if name == "admin" else "vergleich-" + name
        for w in dict.fromkeys(wege):
            p = w.format(u=u, **I)
            s, b = ruf("GET", p, t, roh=True)
            erg["antworten"][name + " " + p] = {"weg": w, "status": s, "body": b}
finally:
    sh("docker", "stop", "-t", "30", N)
    sh("docker", "rm", N)

with open(os.path.join(W, "antworten.json"), "w") as f:
    json.dump(erg, f, ensure_ascii=False)
import sqlite3
c = sqlite3.connect(os.path.join(W, "data/jellyfin.db"))
c.execute('UPDATE "Devices" SET "AccessToken" = \'x\' || "Id"')
c.execute('DELETE FROM "ActivityLogs"')
c.commit()
c.execute("PRAGMA wal_checkpoint(TRUNCATE)")
c.execute("VACUUM")
c.execute("PRAGMA journal_mode=DELETE")
c.close()
with tarfile.open(os.path.join(ziel, "vergleich.tar.gz"), "w:gz") as t:
    t.add(os.path.join(W, "antworten.json"), "antworten.json")
    t.add(os.path.join(W, "data/jellyfin.db"), "data/jellyfin.db")
    t.add(os.path.join(W, "data/device.txt"), "data/device.txt")
    t.add(os.path.join(W, "root"), "root")
    for d, _, l in os.walk(os.path.join(W, "config")):
        for n in l:
            p = os.path.join(d, n)
            if os.path.getsize(p) < 100_000:
                t.add(p, os.path.relpath(p, W))
z = {}
for v in erg["antworten"].values():
    z[v["status"]] = z.get(v["status"], 0) + 1
print("Antworten:", len(erg["antworten"]), z)
