"""Verbindet drei frische Instant Server mit einem Schlüssel und prüft, dass jeder die Titel der anderen zeigt und abspielt.
Aufruf: schluessel.py <IP A> <IP B> <IP C>"""
import json, sys, time, urllib.error, urllib.parse, urllib.request

fehler = 0


def frage(basis, methode, weg, token="", daten=None, kopf=None):
    r = urllib.request.Request(basis + weg, method=methode, data=None if daten is None else json.dumps(daten).encode(), headers=kopf or {})
    r.add_header("Authorization", 'MediaBrowser Client="Pruefung", Device="x", DeviceId="pruefung", Version="1"' + (f', Token="{token}"' if token else ""))
    if daten is not None:
        r.add_header("Content-Type", "application/json")
    try:
        a = urllib.request.urlopen(r, timeout=60)
    except urllib.error.HTTPError as e:
        a = e
    b = a.read()
    if "json" in (a.headers.get("Content-Type") or "") and b:
        b = json.loads(b)
    return a.status, b


def soll(was, ok, *rest):
    global fehler
    print("ok  " if ok else "FEHL", was, *([] if ok else rest), flush=True)
    fehler += not ok


def warte(f, sekunden=25):
    ende = time.time() + sekunden
    while not (r := f()) and time.time() < ende:
        time.sleep(0.5)
    return r


class Server:
    def __init__(self, name, ip, art, titel, ordner):
        self.name, self.titel, self.url = name, titel, f"http://{ip}:8096"

        def da():
            try:
                return frage(self.url, "GET", "/health")[0] == 200
            except OSError:
                return False
        soll(f"{name} läuft", warte(da))
        frage(self.url, "GET", "/Startup/User")
        frage(self.url, "POST", "/Startup/Configuration", daten={"ServerName": name, "UICulture": "de", "MetadataCountryCode": "DE", "PreferredMetadataLanguage": "de"})
        frage(self.url, "POST", "/Startup/User", daten={"Name": "chef", "Password": "test1234"})
        frage(self.url, "POST", "/Startup/Complete")
        self.token = frage(self.url, "POST", "/Users/AuthenticateByName", daten={"Username": "chef", "Pw": "test1234"})[1]["AccessToken"]
        st, a = self.frage("POST", "/Library/VirtualFolders?" + urllib.parse.urlencode({"name": titel, "collectionType": art, "refreshLibrary": "true", "paths": ordner}),
                           {"LibraryOptions": {"TypeOptions": []}})
        soll(f"{name}: Bibliothek {titel}", st == 204, st, a)

    def frage(self, methode, weg, daten=None, kopf=None):
        return frage(self.url, methode, weg, self.token, daten, kopf)

    def titel_ids(self, arten="Movie,Series,MusicAlbum"):
        return {(i["Type"], i["Name"]): i["Id"] for i in self.frage("GET", f"/Items?recursive=true&includeItemTypes={arten}")[1]["Items"]}


a, b, c = alle = [Server("Wohnzimmer", sys.argv[1], "movies", "Filme", "/medien/Filme"), Server("Büro", sys.argv[2], "tvshows", "Serien", "/medien/Serien"),
                  Server("Keller", sys.argv[3], "music", "Musik", "/medien/Musik")]
eigen = []
for s in alle:
    # Erst nach dem Einlesen stehen die endgültigen Namen fest
    warte(lambda: s.titel_ids() and all(x["State"] == "Idle" for x in s.frage("GET", "/ScheduledTasks")[1] if x["Key"] == "RefreshLibrary"))
    eigen.append(set(s.titel_ids()))
soll("jeder hat eigene Titel", all(eigen), eigen)

st, k = a.frage("POST", "/Instant/Keys", {"Url": a.url, "Hours": 1})
soll("Schlüssel erstellt", st == 200, st, k)
for s, erwartet in (b, 1), (c, 2):
    st, r = s.frage("POST", "/Instant/Join", {"Key": k["Key"], "Url": s.url})
    soll(f"{s.name} tritt bei", st == 200 and len(r) == erwartet and not any(x["Error"] or x["Warning"] for x in r), st, r)
summe = set().union(*eigen)
for s in alle:
    soll(f"{s.name} zeigt alle Titel", warte(lambda: set(s.titel_ids()) >= summe), summe - set(s.titel_ids()))
    l = s.frage("GET", "/Instant/Servers")[1]
    soll(f"{s.name} kennt die beiden anderen", len(l) == 2 and all(x["Access"] and x["IsInstant"] and not x["LastError"] for x in l), l)
    konten = [u["Name"] for u in s.frage("GET", "/Users")[1]]
    soll(f"{s.name}: ein Konto je Server", sorted(konten) == sorted(["chef"] + ["Server " + x.name for x in alle if x is not s]), konten)

film = c.titel_ids("Movie").popitem()
st, p = c.frage("POST", f"/Items/{film[1]}/PlaybackInfo", {"DeviceProfile": {"DirectPlayProfiles": [{"Type": "Video"}]}})
quelle = p["MediaSources"][0]
st, daten = c.frage("GET", f"/Videos/{film[1]}/stream?static=true&mediaSourceId={quelle['Id']}", kopf={"Range": "bytes=0-65535"})
soll(f"{c.name} spielt {film[0][1]} von {a.name}", st in (200, 206) and len(daten) >= 65536, st, len(daten))
soll("Schlüssel zweimal eingelöst", a.frage("GET", "/Instant/Keys")[1]["Keys"][0]["Uses"] == 2)

weg = next(x for x in b.frage("GET", "/Instant/Servers")[1] if x["Name"] == c.name)
soll("Trennen", b.frage("DELETE", "/Instant/Servers/" + weg["Id"])[0] == 204)
soll("beide Seiten getrennt", warte(lambda: len(c.frage("GET", "/Instant/Servers")[1]) == 1 and not eigen[1] & set(c.titel_ids())))
soll("A bleibt mit beiden verbunden", len(a.frage("GET", "/Instant/Servers")[1]) == 2)
print(f"{fehler} Fehler")
sys.exit(fehler > 0)
