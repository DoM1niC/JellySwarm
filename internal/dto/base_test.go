package dto

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestID(t *testing.T) {
	// Werte aus einer echten Jellyfin-Datenbank
	if g := MD5ID("MediaBrowser.Controller.Entities.CollectionFolder" + `root\default\Serien`).String(); g != "43cfe12fe7d9d8d21251e0964e0232e2" {
		t.Errorf("CollectionFolder-ID %s", g)
	}
	if g := MD5ID("MediaBrowser.Controller.Entities.Folder" + "/mnt/storage6/warez/Serien").String(); g != "e7f11229a5bf06a4e8815cc04b53c343" {
		t.Errorf("Folder-ID %s", g)
	}
	id := MustID("43CFE12F-E7D9-D8D2-1251-E0964E0232E2")
	if v, _ := id.Value(); v != "43CFE12F-E7D9-D8D2-1251-E0964E0232E2" {
		t.Error(v)
	}
}

func TestTime(t *testing.T) {
	b, _ := json.Marshal(At(time.Date(2024, 5, 16, 0, 0, 0, 0, time.UTC)))
	if string(b) != `"2024-05-16T00:00:00.0000000Z"` {
		t.Error(string(b))
	}
	z, err := ParseTime("2024-05-16 00:28:23.2814241")
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := json.Marshal(z); string(b) != `"2024-05-16T00:28:23.2814241Z"` {
		t.Error(string(b))
	}
}

func TestDecodeLenient(t *testing.T) {
	var p PlaybackInfoDto
	err := Decode(strings.NewReader(`{"maxStreamingBitrate":"1200000","EnableDirectPlay":"true","MediaSourceId":"abc","StartTimeTicks":"","DeviceProfile":{"DirectPlayProfiles":[{"Type":"video","Container":"mp4"}]}}`), &p)
	if err != nil {
		t.Fatal(err)
	}
	if V(p.MaxStreamingBitrate) != 1200000 || !V(p.EnableDirectPlay) || p.StartTimeTicks != nil || p.DeviceProfile.DirectPlayProfiles[0].Type != "Video" {
		t.Errorf("%+v", p)
	}
}

func TestNullable(t *testing.T) {
	b, _ := json.Marshal(QueryResultOfItemPersonInfo{})
	_ = b
	i := BaseItemDto{Tags: []string{}}
	s, _ := json.Marshal(i)
	if !strings.Contains(string(s), `"Tags":[]`) || strings.Contains(string(s), "Genres") {
		t.Error(string(s))
	}
}

type QueryResultOfItemPersonInfo struct{ Items List[int] }
