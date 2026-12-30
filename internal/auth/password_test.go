package auth

import (
	"strings"
	"testing"
)

const testHash = "62FBA410AFCA5B4475F35137AB2E8596B127E4D927BA23F6CC05C067E897042D"

// Aus PasswordHashTests.cs.
func TestParsePasswordHash(t *testing.T) {
	t.Parallel()
	for s, want := range map[string]struct {
		params     int
		salt, hash int
	}{
		"$PBKDF2":                                          {},
		"$PBKDF2$iterations=1000":                          {params: 1},
		"$PBKDF2$iterations=1000,m=120":                    {params: 2},
		"$PBKDF2$" + testHash:                              {hash: 32},
		"$PBKDF2$69F420$" + testHash:                       {salt: 3, hash: 32},
		"$PBKDF2$iterations=1000$" + testHash:              {params: 1, hash: 32},
		"$PBKDF2$iterations=1000,m=120$" + testHash:        {params: 2, hash: 32},
		"$PBKDF2$iterations=1000,m=120$69F420$" + testHash: {2, 3, 32},
	} {
		h, err := ParsePasswordHash(s)
		if err != nil {
			t.Errorf("%s: %v", s, err)
			continue
		}
		if h.ID != "PBKDF2" || len(h.Params) != want.params || len(h.Salt) != want.salt || len(h.Hash) != want.hash {
			t.Errorf("%s: %+v", s, h)
		}
		if h.String() != s {
			t.Errorf("%s: zurück %s", s, h)
		}
	}
	for _, s := range []string{
		"", "$", "$$", "PBKDF2$", "$PBKDF2$$" + testHash, "$PBKDF2$iterations=1000$$" + testHash, "$PBKDF2$iterations=1000$69F420$",
		"$PBKDF2$=$" + testHash, "$PBKDF2$=1000$" + testHash, "$PBKDF2$iterations=$" + testHash, "$PBKDF2$iterations=1000$" + testHash + "$",
		"$PBKDF2$iterations=1000$69F420$" + testHash + "$", "$PBKDF2$iterations=1000$69F420$" + testHash + "$anotherone",
		"$PBKDF2$iterations=1000$invalidstalt$" + testHash, "$PBKDF2$iterations=1000$69F420$invalid hash", "$PBKDF2$69F420$",
	} {
		if _, err := ParsePasswordHash(s); err == nil {
			t.Errorf("%q angenommen", s)
		} else if strings.Contains(err.Error(), testHash) {
			t.Errorf("Hash in der Fehlermeldung: %v", err)
		}
	}
}

// Aus CryptographyProviderTests.cs, dazu Werte mit bekanntem Ergebnis (RFC 6070, Python hashlib).
func TestVerifyPassword(t *testing.T) {
	t.Parallel()
	s, err := HashPassword("testpassword")
	check(t, err)
	if !strings.HasPrefix(s, "$PBKDF2-SHA512$iterations=210000$") || len(strings.Split(s, "$")[3]) != 32 || len(s) != 194 {
		t.Fatalf("Form: %s", s)
	}
	h := must(ParsePasswordHash(s))
	if ok := must(h.Verify("testpassword")); !ok || h.outdated() {
		t.Error("eigener Hash abgelehnt")
	}
	if must(h.Verify("wrongpassword")) {
		t.Error("falsches Passwort angenommen")
	}
	for _, id := range []string{"PBKDF2", "PBKDF2-SHA512"} {
		for _, p := range []string{"", "iterations=abc$", "iterations=0$", "iterations=-5$"} {
			if _, err := must(ParsePasswordHash("$" + id + "$" + p + "69F420$" + testHash)).Verify("password"); err == nil {
				t.Errorf("%s %s: kein Fehler", id, p)
			}
		}
	}
	if _, err := must(ParsePasswordHash("$UNKNOWN$iterations=1$69F420$" + testHash)).Verify("password"); err == nil {
		t.Error("unbekanntes Verfahren angenommen")
	}
	old := must(ParsePasswordHash("$PBKDF2$iterations=1000$73616C74$" + sha1Vector))
	if !must(old.Verify("password")) || !old.outdated() {
		t.Error("alter SHA-1-Hash abgelehnt")
	}
	if !must(must(ParsePasswordHash("$PBKDF2-SHA512$iterations=1000$73616C74$" + sha512Vector)).Verify("password")) {
		t.Error("SHA-512-Hash abgelehnt")
	}
}

// Aus UserManagerTests.cs.
func TestValidUsername(t *testing.T) {
	t.Parallel()
	for _, s := range []string{"this_is_valid", "this is also valid", "0@_-' .", "Aa0@_-' .+", "thisisa+testemail@test.foo", "Jörg",
		"------@@@--+++----@@--abcdefghijklmn---------@----_-_-___-_ .9foo+"} {
		if !ValidUsername(s) {
			t.Errorf("%q abgelehnt", s)
		}
	}
	for _, s := range []string{" ", "", "special characters like & $ ? are not allowed", "thishasaspaceontheend ", " thishasaspaceatthestart",
		" this has a space at both ends and inbetween ", ".", "..", "a/b", "a\x00b", "<b>", "\xff"} {
		if ValidUsername(s) {
			t.Errorf("%q angenommen", s)
		}
	}
}

const (
	sha1Vector   = "6E88BE8BAD7EAE9D9E10AA061224034FED48D03FCBAD968B56006784539D5214"
	sha512Vector = "AFE6C5530785B6CC6B1C6453384731BD5EE432EE549FD42FB6695779AD8A1C5BF59DE69C48F774EFC4007D5298F9033C0241D5AB69305E7B64ECEEB8D834CFEC"
)
