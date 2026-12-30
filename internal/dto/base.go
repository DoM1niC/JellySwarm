// Package dto enthält die Datentypen der Jellyfin-API (types_gen.go) und die
// Grundtypen, deren JSON-Form genau der des Originals entspricht.
package dto

import (
	"crypto/md5"
	"crypto/rand"
	"database/sql/driver"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"
)

// ID ist eine GUID. JSON: 32 Hex-Zeichen ohne Striche (wie Jellyfin), Datenbank: Großbuchstaben mit Strichen (wie EF Core).
type ID [16]byte

// EmptyID ist die leere GUID.
var EmptyID ID

// NewID erzeugt eine zufällige GUID (Version 4).
func NewID() ID {
	var id ID
	_, _ = rand.Read(id[:])
	id[6] = id[6]&0x0f | 0x40
	id[8] = id[8]&0x3f | 0x80
	return id
}

// ParseID liest beide üblichen Schreibweisen.
func ParseID(s string) (ID, error) {
	var id ID
	s = strings.TrimSpace(s)
	if len(s) == 38 && s[0] == '{' {
		s = s[1:37]
	}
	if len(s) == 36 {
		if s[8] != '-' || s[13] != '-' || s[18] != '-' || s[23] != '-' {
			return id, fmt.Errorf("ungültige ID %q", s)
		}
		s = s[:8] + s[9:13] + s[14:18] + s[19:23] + s[24:]
	}
	if len(s) != 32 {
		return id, fmt.Errorf("ungültige ID %q", s)
	}
	_, err := hex.Decode(id[:], []byte(s))
	return id, err
}

// MustID ist ParseID für feste Werte.
func MustID(s string) ID {
	id, err := ParseID(s)
	if err != nil {
		panic(err)
	}
	return id
}

// MD5ID bildet wie string.GetMD5() im Original eine GUID aus dem MD5 der UTF-16LE-Bytes.
func MD5ID(s string) ID {
	u := utf16.Encode([]rune(s))
	b := make([]byte, len(u)*2)
	for i, c := range u {
		b[2*i], b[2*i+1] = byte(c), byte(c>>8)
	}
	return IDFromNetBytes(md5.Sum(b))
}

// IDFromNetBytes entspricht new Guid(byte[]) in .NET (erste drei Felder little endian).
func IDFromNetBytes(h [16]byte) ID {
	return ID{h[3], h[2], h[1], h[0], h[5], h[4], h[7], h[6], h[8], h[9], h[10], h[11], h[12], h[13], h[14], h[15]}
}

func (id ID) IsEmpty() bool { return id == EmptyID }

// IsZero steuert omitzero.
func (id ID) IsZero() bool { return id == EmptyID }

// String liefert die Form „N“ (32 Zeichen, klein).
func (id ID) String() string { return hex.EncodeToString(id[:]) }

// Dashed liefert die Form „D“ (klein, mit Strichen), wie Guid.ToString().
func (id ID) Dashed() string {
	h := hex.EncodeToString(id[:])
	return h[:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:]
}

// Ptr liefert nil für die leere ID.
func (id ID) Ptr() *ID {
	if id.IsEmpty() {
		return nil
	}
	return &id
}

func (id ID) MarshalText() ([]byte, error) { return []byte(id.String()), nil }

func (id ID) MarshalJSON() ([]byte, error) { return []byte(`"` + id.String() + `"`), nil }

func (id *ID) UnmarshalText(b []byte) error {
	if len(b) == 0 {
		*id = EmptyID
		return nil
	}
	v, err := ParseID(string(b))
	if err == nil {
		*id = v
	}
	return err
}

func (id *ID) UnmarshalJSON(b []byte) error {
	if string(b) == "null" {
		*id = EmptyID
		return nil
	}
	return id.UnmarshalText([]byte(strings.Trim(string(b), `"`)))
}

// Value schreibt die leere ID ebenfalls als GUID; für NULL gibt es NullID.
func (id ID) Value() (driver.Value, error) { return strings.ToUpper(id.Dashed()), nil }

// Scan liest Text, Bytes (uuid bei PostgreSQL) und NULL (= leer).
func (id *ID) Scan(v any) error {
	switch x := v.(type) {
	case nil:
		*id = EmptyID
		return nil
	case string:
		return id.UnmarshalText([]byte(x))
	case []byte:
		if len(x) == 16 {
			copy(id[:], x)
			return nil
		}
		return id.UnmarshalText(x)
	case [16]byte:
		*id = x
		return nil
	}
	return fmt.Errorf("ID aus %T nicht lesbar", v)
}

// NullID wird als NULL gespeichert, wenn sie leer ist.
type NullID ID

