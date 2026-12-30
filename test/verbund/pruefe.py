"""Prüft einen frisch gestarteten Instant Server (A) und seine Verbindung zu einem echten Jellyfin (B).
Aufruf: pruefe.py <Adresse A> <Adresse B von hier> <Adresse B von A aus> <Benutzer> <Passwort>"""
import json, sys, time, urllib.error, urllib.parse, urllib.request

A, B, BA, NUTZER, PASSWORT = sys.argv[1:6]
fehler = 0


class Halt(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, *a):
        return None


ohne = urllib.request.build_opener(Halt)


def frage(basis, methode, weg, token="", daten=None, kopf=None, folgen=True):
    r = urllib.request.Request(basis + weg if weg.startswith("/") else weg, method=methode, data=None if daten is None else json.dumps(daten).encode())
    r.add_header("Authorization", 'MediaBrowser Client="Prüfung", Device="x", DeviceId="pruefung", Version="1"'.replace("ü", "ue") + (f', Token="{token}"' if token else ""))
    if daten is not None:
        r.add_header("Content-Type", "application/json")
    for k, v in (kopf or {}).items():
        r.add_header(k, v)
    try:
        a = (urllib.request.urlopen if folgen else ohne.open)(r, timeout=60)
    except urllib.error.HTTPError as e:
        a = e
    b = a.read()
    if "json" in (a.headers.get("Content-Type") or "") and b:
        b = json.loads(b)
    return a.status, a.headers, b


def soll(was, ok, *rest):
    global fehler
    print("ok  " if ok else "FEHL", was, *([] if ok else rest))
    fehler += not ok


for _ in range(60):
    try:
        if frage(A, "GET", "/health")[0] == 200:
            break
    except OSError:
        pass
    time.sleep(0.5)

# Einrichtung wie der Assistent der Oberfläche
st, _, i = frage(A, "GET", "/System/Info/Public")
if not i["StartupWizardCompleted"]:
    soll("Einrichtung: Sprache", frage(A, "POST", "/Startup/Configuration", daten={"UICulture": "en-US", "MetadataCountryCode": "DE", "PreferredMetadataLanguage": "de"})[0] == 204)
    soll("Einrichtung: Benutzer", frage(A, "GET", "/Startup/User")[0] == 200 and frage(A, "POST", "/Startup/User", daten={"Name": "chef", "Password": "test1234"})[0] == 204)
    soll("Einrichtung: Zugriff", frage(A, "POST", "/Startup/RemoteAccess", daten={"EnableRemoteAccess": True})[0] == 204)
    soll("Einrichtung: fertig", frage(A, "POST", "/Startup/Complete")[0] == 204)
st, _, a = frage(A, "POST", "/Users/AuthenticateByName", daten={"Username": "chef", "Pw": "test1234"})
soll("Anmeldung an A", st == 200, st, a)
ta = a["AccessToken"]
st, _, b = frage(B, "POST", "/Users/AuthenticateByName", daten={"Username": NUTZER, "Pw": PASSWORT})
tb = b["AccessToken"]
st, k, _ = frage(A, "GET", "/web/")
soll("Web-Oberfläche", st == 200, st)

for x in frage(A, "GET", "/Instant/Servers", ta)[2]:
    frage(A, "DELETE", "/Instant/Servers/" + x["Id"], ta)
st, _, x = frage(A, "POST", "/Instant/Servers", ta, {"Name": "Original", "Url": BA, "Username": NUTZER, "Password": PASSWORT})
soll("Verbinden", st == 200 and not x["IsInstant"], st, x)
t = time.time()
while time.time() - t < 60:
    s = frage(A, "GET", "/Instant/Servers", ta)[2][0]
    if s.get("DateLastSync") or s["LastError"]:
        break
    time.sleep(0.3)
soll("Abgleich", s.get("DateLastSync") and not s["LastError"], s)

FELDER = "&fields=Genres,People,Studios,MediaSources,MediaStreams,Chapters,Overview,ProviderIds,Tags,Taglines,ProductionLocations,OriginalTitle,SortName,DateCreated"


