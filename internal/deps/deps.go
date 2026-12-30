// Package deps hält die Abhängigkeiten in go.mod fest, solange noch nicht jedes Paket sie benutzt.
package deps

import (
	_ "github.com/coder/websocket"
	_ "github.com/coreos/go-oidc/v3/oidc"
	_ "github.com/fsnotify/fsnotify"
	_ "github.com/go-ldap/ldap/v3"
	_ "github.com/jackc/pgx/v5/stdlib"
	_ "golang.org/x/crypto/pbkdf2"
	_ "golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
	_ "golang.org/x/net/html/charset"
	_ "golang.org/x/oauth2"
	_ "golang.org/x/sync/errgroup"
	_ "golang.org/x/text/unicode/norm"
	_ "modernc.org/sqlite"
)
