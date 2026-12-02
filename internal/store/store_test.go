package store

import "testing"

func TestValidName(t *testing.T) {
	for name, ok := range map[string]bool{
		"dev":     true,
		"web-2":   true,
		"snap-ab": true,
		"d":       false, // too short
		"Dev":     false,
		"2dev":    false,
		"dev-":    false,
		"a_b":     false,
		"egress":  false, // regent's egress proxy keeps its CA and policy there
		"tart":    false, // and the macOS machines' run settings there
	} {
		if err := ValidName(name); (err == nil) != ok {
			t.Errorf("ValidName(%q) = %v, want ok=%v", name, err, ok)
		}
	}
}
