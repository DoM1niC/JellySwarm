#!/usr/bin/env python3
"""erzeugen.py <ref> <medien> <ziel>: startet eine Kopie des Referenzservers mit schwierigeren Spuren, Netzadressen und Benutzern mit
eingeschränkten Rechten und sichert Datenbank, Einstellungen und Antworten als original.tar.gz. Aufruf über erzeugen.sh."""
import glob, json, os, re, shutil, sqlite3, subprocess, sys, tarfile, time, urllib.error, urllib.request

ref, medien, ziel = sys.argv[1:4]
B, N, W = "http://127.0.0.1:18098", "instant-wiedergabe", os.path.join(ziel, "daten")
DB = os.path.join(W, "data/jellyfin.db")
FERN = {"X-Forwarded-For": "8.8.8.8"}


def ruf(m, p, tok="", body=None, kopf={}, geraet="wiedergabe"):
    r = urllib.request.Request(B + p, method=m, data=None if body is None else body.encode() if isinstance(body, str) else json.dumps(body).encode())
    r.add_header("Authorization", f'MediaBrowser Client="Test", Device="Test", DeviceId="{geraet}", Version="1"' + (f', Token="{tok}"' if tok else ""))
    if body is not None:
        r.add_header("Content-Type", "application/json")
    for k, v in kopf.items():
        r.add_header(k, v)
    try:
        with urllib.request.urlopen(r, timeout=120) as a:
            return a.status, dict(a.headers), a.read(1 << 22)
    except urllib.error.HTTPError as e:
        return e.code, dict(e.headers), e.read()


def ok(*a, **k):
    s, _, b = ruf(*a, **k)
    if s >= 400:
        raise SystemExit(f"{a[:2]}: {s} {b[:300]}")
    return json.loads(b) if b else None


def docker(*a):
    subprocess.run(["docker", *a], check=True, stdout=subprocess.DEVNULL)


def start():
    docker("run", "-d", "--name", N, "--memory", "3g", "--cpus", "4", "-p", "127.0.0.1:18098:8096", "-v", f"{W}:/config", "-v", f"{medien}:/medien:ro", "jellyfin/jellyfin:12.4")
    for _ in range(90):
        try:
            json.loads(urllib.request.urlopen(B + "/Users/Public", timeout=2).read())  # /health antwortet schon vor dem Start
            return
        except (OSError, ValueError):
            time.sleep(1)
    raise SystemExit("Server startet nicht")


def stop():
    docker("stop", "-t", "60", N)
    docker("rm", N)


def setze(datei, name, wert):
    p = os.path.join(W, "config", datei)
    t = open(p, encoding="utf-8-sig").read()
    t, n = re.subn(rf"<{name}\s*/>|<{name}>.*?</{name}>", lambda _: f"<{name}>{wert}</{name}>", t, flags=re.S)
    if n != 1:
        raise SystemExit(f"{datei}: {name} {n}-mal")
    open(p, "w", encoding="utf-8").write(t)


shutil.copytree(ref, W, ignore=shutil.ignore_patterns("cache", "log", "transcodes", "*.db*"))
a = sqlite3.connect(f"file:{ref}/data/jellyfin.db?mode=ro", uri=True)
b = sqlite3.connect(DB)
a.backup(b)
a.close(), b.close()
setze("network.xml", "KnownProxies", "<string>127.0.0.1</string><string>172.16.0.0/12</string>")
setze("system.xml", "RemoteClientBitrateLimit", "8000000")

