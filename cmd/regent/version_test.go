package main

import "testing"

func TestReleaseVersion(t *testing.T) {
	for v, want := range map[string]bool{
		"v0.1.0":                             true,
		"v0.2.0-rc.1":                        true,
		"(devel)":                            false,
		"":                                   false,
		"v0.0.0-20261202150711-84e24f1721c2": false,
		"v0.0.0-20261202150711-84e24f1721c2+dirty": false,
		"v0.1.1-0.20261202150711-84e24f1721c2":     false,
	} {
		if got := releaseVersion.MatchString(v); got != want {
			t.Errorf("releaseVersion(%q) = %v, want %v", v, got, want)
		}
	}
}