def titel(basis, token, art):
    l = frage(basis, "GET", f"/Items?recursive=true&includeItemTypes={art}&sortBy=SortName,DateCreated&enableUserData=false{FELDER}", token)[2]["Items"]
    return sorted(l, key=lambda i: (i.get("SortName") or "", i.get("SeriesName") or "", i.get("IndexNumber") or 0, i["DateCreated"]))


def kern(i):
    q = i.get("MediaSources") or []
    return {k: i.get(k) for k in ("Name", "Type", "Overview", "ProductionYear", "OfficialRating", "CommunityRating", "RunTimeTicks", "IndexNumber", "ParentIndexNumber", "SeriesName", "SeasonName", "Genres", "Tags",
        "Taglines", "ProviderIds", "OriginalTitle", "SortName", "DateCreated", "ProductionLocations", "Container", "LocationType", "MediaType", "Album", "Artists", "AlbumArtist", "HasLyrics", "HasSubtitles",
        "PrimaryImageAspectRatio", "Status", "EndDate", "Width", "Height", "IsHD", "ExtraType", "Video3DFormat", "VideoType", "MediaSourceCount", "LocalTrailerCount", "SpecialFeatureCount", "ChildCount")} | {
        "Premiere": None if (i.get("PremiereDate") or "").startswith("0001") else i.get("PremiereDate"), "Leute": [(p["Name"], p.get("Role"), p["Type"]) for p in i.get("People") or []], "Studios": [s["Name"] for s in i.get("Studios") or []],
        "Bilder": sorted(i.get("ImageTags") or {}), "Kulissen": len(i.get("BackdropImageTags") or []), "Kapitel": [(c["StartPositionTicks"], c["Name"]) for c in i.get("Chapters") or []],
        "Quellen": sorted((s["Name"], s.get("Container"), s.get("Size"), s.get("Bitrate"), [(m["Type"], m.get("Codec"), m.get("Language"), m.get("DisplayTitle"), m["Index"], m["IsExternal"], m.get("Profile"), m.get("Level")) for m in s["MediaStreams"]]) for s in q)}


paare = {}
for art in ("Movie", "Series", "Season", "Episode", "MusicAlbum", "Audio", "BoxSet", "Photo", "PhotoAlbum", "MusicVideo", "Video"):
    bei_b, bei_a = titel(B, tb, art), titel(A, ta, art)
    soll(f"{art}: {len(bei_b)} Titel", len(bei_a) == len(bei_b), len(bei_a), [i["Name"] for i in bei_a], [i["Name"] for i in bei_b])
    for i, j in zip(bei_b, bei_a):
        paare[i["Id"]] = j
        x, y = kern(i), kern(j)
        for k in x:
            if x[k] != y[k]:
                soll(f"{art} {i['Name']}: {k}", False, f"\n       B {str(x[k])[:300]}\n       A {str(y[k])[:300]}")

for i in paare.values():
    for art in list(i.get("ImageTags") or {})[:1]:
        st, k, bild = frage(A, "GET", f"/Items/{i['Id']}/Images/{art}?maxWidth=200", ta)
        soll(f"Bild {i['Name']}", st == 200 and k["Content-Type"].startswith("image/") and len(bild) > 100, st, k["Content-Type"])

PROFIL = {"MaxStreamingBitrate": 20000000, "DirectPlayProfiles": [{"Container": "mp4,mkv,mp3,flac", "Type": t} for t in ("Video", "Audio")], "SubtitleProfiles": [{"Format": "vtt", "Method": "External"}],
    "TranscodingProfiles": [{"Container": "ts", "Type": "Video", "VideoCodec": "h264", "AudioCodec": "aac", "Protocol": "hls", "Context": "Streaming", "MaxAudioChannels": "2"},
                            {"Container": "mp3", "Type": "Audio", "AudioCodec": "mp3", "Protocol": "http", "Context": "Streaming"}]}


