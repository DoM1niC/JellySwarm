package dto

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestEncode(t *testing.T) {
	t.Parallel()
	x := BaseItemDto{
		Name: "Zoë \"x\"\n\u2028\x01", Id: MustID("a656b907eb3a73532e40e44b968d0225"), Type: BaseItemKindMovie, CommunityRating: P(7.25), PremiereDate: At(time.Unix(0, 0)).Ptr(),
		ProviderIds: map[string]string{"Tmdb": "1", "IMDB": "tt1"}, UserData: &UserItemDataDto{PlayedPercentage: P(12.5)}, Genres: []string{}, GenreItems: nil, IsHD: P(true),
		ImageBlurHashes: map[ImageType]map[string]string{ImageTypePrimary: {"abc": "W<&>"}}, RunTimeTicks: P(int64(1) << 60),
	}
	a, err := Encode(&x, false)
	if err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(&x)
	if err != nil {
		t.Fatal(err)
	}
	var u, v any
	if err := json.Unmarshal(a, &u); err != nil {
		t.Fatalf("%v: %s", err, a)
	}
	_ = json.Unmarshal(b, &v)
	if !reflect.DeepEqual(u, v) {
		t.Errorf("anders als encoding/json:\n%s\n%s", a, b)
	}
	if f, _ := Encode(BaseItemDto{CommunityRating: P(7.300000190734863)}, false); !strings.Contains(string(f), `"CommunityRating":7.3,`) {
		t.Errorf("Kommazahl: %s", f)
	}
	c, _ := Encode(SystemInfo{Id: "x", WebSocketPortNumber: 1}, true)
	var m map[string]any
	if err := json.Unmarshal(c, &m); err != nil || m["webSocketPortNumber"] != 1.0 || m["id"] != "x" {
		t.Errorf("camelCase: %v %s", err, c)
	}
	for in, out := range map[string]string{"Id": "id", "URLValue": "urlValue", "ETag": "eTag", "IsHD": "isHD", "X": "x", "IPAddress": "ipAddress", "TMDB": "tmdb"} {
		if g := camelCase(in); g != out {
			t.Errorf("camelCase(%s) = %s, erwartet %s", in, g, out)
		}
	}
}

func TestEmbedded(t *testing.T) {
	t.Parallel()
	type Totals struct{ Plays, Viewers int }
	type row struct {
		Name string
		Totals
	}
	if b, err := Encode(row{"x", Totals{1, 2}}, true); err != nil || string(b) != `{"name":"x","plays":1,"viewers":2}` {
		t.Errorf("%s %v", b, err)
	}
	type Title struct {
		Totals
		Viewers []string
	}
	if b, err := Encode(Title{Totals{1, 2}, []string{"a"}}, false); err != nil || string(b) != `{"Plays":1,"Viewers":["a"]}` {
		t.Errorf("%s %v", b, err)
	}
}

func TestDefaults(t *testing.T) {
	t.Parallel()
	var p PlaybackInfoDto
	if err := json.Unmarshal([]byte(`{}`), &p); err != nil {
		t.Fatal(err)
	}
	if err := Decode(strings.NewReader(`{"deviceProfile":{"CodecProfiles":[{"Conditions":[{"Property":"Width"}]}],"MaxStaticBitrate":null,"TranscodingProfiles":[{"EnableAudioVbrEncoding":false},{}]}}`), &p); err != nil {
		t.Fatal(err)
	}
	d := p.DeviceProfile
	if V(d.MaxStreamingBitrate) != 8000000 || d.MaxStaticBitrate != nil || !d.CodecProfiles[0].Conditions[0].IsRequired || d.CodecProfiles[0].Conditions[0].Condition != ProfileConditionTypeEquals ||
		d.TranscodingProfiles[0].EnableAudioVbrEncoding || !d.TranscodingProfiles[1].EnableAudioVbrEncoding {
		t.Errorf("Vorgaben fehlen: %+v", d)
	}
}
