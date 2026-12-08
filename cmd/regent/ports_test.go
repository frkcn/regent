package main

import (
	"testing"

	"github.com/frkcn/regent/internal/store"
)

func TestPortsFor(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	for _, tt := range []struct {
		flag    string
		given   bool
		dflt    string
		backend string
		want    string
		wantErr bool
	}{
		{"auto", true, "", "container", "auto", false},
		{"off", true, "auto", "container", "", false},
		{"", false, "auto", "container", "auto", false},
		{"", false, "", "container", "", false},
		{"", false, "auto", "tart", "", false}, // the default is for Linux
		{"auto", true, "", "tart", "", true},   // asked outright: say it can't
		{"some", true, "", "container", "", true},
	} {
		cfg := &store.Config{}
		cfg.Create.Ports = tt.dflt
		if err := cfg.Save(); err != nil {
			t.Fatal(err)
		}
		got, err := portsFor(tt.flag, tt.given, tt.backend)
		if (err != nil) != tt.wantErr || got != tt.want {
			t.Errorf("portsFor(%q, %v) with default %q on %s = %q, %v; want %q, error %v", tt.flag, tt.given, tt.dflt, tt.backend, got, err, tt.want, tt.wantErr)
		}
	}
}

func TestSkipPorts(t *testing.T) {
	plain, desk := skipPorts(&store.Env{}), skipPorts(&store.Env{Desktop: true})
	if plain(8080) || !desk(8080) || !desk(9222) || desk(3000) {
		t.Error("only a desktop's own ports (8080, 9222) are skipped")
	}
}
