package auth

import (
	"errors"
	"fmt"
	"html/template"
	"net/http"
	"net/url"
	"strings"
)

// pageData ist alles, was in die Antwortseite kommt; html/template maskiert es je nach Stelle. Adressen sind immer relativ zum eigenen
// Server, nie aus der Anfrage übernommen.
type pageData struct {
	Code, Provider, Username string
	Linking                  bool
	Target                   string
	Challenge                string       // targetNative, für den nächsten Versuch
	Open                     template.URL // targetNative: Rückruf der App

	Nonce, Lang, Base, Version, Message, Retry string
	T                                          map[string]string
}

// Von wo die Anmeldung kommt: der Weboberfläche des Originals, der Verwaltung, der eigenen Oberfläche unter /app oder der Android-App,
// die dafür den Browser des Geräts öffnet und über ihr eigenes Schema zurückgerufen wird.
const targetWeb, targetAdmin, targetApp, targetNative = "", "admin", "app", "native"

const nativeURL = "jellyswarm://sso"

func targetOf(q url.Values) string {
	if q.Has("native") {
		return targetNative
	}
	if q.Get("manage") == "true" {
		return targetAdmin
	}
	if q.Get("app") == "true" {
		return targetApp
	}
	return targetWeb
}

var pageTexts = map[string]map[string]string{
	"de": {
		"wait": "Anmeldung läuft …", "noscript": "Bitte JavaScript einschalten, um die Anmeldung abzuschließen.", "back": "Zur Anmeldeseite",
		"retry": "Erneut versuchen", "failed": "Die Anmeldung ist fehlgeschlagen.", "storage": "Der Browser erlaubt dieser Seite keinen Speicher.",
		"ask": "Mit deinem Konto verknüpfen:", "link": "Verknüpfen", "nologin": "Bitte zuerst anmelden und dann verknüpfen.",
		"done": "Fertig. Weiter geht es in der App.", "open": "App öffnen", "app": "In der App als %s anmelden?", "login": "Anmelden",
	},
	"en": {
		"wait": "Logging in…", "noscript": "Please enable JavaScript to complete the login.", "back": "Go to the login page",
		"retry": "Try again", "failed": "The login failed.", "storage": "Your browser does not allow this page to store data.",
		"ask": "Link to your account:", "link": "Link", "nologin": "Please sign in first, then link.",
		"done": "Done. Continue in the app.", "open": "Open the app", "app": "Sign in to the app as %s?", "login": "Sign in",
	},
}

var englishErrors = []struct {
	err  error
	text string
}{
	{errExpired, "The login has expired or was started in another browser."},
	{errIDP, "The login service did not respond as expected."},
	{ErrNotAllowed, "Your account does not have access."},
	{ErrNotFound, "This login provider does not exist."},
	{ErrServerBusy, "The server is busy, please try again."},
}

// fail zeigt einen Fehler. Einzelheiten stehen nur im Log.
func (s *SSO) fail(w http.ResponseWriter, r *http.Request, provider, target, challenge string, err error) {
	code, text := Status(err)
	switch {
	case errors.Is(err, errExpired):
		code, text = http.StatusBadRequest, errExpired.Error()
	case errors.Is(err, errIDP):
		code, text = http.StatusBadGateway, errIDP.Error()
	case errors.Is(err, ErrNotAllowed):
		text = "Dein Konto hat hier keinen Zugang"
	case errors.Is(err, ErrNotFound):
		text = "Diesen Anmeldedienst gibt es nicht"
	}
	s.Log.Warn("SSO-Anmeldung abgelehnt", "anbieter", clip(provider), "von", s.ClientIP(r), "grund", err)
	d := pageData{Message: text + ".", Target: target}
	if pageLang(r) == "en" {
		d.Message = pageTexts["en"]["failed"]
		for _, e := range englishErrors {
			if errors.Is(err, e.err) {
				d.Message = e.text
				break
			}
		}
	}
	if provider != "" {
		d.Retry = s.BasePath + "/sso/OID/start/" + url.PathEscape(provider)
		switch target {
		case targetAdmin:
			d.Retry += "?manage=true"
		case targetApp:
			d.Retry += "?app=true"
		case targetNative:
			d.Retry += "?native=" + url.QueryEscape(challenge)
		}
	}
	s.page(w, r, code, d)
}

func pageLang(r *http.Request) string {
	first, _, _ := strings.Cut(r.Header.Get("Accept-Language"), ",")
	if first == "" || strings.HasPrefix(strings.ToLower(strings.TrimSpace(first)), "de") {
		return "de"
	}
	return "en"
}

