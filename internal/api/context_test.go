package api

import (
	"net/http"
	"testing"
)

func TestJSONProfile(t *testing.T) {
	t.Parallel()
	for accept, soll := range map[string]string{
		"":                                      "",
		"*/*":                                   "",
		"application/json":                      "",
		`application/json; profile="CamelCase"`: "CamelCase",
		`application/json; profile=camelcase, */*`:                                                            "CamelCase",
		`application/json; profile="PascalCase"`:                                                              "PascalCase",
		"application/json,application/json; profile=CamelCase,application/json; profile=PascalCase,text/html": "", // so fragt die Weboberfläche
		"text/html, application/json; profile=CamelCase":                                                      "CamelCase",
		"application/json;q=0.5, application/json; profile=CamelCase":                                         "CamelCase",
		"application/json;q=0.8, application/json; profile=CamelCase; q=0.5":                                  "",
		"application/json; profile=xyz":                                                                       "",
	} {
		if ist := jsonProfile(&http.Request{Header: http.Header{"Accept": {accept}}}); ist != soll {
			t.Errorf("%q: %q statt %q", accept, ist, soll)
		}
	}
}