def spiele(i, modus):
    n, art = i["Name"], i["MediaType"]
    st, _, r = frage(A, "POST", f"/Items/{i['Id']}/PlaybackInfo", ta, {"DeviceProfile": PROFIL})
    if st != 200 or not r["MediaSources"]:
        return soll(f"{modus} {n}: PlaybackInfo", False, st, r)
    q = r["MediaSources"][0]
    weg = f"/{'Videos' if art == 'Video' else 'Audio'}/{i['Id']}/stream?static=true&mediaSourceId={q['Id']}&ApiKey={ta}"
    st, k, d = frage(A, "GET", weg, kopf={"Range": "bytes=0-999"}, folgen=False)
    if modus == "direct":
        soll(f"{modus} {n}: Weiterleitung", st == 302 and k["Location"].startswith(BA) and ta not in k["Location"], st, k.get("Location"))
        st, k, d = frage(A, "GET", weg, kopf={"Range": "bytes=0-999"})
    soll(f"{modus} {n}: Datei", st == 206 and len(d) == 1000 and k["Content-Range"].endswith("/" + str(q["Size"])), st, len(d), k.get("Content-Range"))
    for m in q["MediaStreams"]:
        if m["Type"] == "Subtitle" and m.get("DeliveryUrl"):
            st, _, u = frage(A, "GET", m["DeliveryUrl"])
            soll(f"{modus} {n}: Untertitel {m['Index']}", st == 200 and u.startswith(b"WEBVTT"), st, u[:100], m["DeliveryUrl"])
    st, _, r = frage(A, "POST", f"/Items/{i['Id']}/PlaybackInfo", ta, {"DeviceProfile": PROFIL | {"DirectPlayProfiles": []}, "EnableDirectPlay": False, "EnableDirectStream": False, "AllowVideoStreamCopy": False})
    z = r["MediaSources"][0].get("TranscodingUrl")
    if not z:
        return soll(f"{modus} {n}: Umwandlung", False, r["MediaSources"][0])
    adresse = A + z
    for schritt in ("Einstieg", "Liste", "Abschnitt") if art == "Video" else ("Ton",):
        st, k, d = frage(A, "GET", adresse)
        if st != 200 or len(d) < 50:
            return soll(f"{modus} {n}: {schritt}", False, st, adresse, d[:300])
        if schritt in ("Einstieg", "Liste"):
            adresse = urllib.parse.urljoin(adresse, [z for z in d.decode().splitlines() if z and z[0] != "#"][0])
    soll(f"{modus} {n}: umgewandelt, {len(d)} Bytes", d[0] == 0x47 if art == "Video" else len(d) > 1000)
    soll(f"{modus} {n}: beendet", frage(A, "DELETE", f"/Videos/ActiveEncodings?deviceId=pruefung&playSessionId={r['PlaySessionId']}", ta)[0] == 204)


for modus in ("proxy", "direct"):
    frage(A, "POST", "/Instant/Servers/" + s["Id"], ta, {"Mode": modus})
    gesehen = set()
    for i in paare.values():
        if i.get("MediaType") in ("Video", "Audio") and i["Type"] not in gesehen and i.get("MediaSources"):
            gesehen.add(i["Type"])
            spiele(i, modus)
    fassungen = next((i for i in paare.values() if len(i.get("MediaSources") or []) > 1), None)
    if fassungen:
        for q in fassungen["MediaSources"]:
            st, k, _ = frage(A, "GET", f"/Videos/{fassungen['Id']}/stream?static=true&mediaSourceId={q['Id']}&ApiKey={ta}", kopf={"Range": "bytes=0-9"})
            soll(f"{modus} {fassungen['Name']}: Fassung {q['Name']}", st == 206 and k["Content-Range"].endswith("/" + str(q["Size"])), st, k.get("Content-Range"), q["Size"])

for weg in ("/Users/Me", "/UserViews", "/Items/Counts", "/Items/Latest?limit=5", "/Shows/NextUp", "/UserItems/Resume", "/Search/Hints?searchTerm=matrix", "/Persons?limit=3", "/Genres", "/ScheduledTasks", "/System/Info", "/Sessions", "/Plugins",
            "/System/ActivityLog/Entries", "/Library/VirtualFolders", "/web/ConfigurationPages", "/web/ConfigurationPage?name=Verbundene%20Server", "/Localization/Options", "/Branding/Configuration"):
    st = frage(A, "GET", weg, ta)[0]
    soll(weg, st == 200, st)
print(f"{fehler} Fehler")
sys.exit(fehler > 0)