# Eine Netzadresse und ein Dateiname mit allem, was in Kopfzeilen Ärger macht
os.makedirs(f"{W}/netz/Netzfilm (2020)"), os.makedirs(f"{W}/netz/Seltsam (2021)")
SELTSAM = "Äö (x) 100% $€ [a]; b=c, d'e 😀.mp4"
shutil.copy(glob.glob(f"{medien}/Filme/Fight Club*/trailers/Trailer.mp4")[0], f"{W}/netz/Seltsam (2021)/{SELTSAM}")
start()
try:
    tok = ok("POST", "/Users/AuthenticateByName", body={"Username": "admin", "Pw": "test1234"})["AccessToken"]
    alle = ok("GET", "/Items?recursive=true&fields=Path&includeItemTypes=Movie,Episode,Audio,Photo,Series", tok)["Items"]
    I = {k: next(i["Id"] for i in alle if t in i["Path"]) for k, t in dict(
        matrix="The Matrix", heat="Heat (1995).mkv", inception="Inception", fight="Fight Club (1999).mkv", inter="Interstellar", folge="S01E01.mkv",
        lied="01 - Lied 1", flac="Flac-Lied", foto="bild1", serie="Breaking Bad (2008)").items() if any(t in i["Path"] for i in alle)}
    open(f"{W}/netz/Netzfilm (2020)/Netzfilm (2020).strm", "w").write(f"http://127.0.0.1:8096/Videos/{I['matrix']}/stream.mp4?static=true")
    lib = {"LibraryOptions": {"Enabled": True, "PathInfos": [{"Path": "/config/netz"}], "EnableInternetProviders": False,
                              "TypeOptions": [{"Type": "Movie", "MetadataFetchers": [], "ImageFetchers": []}]}}
    ok("POST", "/Library/VirtualFolders?name=Netz&collectionType=movies&refreshLibrary=true", tok, lib)
    for _ in range(60):
        time.sleep(2)
        l = ok("GET", "/Items?recursive=true&fields=Path&includeItemTypes=Movie", tok)["Items"]
        n = {k: next((i["Id"] for i in l if t in i["Path"]), "") for k, t in dict(netz="Netzfilm", seltsam="Seltsam").items()}
        if all(n.values()) and all(t["State"] == "Idle" for t in ok("GET", "/ScheduledTasks", tok)):
            break
    I.update(n)
    ansicht = {v["Name"]: v["Id"] for v in ok("GET", "/UserViews", tok)["Items"]}
    I["ordner"] = ansicht["Filme"]
    leute = {"admin": tok}
    for name, regel, wahl in [
        ("fern", dict(RemoteClientBitrateLimit=3000000), {}),
        ("ohne", dict(EnableVideoPlaybackTranscoding=False, EnableAudioPlaybackTranscoding=False), {}),
        ("starr", dict(EnableVideoPlaybackTranscoding=False, EnableAudioPlaybackTranscoding=False, EnablePlaybackRemuxing=False), {}),
        ("kind", dict(EnableAllFolders=False, EnabledFolders=[ansicht["Musik"]], EnableContentDownloading=False), {}),
        ("englisch", dict(ForceRemoteSourceTranscoding=True), dict(AudioLanguagePreference="eng", SubtitleLanguagePreference="ger", SubtitleMode="Always", PlayDefaultAudioTrack=False)),
        ("deutsch", {}, dict(AudioLanguagePreference="ger", SubtitleLanguagePreference="eng", SubtitleMode="Smart", PlayDefaultAudioTrack=True)),
    ]:
        u = ok("POST", "/Users/New", tok, {"Name": name, "Password": "test1234"})
        ok("POST", f"/Users/{u['Id']}/Policy", tok, dict(u["Policy"], **regel))
        ok("POST", f"/Users/Configuration?userId={u['Id']}", tok, dict(u["Configuration"], **wahl))
        leute[name] = ok("POST", "/Users/AuthenticateByName", body={"Username": name, "Pw": "test1234"}, geraet="wiedergabe-" + name)["AccessToken"]
        I["u-" + name] = u["Id"]
    ok("POST", "/Auth/Keys?app=Pruefung", tok)
    leute["schluessel"] = ok("GET", "/Auth/Keys", tok)["Items"][0]["AccessToken"]
    time.sleep(5)
    stop()

    # Spuren, die sich mit Testbildern nicht erzeugen lassen
    d = sqlite3.connect(DB)
    gross = str(__import__("uuid").UUID(I["inter"])).upper()
    d.execute("DELETE FROM ActivityLogs")
    d.execute("DELETE FROM MediaStreamInfos WHERE ItemId=?", (gross,))
    spalten = "ItemId,StreamIndex,StreamType,Codec,Language,Title,IsDefault,IsForced,IsExternal,IsHearingImpaired,Profile,Level,Width,Height,BitRate,BitDepth,PixelFormat,ColorPrimaries,ColorSpace,ColorTransfer,AverageFrameRate,RealFrameRate,AspectRatio,RefFrames,IsAvc,Channels,ChannelLayout,SampleRate,TimeBase,IsInterlaced"
    leer = dict.fromkeys(spalten.split(","))
    leer.update(ItemId=gross, IsDefault=0, IsForced=0, IsExternal=0, IsHearingImpaired=0, TimeBase="1/1000", IsInterlaced=0)
    for n, s in enumerate([
        dict(StreamType=1, Codec="hevc", Profile="Main 10", Level=153, Width=3840, Height=1600, BitRate=48000000, BitDepth=10, PixelFormat="yuv420p10le", ColorPrimaries="bt2020", ColorSpace="bt2020nc", ColorTransfer="smpte2084", AverageFrameRate=23.976025, RealFrameRate=23.976025, AspectRatio="2.40:1", RefFrames=1, IsAvc=0, IsDefault=1),
        dict(StreamType=0, Codec="truehd", Language="eng", Title="Atmos", BitRate=4000000, BitDepth=24, Channels=8, ChannelLayout="7.1", SampleRate=48000, IsDefault=1),
        dict(StreamType=0, Codec="ac3", Language="ger", BitRate=640000, Channels=6, ChannelLayout="5.1", SampleRate=48000),
        dict(StreamType=0, Codec="aac", Language="eng", Title="Kommentar", Profile="LC", BitRate=192000, Channels=2, ChannelLayout="stereo", SampleRate=48000),
        dict(StreamType=2, Codec="PGSSUB", Language="ger", IsForced=1, IsDefault=1, Width=1920, Height=1080),
        dict(StreamType=2, Codec="ass", Language="eng", Title="Voll"),
        dict(StreamType=2, Codec="subrip", Language="eng", IsHearingImpaired=1),
    ]):
        z = dict(leer, StreamIndex=n, **s)
        d.execute(f"INSERT INTO MediaStreamInfos ({spalten}) VALUES ({','.join('?' * len(z))})", list(z.values()))
    d.execute("INSERT INTO AttachmentStreamInfos (ItemId, \"Index\", Codec, FileName, MimeType) VALUES (?, 7, 'ttf', 'Schrift.ttf', 'application/x-truetype-font')", (gross,))
    d.commit(), d.close()
    start()
    # Gemerkte Spuren
    for i, ton, text in [("inter", 2, 6), ("heat", 2, -1)]:
        for w in ("/Sessions/Playing", "/Sessions/Playing/Progress"):
            ok("POST", w, leute["deutsch"], {"ItemId": I[i], "MediaSourceId": I[i], "AudioStreamIndex": ton, "SubtitleStreamIndex": text, "PositionTicks": 50000000, "PlayMethod": "DirectPlay", "CanSeek": True}, geraet="wiedergabe-deutsch")

    profile = {os.path.basename(p)[14:-5]: json.load(open(p, encoding="utf-8-sig")) for p in glob.glob(f"{ziel}/DeviceProfile-*.json")}
    quellen = {q: [m["Id"] for m in ok("GET", f"/Items/{I[q]}/PlaybackInfo", tok)["MediaSources"]] for q in ("inception",)}
    I["inception2"] = quellen["inception"][1]
    fragen = []

    def info(item, wer="admin", profil=None, m="POST", q="", fern=False, **body):
        fragen.append(dict(art="info", m=m, pfad=f"/Items/{I.get(item, item)}/PlaybackInfo{q}", wer=wer, profil=profil, body=body or None, fern=fern))

    filme = ("matrix", "heat", "inception", "fight", "inter", "folge", "lied", "flac", "seltsam", "netz")
    for i in filme:
        info(i, m="GET")
        info(i)
        for p in sorted(profile):
            info(i, profil=p)
    for i in ("matrix", "heat", "inception", "fight", "inter", "lied", "netz"):
        for wer in ("fern", "ohne", "starr", "englisch", "deutsch", "kind"):
            for p in ("Chrome", "WebOS-23"):
                info(i, wer, p)
                info(i, wer, p, fern=True)
        info(i, m="GET", wer="deutsch")
        for p in ("Chrome", "AndroidPixel", "Tizen3-stereo", "JellyfinMediaPlayer"):
            info(i, profil=p, fern=True)
            info(i, profil=p, MaxStreamingBitrate=1500000)
            info(i, profil=p, q="?maxStreamingBitrate=700000&enableDirectPlay=false", MaxStreamingBitrate=1500000)
            info(i, profil=p, EnableDirectPlay=False, EnableDirectStream=False, StartTimeTicks=70000000)
            info(i, profil=p, EnableDirectPlay=False, AllowVideoStreamCopy=False, AllowAudioStreamCopy=False, MaxAudioChannels=2)
            info(i, profil=p, EnableTranscoding=False)
    for i, ton, texte in [("heat", 2, (3, 4, 5, -1)), ("inter", 3, (4, 5, 6, -1))]:
        for p in ("Chrome", "AndroidPixel", "Tizen3-stereo", "WebOS-23", "JellyfinMediaPlayer"):
            for t in texte:
                info(i, profil=p, MediaSourceId=I[i], AudioStreamIndex=ton, SubtitleStreamIndex=t)
                info(i, profil=p, MediaSourceId=I[i], SubtitleStreamIndex=t, AlwaysBurnInSubtitleWhenTranscoding=True, EnableDirectPlay=False)
            info(i, profil=p, SubtitleStreamIndex=texte[0])
    for p in ("Chrome", "Tizen3-stereo"):
        info("inception", profil=p, MediaSourceId=I["inception2"])
        info("inception2", profil=p)
        info("inception", profil=p, q=f"?mediaSourceId={I['inception2']}", MediaSourceId=I["inception"])
    info("matrix", profil="Chrome", MediaSourceId=I["heat"])
    info("matrix", profil="Chrome", MediaSourceId=I["matrix"].upper())
    info("matrix", wer="schluessel")
    info("matrix", wer="schluessel", profil="Chrome")
    info("matrix", wer="schluessel", profil="Chrome", UserId=I["u-fern"], fern=True)
    info("matrix", profil="Chrome", UserId=I["u-ohne"])
    info("matrix", wer="fern", profil="Chrome", UserId=I["u-ohne"])
    info("matrix", profil="Chrome", q="?userId=0123456789abcdef0123456789abcdef")
    info("matrix", m="GET", q="?userId=0123456789abcdef0123456789abcdef")
    info("matrix", wer="fern", m="GET", q=f"?userId={I['u-ohne']}")
    info("ordner"), info("serie"), info("foto"), info("0123456789abcdef0123456789abcdef"), info("00000000000000000000000000000000")

    def weg(pfad, m="GET", wer="admin", body=None, **kopf):
        for k, v in I.items():
            pfad = pfad.replace("{" + k + "}", v)
        fragen.append(dict(art="weg", m=m, pfad=pfad, wer=wer, body=body, kopf={k.replace("_", "-"): v for k, v in kopf.items()} or None))

    for i in ("matrix", "heat", "lied", "flac", "foto", "seltsam", "netz", "ordner", "serie"):
        for w in ("File", "Download"):
            weg("/Items/{%s}/%s" % (i, w), Range="bytes=0-9")
    for r in ("bytes=5-", "bytes=-5", "bytes=99999999999-", "bytes=9-0", "Unsinn"):
        weg("/Items/{lied}/File", Range=r)
    for w in ("/Items/{matrix}/File", "/Items/{lied}/Download", "/Items/{lied}/File"):
        for wer in ("kind", "schluessel", ""):
            weg(w, wer=wer, Range="bytes=0-9")
    weg("/Items/{matrix}/File", "HEAD")
    for w in ("/Videos/{matrix}/stream?static=true", "/Videos/{matrix}/stream.mp4?static=true", "/Audio/{lied}/stream?static=true", "/Audio/{lied}/stream.mp3?static=true",
              "/Audio/{lied}/universal?container=mp3", "/Audio/{flac}/universal?container=opus,mp3|mp3,flac", "/Videos/{inception}/stream?static=true&mediaSourceId={inception2}",
              "/Videos/{matrix}/stream?static=true&mediaSourceId={matrix}", "/Videos/{matrix}/stream?static=true&mediaSourceId={heat}", "/Videos/{matrix}/stream?static=true&liveStreamId=abc",
              "/Videos/{ordner}/stream?static=true", "/Videos/0123456789abcdef0123456789abcdef/stream?static=true", "/Videos/abc/stream?static=true", "/Videos/{matrix}/stream.a%2Fb?static=true"):
        for m in ("GET", "HEAD"):
            weg(w, m, Range="bytes=0-9")
        weg(w, wer="", Range="bytes=0-9")
    for q in ("", "?size=1000", "?size=0", "?size=-102400", "?size=1000000000", "?size=a"):
        weg("/Playback/BitrateTest" + q)
    for w in ("/Videos/{matrix}/AdditionalParts", "/Videos/{serie}/AdditionalParts", "/Videos/00000000000000000000000000000000/AdditionalParts", "/Videos/0123456789abcdef0123456789abcdef/AdditionalParts"):
        weg(w), weg(w, wer="kind")
    for w in ("/LiveStreams/Open", "/LiveStreams/Open?openToken=abc_def", "/LiveStreams/Close?liveStreamId=abc", "/LiveStreams/Close"):
        weg(w, "POST")
    for w in ("/Videos/ActiveEncodings", "/Videos/ActiveEncodings?deviceId=a&playSessionId=b", "/Videos/ActiveEncodings?deviceId=a"):
        weg(w, "DELETE"), weg(w, "DELETE", wer="")
    for w in ("/Videos/{matrix}/hls/abc/stream.m3u8", "/Videos/{matrix}/hls/abc/0.ts", "/Audio/{lied}/hls/abc/stream.mp3", "/Audio/{lied}/hls/abc/stream.aac", "/Videos/{matrix}/master.m3u8", "/Videos/{matrix}/main.m3u8",
              "/Videos/{matrix}/live.m3u8", "/Videos/{matrix}/hls1/main/0.ts", "/Audio/{lied}/master.m3u8"):
        weg(w, wer="")
    weg("/Items/{matrix}/PlaybackInfo", "POST", body="{"), weg("/Items/{matrix}/PlaybackInfo", wer=""), weg("/Items/abc/PlaybackInfo")

    merken = ("Content-Type", "Content-Length", "Content-Range", "Accept-Ranges", "Content-Disposition", "Last-Modified")
    for f in fragen:
        body = f["body"]
        if f["art"] == "info" and f["m"] == "POST" and (f["profil"] or body):
            body = dict(body or {}, **({"DeviceProfile": profile[f["profil"]]} if f["profil"] else {}))
        geraet = "wiedergabe" if f["wer"] in ("admin", "", "schluessel") else "wiedergabe-" + f["wer"]
        s, k, b = ruf(f["m"], f["pfad"], leute.get(f["wer"], ""), body, dict(f.get("kopf") or {}, **(FERN if f.get("fern") else {})), geraet)
        f.update(status=s)
        if f["art"] == "info":
            f["antwort"] = json.loads(b) if s == 200 else None
        else:
            f["antwortkopf"] = {n: k[n] for n in merken if n in k}
            if s == 200 and "json" in k.get("Content-Type", ""):
                f["antwort"] = json.loads(b)
    akt = [e for e in ok("GET", "/System/ActivityLog/Entries?limit=200", tok)["Items"] if e["Type"] == "UserDownloadingContent"]
    stop()
    # Danach weiß die Datenbank, was das Original beim Abspielen über die Netzadresse gelernt hat
    a, b = sqlite3.connect(DB), sqlite3.connect(f"{ziel}/jellyfin.db")
    a.backup(b)
    b.execute("DELETE FROM ActivityLogs"), b.execute("DELETE FROM BaseItemImageInfos")
    b.commit(), b.execute("VACUUM"), a.close(), b.close()
    json.dump(dict(ids=I, token=leute, fragen=fragen, protokoll=akt), open(f"{ziel}/antworten.json", "w"), ensure_ascii=False, separators=(",", ":"))
    with tarfile.open(f"{ziel}/original.tar.gz", "w:gz") as t:
        t.add(f"{ziel}/jellyfin.db", "data/jellyfin.db"), t.add(f"{ziel}/antworten.json", "antworten.json")
        for n in ("system.xml", "network.xml", "encoding.xml"):
            if os.path.exists(f"{W}/config/{n}"):
                t.add(f"{W}/config/{n}", "config/" + n)
    print(len(fragen), "Anfragen")
finally:
    subprocess.run(["docker", "logs", "--tail", "15", N], stderr=subprocess.STDOUT) if sys.exc_info()[0] else None
    subprocess.run(["docker", "rm", "-f", N], stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
