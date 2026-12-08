package project

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestParse(t *testing.T) {
	dir := t.TempDir()
	dir, _ = filepath.EvalSymlinks(dir)
	if err := os.MkdirAll(filepath.Join(dir, "src"), 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := Parse(`
name = "api"
profile = "linux"
agents = ["claude-code"]
desktop = true
cpus = 8
memory = "16G"
network = "ssh"
idle_stop = "30m"
egress = "guarded"
allow = ["registry.npmjs.org"]
mounts = [".:/home/regent/app", "src:ro"]
provision = ["sudo apt-get install -y postgresql", "  ", "cd ~/app && npm ci"]
boot = ["sudo service postgresql start"]
ready = "pg_isready"
ready_timeout = "90s"
ports = "off"
`, dir)
	if err != nil {
		t.Fatal(err)
	}
	if f.Name != "api" || f.Ports != "off" || f.CPUs != 8 || f.Memory != "16G" || !*f.Desktop || len(*f.Agents) != 1 {
		t.Errorf("fields: %+v", f)
	}
	wantMounts := []string{dir + ":/home/regent/app", filepath.Join(dir, "src") + ":ro"}
	if strings.Join(f.Mounts, ",") != strings.Join(wantMounts, ",") {
		t.Errorf("mounts = %v, want %v", f.Mounts, wantMounts)
	}
	if len(f.Provision) != 2 || len(f.Boot) != 1 || f.Ready != "pg_isready" || f.ReadyTimeout != 90*time.Second {
		t.Errorf("steps: %q %q %q %v", f.Provision, f.Boot, f.Ready, f.ReadyTimeout)
	}
}

func TestParseDefaults(t *testing.T) {
	f, err := Parse(`ready = "true"`, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if f.Agents != nil || f.Desktop != nil || f.CPUs != 0 || f.ReadyTimeout != DefaultReadyTimeout {
		t.Errorf("unset fields should stay unset: %+v", f)
	}
	f, err = Parse(`agents = []`, t.TempDir())
	if err != nil || f.Agents == nil || len(*f.Agents) != 0 {
		t.Errorf("agents = [] should mean none: %+v, %v", f, err)
	}
}

func TestParseRefuses(t *testing.T) {
	dir := t.TempDir()
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct{ text, want string }{
		{`cpu = 4`, "unknown key cpu"},
		{`share = ["gh"]`, "share isn't allowed"},
		{`secrets = ["openai"]`, "secrets isn't allowed"},
		{`network = "wifi"`, "network"},
		{`egress = "closed"`, "egress"},
		{`ports = "all"`, "ports"},
		{`ports = "auto"`, "--ports auto"},
		{`network = "tailnet"`, "--network tailnet"},
		{`egress = "open"`, "--egress open"},
		{`name = "../x"`, "name"},
		{`name = "Bad_Name"`, "name"},
		{`idle_stop = "30s"`, "idle_stop"},
		{`idle_stop = "1hr"`, "idle_stop"},
		{`allow = ["x.com"]`, "guarded"},
		{`cpus = -1`, "cpus"},
		{`ready_timeout = "soon"`, "ready_timeout"},
		{`mounts = ["../"]`, "outside"},
		{`mounts = ["/etc"]`, "outside"},
		{`mounts = ["~/.ssh"]`, "inside the project"},
		{`mounts = ["link"]`, "outside"},
		{`mounts = ["missing"]`, "missing"},
		{`name = `, ""},
	} {
		_, err := Parse(tt.text, dir)
		if err == nil || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("Parse(%q) error = %v, want one mentioning %q", tt.text, err, tt.want)
		}
	}
}

func TestLoadStepsIgnoresTheRest(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, FileName)
	text := "mounts = [\"gone:/home/regent/gone\"]\nprovision = [\"make\"]\nboot = [\"b\"]\nready = \"r\"\nready_timeout = \"10s\"\n"
	if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(p); err == nil {
		t.Fatal("Load: want an error for a mount that's gone")
	}
	f, err := LoadSteps(p)
	if err != nil {
		t.Fatal(err)
	}
	if len(f.Provision) != 1 || len(f.Boot) != 1 || f.Ready != "r" || f.ReadyTimeout != 10*time.Second {
		t.Errorf("LoadSteps = %+v", f)
	}
}

func TestFind(t *testing.T) {
	root := t.TempDir()
	deep := filepath.Join(root, "a", "b")
	if err := os.MkdirAll(deep, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, FileName), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := Find(deep)
	if err != nil || got != filepath.Join(root, FileName) {
		t.Errorf("Find = %q, %v", got, err)
	}
	if _, err := Find(t.TempDir()); err == nil {
		t.Error("Find found a file that isn't there")
	}
}

func TestEnvName(t *testing.T) {
	for _, tt := range []struct{ name, dir, want string }{
		{"api", "/x/whatever", "api"},
		{"", "/x/My_App", "my-app"},
		{"", "/x/2fast", "fast"},
		{"", "/x/__", "project"},
		{"", "/x/" + strings.Repeat("a", 40), strings.Repeat("a", 32)},
	} {
		f := &File{Name: tt.name, Dir: tt.dir}
		if got := f.EnvName(); got != tt.want {
			t.Errorf("EnvName(%q, %q) = %q, want %q", tt.name, tt.dir, got, tt.want)
		}
	}
}
