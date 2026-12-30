package auth

import (
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha512"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// Werte aus MediaBrowser.Model.Cryptography.Constants.
const (
	hashMethod     = "PBKDF2-SHA512"
	hashIterations = 210000
	hashSaltLen    = 16
	hashLen        = 64
)

// PasswordHash entspricht MediaBrowser.Model.Cryptography.PasswordHash: $<id>[$<name>=<wert>(,…)][$<salz>[$<hash>]], Bytes als Hex.
type PasswordHash struct {
	ID         string
	Params     []HashParam
	Salt, Hash []byte
}

// HashParam ist ein Parameter; die Reihenfolge bleibt erhalten.
type HashParam struct{ Name, Value string }

// Param liefert den Wert eines Parameters.
func (h PasswordHash) Param(name string) (string, bool) {
	i := slices.IndexFunc(h.Params, func(p HashParam) bool { return p.Name == name })
	if i < 0 {
		return "", false
	}
	return h.Params[i].Value, true
}

var errHashFormat = errors.New("ungültiger Passwort-Hash")

// ParsePasswordHash liest die Form aus der Datenbank. Der Hash selbst steht nie in der Fehlermeldung.
func ParsePasswordHash(s string) (PasswordHash, error) {
	var h PasswordHash
	bad := func(why string) (PasswordHash, error) {
		return PasswordHash{}, fmt.Errorf("%w: %s", errHashFormat, why)
	}
	rest, ok := strings.CutPrefix(s, "$")
	if !ok {
		return bad("beginnt nicht mit $")
	}
	seg := strings.Split(rest, "$")
	if h.ID, seg = seg[0], seg[1:]; h.ID == "" {
		return bad("keine Kennung")
	}
	if len(seg) > 0 && strings.Contains(seg[0], "=") {
		for p := range strings.SplitSeq(seg[0], ",") {
			name, value, _ := strings.Cut(p, "=")
			if _, dup := h.Param(name); name == "" || value == "" || dup {
				return bad("fehlerhafter Parameter")
			}
			h.Params = append(h.Params, HashParam{name, value})
		}
		if seg = seg[1:]; len(seg) == 0 {
			return h, nil
		}
	}
	var raw [][]byte
	for _, x := range seg {
		b, err := hex.DecodeString(x)
		if err != nil || len(b) == 0 {
			return bad("leeres oder fehlerhaftes Segment")
		}
		raw = append(raw, b)
	}
	switch len(raw) {
	case 0:
	case 1:
		h.Hash = raw[0]
	case 2:
		h.Salt, h.Hash = raw[0], raw[1]
	default:
		return bad("zu viele Segmente")
	}
	return h, nil
}

func (h PasswordHash) String() string {
	var b strings.Builder
	b.WriteString("$" + h.ID)
	for i, p := range h.Params {
		b.WriteString(map[bool]string{true: "$", false: ","}[i == 0] + p.Name + "=" + p.Value)
	}
	for _, x := range [][]byte{h.Salt, h.Hash} {
		if len(x) > 0 {
			b.WriteString("$" + strings.ToUpper(hex.EncodeToString(x)))
		}
	}
	return b.String()
}

// HashPassword erzeugt einen Hash im heutigen Format des Originals.
func HashPassword(password string) (string, error) {
	salt := make([]byte, hashSaltLen)
	_, _ = rand.Read(salt)
	key, err := pbkdf2.Key(sha512.New, password, salt, hashIterations, hashLen)
	if err != nil {
		return "", err
	}
	return PasswordHash{hashMethod, []HashParam{{"iterations", strconv.Itoa(hashIterations)}}, salt, key}.String(), nil
}

// unusableHash ist ein Hash im heutigen Format, zu dem niemand ein Passwort kennt.
func unusableHash() PasswordHash {
	b := make([]byte, hashSaltLen+hashLen)
	_, _ = rand.Read(b)
	return PasswordHash{hashMethod, []HashParam{{"iterations", strconv.Itoa(hashIterations)}}, b[:hashSaltLen], b[hashSaltLen:]}
}

// Verify prüft in gleichbleibender Zeit.
func (h PasswordHash) Verify(password string) (bool, error) {
	key, err := h.derive(password)
	return err == nil && subtle.ConstantTimeCompare(key, h.Hash) == 1, err
}

// derive rechnet mit den Angaben des Hashes. „PBKDF2“ ist die alte Form mit SHA-1 und 32 Bytes.
func (h PasswordHash) derive(password string) ([]byte, error) {
	n, err := h.iterations()
	if err != nil {
		return nil, err
	}
	switch h.ID {
	case "PBKDF2":
		return pbkdf2.Key(sha1.New, password, h.Salt, n, 32)
	case hashMethod:
		return pbkdf2.Key(sha512.New, password, h.Salt, n, hashLen)
	}
	return nil, fmt.Errorf("%w: unbekanntes Verfahren %q", errHashFormat, h.ID)
}

func (h PasswordHash) iterations() (int, error) {
	v, ok := h.Param("iterations")
	if !ok {
		return 0, fmt.Errorf("%w: iterations fehlt", errHashFormat)
	}
	n, err := strconv.ParseInt(v, 10, 32)
	if err != nil || n < 1 {
		return 0, fmt.Errorf("%w: iterations ist keine Zahl", errHashFormat)
	}
	return int(n), nil
}

// outdated meldet Hashes, die beim nächsten erfolgreichen Anmelden neu erzeugt werden.
func (h PasswordHash) outdated() bool {
	n, _ := h.iterations()
	return h.ID != hashMethod || n != hashIterations
}
