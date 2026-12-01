package tart

import (
	"reflect"
	"testing"
)

func TestParseList(t *testing.T) {
	vms, err := ParseList(`[{"Name":"regent-mac","Source":"local","State":"running","Disk":50,"Size":20},{"Name":"ghcr.io/cirruslabs/macos-golden-gate-base:latest","Source":"OCI","State":"stopped"}]`)
	if err != nil || len(vms) != 2 || !vms[0].Running || vms[1].Running {
		t.Fatalf("ParseList = %+v, %v", vms, err)
	}
}

func TestDirs(t *testing.T) {
	got := Dirs([]string{"/data/shared/gh:/regent-shared/gh", "/data/shared/git:/regent-shared/git:ro"})
	want := []string{"gh:/data/shared/gh", "git:/data/shared/git:ro"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Dirs = %q, want %q", got, want)
	}
}

func TestMegabytes(t *testing.T) {
	for in, want := range map[string]int{"8G": 8192, "512M": 512, "16g": 16384, "x": 0} {
		if got := megabytes(in); got != want {
			t.Errorf("megabytes(%q) = %d, want %d", in, got, want)
		}
	}
}
