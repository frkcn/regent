package applecontainer

import (
	"reflect"
	"testing"

	"github.com/frkcn/regent/internal/vm"
)

func TestRunArgs(t *testing.T) {
	got := RunArgs(vm.RunSpec{
		Name: "regent-dev", Image: "regent/linux:abc", CPUs: 4, Memory: "8G", DNS: "1.1.1.1", MTU: 1500,
		Env:     map[string]string{"B": "2", "A": "1"},
		Labels:  map[string]string{"dev.regent.name": "dev"},
		Volumes: []string{"/src:/home/regent/src:ro"},
	})
	want := []string{"run", "-d", "--name", "regent-dev", "--dns", "1.1.1.1", "--network", "default,mtu=1500",
		"-c", "4", "-m", "8G", "-e", "A=1", "-e", "B=2", "-l", "dev.regent.name=dev",
		"-v", "/src:/home/regent/src:ro", "regent/linux:abc"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("RunArgs =\n%q\nwant\n%q", got, want)
	}
}

func TestParseInspect(t *testing.T) {
	cases := []struct {
		in   string
		want vm.Info
	}{
		{`[{"status":{"state":"running","networks":[{"ipv4Address":"192.168.64.19/24"}]}}]`, vm.Info{State: "running", IP: "192.168.64.19"}},
		{`[{"status":{"state":"stopped","networks":[]}}]`, vm.Info{State: "stopped"}},
	}
	for _, c := range cases {
		got, err := ParseInspect(c.in)
		if err != nil || got != c.want {
			t.Errorf("ParseInspect(%s) = %+v, %v; want %+v", c.in, got, err, c.want)
		}
	}
	if _, err := ParseInspect("[]"); err == nil {
		t.Error("empty result accepted")
	}
}
