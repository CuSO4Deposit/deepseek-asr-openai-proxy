package httpapi

import "testing"

func TestCleanURLPath(t *testing.T) {
	cases := map[string]string{
		"/v1//audio/transcriptions": "/v1/audio/transcriptions",
		"/v1/audio/transcriptions/": "/v1/audio/transcriptions",
		"/v1/./audio/../models":     "/v1/models",
		"":                          "/",
		"/":                         "/",
	}
	for in, want := range cases {
		if got := cleanURLPath(in); got != want {
			t.Errorf("cleanURLPath(%q) = %q, want %q", in, got, want)
		}
	}
}