func (id NullID) Value() (driver.Value, error) {
	if ID(id).IsEmpty() {
		return nil, nil
	}
	return ID(id).Value()
}

// Time ist ein Zeitpunkt in UTC mit 100-ns-Auflösung (DateTime in .NET).
type Time struct{ time.Time }

const dbTimeFormat = "2006-01-02 15:04:05.9999999"

// Now liefert die aktuelle Zeit in der Auflösung des Originals.
func Now() Time { return At(time.Now()) }

// At rundet auf 100 ns und wechselt nach UTC.
func At(t time.Time) Time { return Time{t.UTC().Truncate(100 * time.Nanosecond)} }

// Ptr liefert nil für den Nullwert.
func (t Time) Ptr() *Time {
	if t.IsZero() {
		return nil
	}
	return &t
}

func (t Time) MarshalJSON() ([]byte, error) {
	f := "2006-01-02T15:04:05.9999999Z"
	if t.Nanosecond() < int(time.Millisecond) {
		f = "2006-01-02T15:04:05.0000000Z"
	}
	return []byte(`"` + t.UTC().Format(f) + `"`), nil
}

var timeFormats = []string{
	time.RFC3339Nano, "2006-01-02T15:04:05.9999999", "2006-01-02 15:04:05.9999999Z07:00", "2006-01-02 15:04:05.9999999",
	"2006-01-02T15:04Z07:00", "2006-01-02T15:04", "2006-01-02",
}

// ParseTime liest die üblichen Schreibweisen; ohne Zone gilt UTC.
func ParseTime(s string) (Time, error) {
	s = strings.TrimSpace(s)
	for _, f := range timeFormats {
		if t, err := time.Parse(f, s); err == nil {
			return At(t), nil
		}
	}
	return Time{}, fmt.Errorf("ungültige Zeitangabe %q", s)
}

func (t *Time) UnmarshalJSON(b []byte) error {
	s := strings.Trim(string(b), `"`)
	if s == "" || s == "null" {
		*t = Time{}
		return nil
	}
	v, err := ParseTime(s)
	if err == nil {
		*t = v
	}
	return err
}

// Value: der Nullwert wird NULL.
func (t Time) Value() (driver.Value, error) {
	if t.IsZero() {
		return nil, nil
	}
	return t.UTC().Format(dbTimeFormat), nil
}

func (t *Time) Scan(v any) error {
	switch x := v.(type) {
	case nil:
		*t = Time{}
		return nil
	case time.Time:
		*t = At(x)
		return nil
	case string:
		if x == "" {
			*t = Time{}
			return nil
		}
		w, err := ParseTime(x)
		*t = w
		return err
	case []byte:
		return t.Scan(string(x))
	}
	return fmt.Errorf("Zeit aus %T nicht lesbar", v)
}

// Ticks sind 100-ns-Schritte.
const (
	TicksPerSecond      = int64(10_000_000)
	TicksPerMillisecond = int64(10_000)
)

// Ticks rechnet eine Dauer um.
func Ticks(d time.Duration) int64 { return int64(d / 100) }

// FromTicks rechnet Ticks in eine Dauer um.
func FromTicks(t int64) time.Duration { return time.Duration(t) * 100 }

// List ist eine Liste, die nie als null, sondern als [] ausgegeben wird.
type List[T any] []T

func (l List[T]) MarshalJSON() ([]byte, error) {
	if l == nil {
		return []byte("[]"), nil
	}
	return json.Marshal([]T(l))
}

// P liefert einen Zeiger auf v.
func P[T any](v T) *T { return &v }

// V liest einen Zeiger; nil ergibt den Nullwert.
func V[T any](p *T) T {
	if p == nil {
		var z T
		return z
	}
	return *p
}

// NonZero liefert nil für den Nullwert.
func NonZero[T comparable](v T) *T {
	var z T
	if v == z {
		return nil
	}
	return &v
}

// Enum wird von allen erzeugten Aufzählungen erfüllt.
type Enum interface {
	~string
	Values() []string
}

// ErrEnum meldet einen unbekannten Aufzählungswert.
var ErrEnum = errors.New("unbekannter Wert")

// ParseEnum vergleicht ohne Groß-/Kleinschreibung.
func ParseEnum[T Enum](s string) (T, error) {
	var z T
	for _, w := range z.Values() {
		if strings.EqualFold(w, s) {
			return T(w), nil
		}
	}
	return z, fmt.Errorf("%w %q", ErrEnum, s)
}

func enumJSON(s, erster string) ([]byte, error) {
	if s == "" {
		s = erster
	}
	return strconv.AppendQuote(make([]byte, 0, len(s)+2), s), nil
}
