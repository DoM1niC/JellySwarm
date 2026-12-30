package stream

import (
	"testing"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

func TestContainsContainer(t *testing.T) {
	t.Parallel()
	for _, input := range []string{"", "mp4"} { // null und "" sind hier dasselbe
		if !containsSpan(dto.ContainerProfile{}.Container, input) {
			t.Errorf("leeres Profil lehnt %q ab", input)
		}
	}
	for _, c := range []struct {
		profile, input string
		want           bool
	}{
		{"mp3,mpeg", "mp3", true},
		{"mp3,mpeg,avi", "mp3,avi", true},
		{"-mp3,mpeg", "avi", true},
		{"-mp3,mpeg,avi", "mp4,jpg", true},
		{"mp3,mpeg", "avi", false},
		{"mp3,mpeg,avi", "mp4,jpg", false},
		{"mp3,mpeg", "", false},
		{"-mp3,mpeg", "mp3", false},
		{"-mp3,mpeg,avi", "mpeg,avi", false},
		{",mp3,", ",avi,", false},
		{"-,mp3,", ",mp3,", false},
	} {
		if ContainsContainer(c.profile, c.input) != c.want || containsSpan(c.profile, c.input) != c.want {
			t.Errorf("%+v", c)
		}
	}
	for _, c := range []struct {
		profile  []string
		negative bool
		input    string
		want     bool
	}{
		{[]string{"mp3", "mpeg"}, false, "mpeg", true},
		{[]string{"mp3", "mpeg", "avi"}, false, "avi", true},
		{[]string{"mp3", "", "avi"}, false, "mp3", true},
		{[]string{"mp3", "mpeg"}, true, "avi", true},
		{[]string{"mp3", "mpeg", "avi"}, true, "mkv", true},
		{[]string{"mp3", "", "avi"}, true, "", true},
		{[]string{"mp3", "mpeg"}, false, "avi", false},
		{[]string{"mp3", "mpeg", "avi"}, false, "mkv", false},
		{[]string{"mp3", "", "avi"}, false, "", false},
		{[]string{"mp3", "mpeg"}, true, "mpeg", false},
		{[]string{"mp3", "mpeg", "avi"}, true, "mp3", false},
		{[]string{"mp3", "", "avi"}, true, "avi", false},
	} {
		if anyContains(c.profile, c.negative, c.input) != c.want {
			t.Errorf("%+v", c)
		}
	}
}