func (s *SSO) page(w http.ResponseWriter, r *http.Request, code int, d pageData) {
	d.Nonce, d.Lang, d.Base, d.Version = randomToken(), pageLang(r), s.BasePath, s.WebVersion
	d.T = pageTexts[d.Lang]
	if d.Target == targetNative {
		d.Open = nativeURL
		if d.Code != "" {
			d.Message = fmt.Sprintf(d.T["app"], d.Username)
			d.Open += template.URL("?provider=" + url.QueryEscape(d.Provider) + "&code=" + url.QueryEscape(d.Code))
		}
	}
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Content-Security-Policy", "default-src 'none'; script-src 'nonce-"+d.Nonce+"'; style-src 'nonce-"+d.Nonce+
		"'; connect-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
	h.Set("X-Frame-Options", "DENY")
	h.Set("X-Robots-Tag", "noindex")
	w.WriteHeader(code)
	if err := ssoPage.Execute(w, d); err != nil && r.Context().Err() == nil {
		s.Log.Error("SSO-Seite nicht ausgegeben", "err", err)
	}
}

// Das Skript legt die Anmeldung so ab, wie jellyfin-web 12.4 sie beim Start liest: _deviceId2, jellyfin_credentials, user-<Nutzer>-<Server>
// und enableAutoLogin. Die Verwaltung bekommt eine eigene Anmeldung unter den Namen aus admin/js/core.js; die Weboberfläche bleibt, wie sie ist. Beim Verknüpfen fragt es vorher: Sonst könnte ein untergeschobener Aufruf ein fremdes SSO-Konto anhängen.
// Auch an die Android-App geht der Code erst auf Klick, denn das Schema kann auch eine andere App für sich beanspruchen.
var ssoPage = template.Must(template.New("sso").Parse(`<!DOCTYPE html>
<html lang="{{.Lang}}"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1"><title>SSO</title>
<style nonce="{{.Nonce}}">
body{background:#101010;color:#d1cfce;font:1rem/1.5 "Noto Sans",system-ui,sans-serif;display:grid;place-content:center;justify-items:center;min-height:90vh;margin:0;padding:1rem;text-align:center}
a,button{display:inline-block;margin:.4rem;padding:.6rem 1.2rem;border:0;border-radius:.3rem;background:#292929;color:inherit;font:inherit;text-decoration:none;cursor:pointer}
a:focus-visible,button:focus-visible{outline:2px solid #00a4dc}
[hidden]{display:none}
</style></head><body>
{{if .Open}}<p id="message" role="status">{{.Message}}</p>
<p>{{if .Retry}}<a href="{{.Retry}}">{{.T.retry}}</a>{{end}}<a id="open" href="{{.Open}}">{{if .Code}}{{.T.login}}{{else}}{{.T.open}}{{end}}</a></p>
{{if .Code}}<script nonce="{{.Nonce}}">
const button = document.getElementById('open');
button.addEventListener('click', () => { document.getElementById('message').textContent = {{.T.done}}; });
button.focus();
</script>{{end}}{{else}}
<p id="message" role="status">{{if .Message}}{{.Message}}{{else}}{{.T.wait}}{{end}}</p>
<p id="actions"{{if .Code}} hidden{{end}}>{{if .Retry}}<a href="{{.Retry}}">{{.T.retry}}</a>{{end}}<a href="{{.Base}}{{if eq .Target "admin"}}/admin/{{else if eq .Target "app"}}/app/#/login?sso=0{{else}}/web/#/login?sso=0{{end}}">{{.T.back}}</a></p>
{{if .Code}}<noscript>{{.T.noscript}}</noscript>
<script nonce="{{.Nonce}}">
(async () => {
    'use strict';
    const t = {{.T}};
    const base = {{.Base}};
    const provider = {{.Provider}};
    const target = {{.Target}};
    const manage = target === 'admin';
    const server = location.origin + base;
    const message = document.getElementById('message');
    const fail = text => {
        message.textContent = text || t.failed;
        document.getElementById('actions').hidden = false;
    };

    const deviceName = () => {
        const ua = navigator.userAgent.toLowerCase();
        const names = [
            ['tizen', 'Samsung Smart TV'], ['web0s', 'LG Smart TV'], ['netcast', 'LG Smart TV'], ['xbox', 'Xbox One'],
            ['playstation 4', 'Sony PS4'], ['edg', 'Edge Chromium'], ['opr/', 'Opera'], ['firefox', 'Firefox'], ['chrome', 'Chrome'],
            ['safari', 'Safari']
        ];
        let name = (names.find(([key]) => ua.includes(key)) || ['', 'Web Browser'])[1];
        if (ua.includes('ipad') || (ua.includes('mac os x') && navigator.maxTouchPoints > 1 && !ua.includes('iphone'))) name += ' iPad';
        else if (ua.includes('iphone')) name += ' iPhone';
        else if (ua.includes('android')) name += ' Android';
        return name;
    };

    let deviceId;
    let store;
    try {
        const key = manage ? 'instant_admin_device' : target === 'app' ? 'js.device' : '_deviceId2';
        deviceId = localStorage.getItem(key);
        if (!deviceId) {
            deviceId = btoa([navigator.userAgent, Date.now()].join('|')).replaceAll('=', '1');
            localStorage.setItem(key, deviceId);
        }
        store = JSON.parse(localStorage.getItem('jellyfin_credentials') || '{}');
    } catch (err) {
        if (!deviceId) return fail(t.storage);
    }
    if (!store || !Array.isArray(store.Servers)) store = { Servers: [] };
    const plain = address => String(address || '').toLowerCase().replace(/\/+$/, '');
    const isHere = s => s && [s.ManualAddress, s.LocalAddress, s.RemoteAddress].some(a => a && plain(a) === plain(server));

    const request = { deviceId, deviceName: deviceName(), appName: manage ? 'Verwaltung' : target === 'app' ? (localStorage.getItem('js.client') === 'desktop' ? 'JellySwarm Desktop' : 'JellySwarm Web') : 'Jellyfin Web', appVersion: manage ? '1.0' : {{.Version}}, data: {{.Code}} };
    const post = async (path, token) => {
        const headers = { 'Content-Type': 'application/json', Accept: 'application/json' };
        if (token) {
            const quote = value => '"' + encodeURIComponent(value) + '"';
            headers.Authorization = 'MediaBrowser Client=' + quote(request.appName) + ', Device=' + quote(request.deviceName)
                + ', DeviceId=' + quote(deviceId) + ', Version=' + quote(request.appVersion) + ', Token=' + quote(token);
        }
        const res = await fetch(server + '/sso/OID/' + path, {
            method: 'POST', headers, body: JSON.stringify(request), credentials: 'same-origin', redirect: 'error'
        });
        const text = await res.text();
        let body = null;
        try { body = text ? JSON.parse(text) : null; } catch (err) { /* kein JSON */ }
        if (!res.ok) throw new Error((body && body.Message) || t.failed);
        return body;
    };

    try {
        if ({{.Linking}}) {
            const own = store.Servers.find(isHere);
            if (!own || !own.UserId || !own.AccessToken) return fail(t.nologin);
            message.textContent = t.ask + ' ' + {{.Username}} + ' (' + provider + ')';
            const button = document.createElement('button');
            button.textContent = t.link;
            message.after(button);
            button.focus();
            await new Promise(resolve => button.addEventListener('click', resolve, { once: true }));
            button.remove();
            await post('Link/' + encodeURIComponent(provider) + '/' + encodeURIComponent(own.UserId), own.AccessToken);
        } else {
            const res = await post('Auth/' + encodeURIComponent(provider));
            if (manage) {
                localStorage.setItem('instant_admin', res.AccessToken);
                const back = sessionStorage.getItem('instant_admin_back') || '';
                sessionStorage.removeItem('instant_admin_back');
                sessionStorage.removeItem('instant_admin_other');
                return location.replace(back.startsWith(server + '/admin/') ? back : server + '/admin/');
            }
            if (target === 'app') { // einmalige Übergabe, die Oberfläche legt die Anmeldung selbst ab (src/lib/session.ts dort)
                sessionStorage.setItem('js.handover', JSON.stringify(res));
                return location.replace(server + '/app/');
            }
            const isSame = s => s && (s.Id === res.ServerId || isHere(s));
            const old = store.Servers.find(isSame) || {};
            store.Servers = [{
                ...old, Id: res.ServerId, ManualAddress: server, manualAddressOnly: true, LastConnectionMode: 2,
                DateLastAccessed: Date.now(), UserId: res.User.Id, AccessToken: res.AccessToken
            }, ...store.Servers.filter(s => s && !isSame(s))];
            res.User.EnableAutoLogin = true;
            localStorage.setItem('user-' + res.User.Id + '-' + res.ServerId, JSON.stringify(res.User));
            localStorage.setItem('jellyfin_credentials', JSON.stringify(store));
            localStorage.setItem('enableAutoLogin', 'true');
        }
        location.replace(server + '/web/index.html?classic=1'); // ohne den Zusatz führte der Weg in die neue Oberfläche
    } catch (err) {
        fail(err && err.message);
    }
})();
</script>{{end}}{{end}}
</body></html>
`))
