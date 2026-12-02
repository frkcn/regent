package main

import (
	"errors"
	"strings"
	"testing"

	"github.com/frkcn/regent/internal/ui"
)

func TestRefFlag(t *testing.T) {
	tests := []struct {
		value string
		ok    bool
	}{
		{"op://Personal/Tailscale/Auth Key", true},
		{"keychain:regent/tailscale-authkey", true},
		{"file:/Users/me/key", true},
		{"env:TS_AUTHKEY", true},
		{"tskey-auth-k123-SECRET", false},
		{"sk-ant-SECRET", false},
	}
	for _, tt := range tests {
		err := refFlag("--auth-key", tt.value)
		if (err == nil) != tt.ok {
			t.Errorf("refFlag(%q) = %v, want ok=%v", tt.value, err, tt.ok)
		}
		var p *ui.Problem
		if err != nil {
			if !errors.As(err, &p) {
				t.Fatalf("refFlag(%q) = %T, want a ui.Problem", tt.value, err)
			}
			if strings.Contains(p.What+p.Why+p.Fix, "SECRET") {
				t.Errorf("refFlag(%q) shows the value: %+v", tt.value, p)
			}
		}
	}
}
