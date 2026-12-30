# vergleicht für jede Route des Vertrags die Antwort ohne Anmeldung und als normaler Benutzer mit dem Original
import json,sys,urllib.request,urllib.error,re,concurrent.futures as cf,uuid
spec=json.load(open(sys.argv[1])); O,N=sys.argv[2:4]
H='MediaBrowser Client="Rechte", Device="Test", DeviceId="rechte", Version="1"'
def r(b,m,p,h=H,body=None):
    q=urllib.request.Request(b+p,method=m,data=None if m in("GET","HEAD") else (body if body is not None else b"{}"),headers={"Authorization":h,"Content-Type":"application/json"})
    try:
        with urllib.request.urlopen(q,timeout=15) as a: return a.status,a.read(4000)
    except urllib.error.HTTPError as e: return e.code,e.read(300)
    except Exception as e: return type(e).__name__,b""
def anmelden(b,n,p):
    s,t=r(b,"POST","/Users/AuthenticateByName",body=json.dumps({"Username":n,"Pw":p}).encode()); assert s==200,(b,n,s,t)
    q=urllib.request.Request(b+"/Users/AuthenticateByName",method="POST",data=json.dumps({"Username":n,"Pw":p}).encode(),headers={"Authorization":H,"Content-Type":"application/json"})
    d=json.load(urllib.request.urlopen(q)); return H+f', Token="{d["AccessToken"]}"',d["User"]["Id"]
admin={}; nutzer={}; ids={}
for b,(an,ap) in ((O,("admin","test1234")),(N,tuple(sys.argv[4:6]))):
    admin[b],ids[b]=anmelden(b,an,ap)
    n="r"+uuid.uuid4().hex[:6]; s,t=r(b,"POST","/Users/New",admin[b],json.dumps({"Name":n,"Password":"rechte-1x"}).encode()); assert s==200,(s,t)
    nutzer[b]=anmelden(b,n,"rechte-1x")[0]
fremd={b:ids[b] for b in ids}
def pfad(p,b):
    p=re.sub(r"\{userId\}",fremd[b],p); p=re.sub(r"\{[^}]*[iI]d\}","11111111111111111111111111111111",p); return re.sub(r"\{[^}]*\}","1",p)
weg=("/System/Shutdown","/System/Restart","/Sessions/Logout","/socket")
faelle=[(p,m.upper()) for p,o in spec["paths"].items() for m in o if m in("get","post","delete","head","put","patch") and p not in weg]
kl=lambda s:"zu" if s in(401,403) else "offen"
def eins(f):
    p,m=f; e=[]
    for w,h in (("ohne",{O:H,N:H}),("nutzer",nutzer)):
        for z in ("",)+(("?userId=X",) if m=="GET" and w=="nutzer" else ()):
            a,b=(r(x,m,pfad(p,x)+z.replace("X",fremd[x]),h[x]) for x in (O,N)); e.append((w+z[:7],a[0],b[0],b[1][:90]))
    return p,m,e
n=0
with cf.ThreadPoolExecutor(8) as ex:
    for p,m,e in ex.map(eins,faelle):
        for w,a,b,t in e:
            n+=1
            if kl(a)!=kl(b) or b in(500,) and a!=500 or isinstance(b,str): print(f"{w:13} {m:6} {p:70} Original {a} wir {b} {t if b!=401 else ''}")
print(len(faelle),"Routen,",n,"Vergleiche")
