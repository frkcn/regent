package profiles

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The Linux entrypoint seeds a new home and gives it to regent. A host folder mounted
// inside the home (--mount, regent.toml mounts) isn't part of the volume: chowning it
// failed on a read-only mount and, under set -e, stopped the boot before sshd started.
func TestLinuxHomeSeedLeavesMountsAlone(t *testing.T) {
	b, err := files.ReadFile("linux/entrypoint.sh")
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	start := strings.Index(s, "if [ ! -e \"$home/.regent-home\" ]; then")
	end := strings.Index(s[start:], "\nfi\n")
	if start < 0 || end < 0 {
		t.Fatal("home seed block not found in linux/entrypoint.sh")
	}
	dir := t.TempDir()
	skel, home, bin := filepath.Join(dir, "skel"), filepath.Join(dir, "home"), filepath.Join(dir, "bin")
	for _, d := range []string{filepath.Join(skel, ".config"), filepath.Join(home, "app"), bin} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for path, body := range map[string]string{
		filepath.Join(skel, ".bashrc"):          "",
		filepath.Join(skel, ".config", "x"):     "",
		filepath.Join(home, "app", "hello.txt"): "",
		// chown records what it's asked to change; there's no regent user here.
		// A read-only mount over .config: chown fails there, and the boot must go on.
		filepath.Join(bin, "chown"): "#!/bin/sh\nfor a; do echo \"$a\"; done >> " + filepath.Join(dir, "chowned") + "\ncase \"$*\" in *.config) exit 1;; esac\n",
	} {
		if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	block := strings.ReplaceAll(s[start:start+end+len("\nfi\n")], "/etc/skel", skel)
	cmd := exec.Command("sh", "-c", "set -eu\nhome="+home+"\n"+block+"echo reached")
	cmd.Env = []string{"PATH=" + bin + ":/usr/bin:/bin"}
	out, err := cmd.CombinedOutput()
	if err != nil || !strings.HasSuffix(strings.TrimSpace(string(out)), "reached") {
		t.Fatalf("seed block failed: %v\n%s", err, out)
	}
	chowned, _ := os.ReadFile(filepath.Join(dir, "chowned"))
	got := string(chowned)
	if strings.Contains(got, filepath.Join(home, "app")) || strings.Contains(got, "-R\n") {
		t.Errorf("chowned the mounted folder:\n%s", got)
	}
	for _, want := range []string{filepath.Join(home, ".bashrc"), filepath.Join(home, ".config", "x")} {
		if !strings.Contains(got, want) {
			t.Errorf("didn't chown %s, copied from skel:\n%s", want, got)
		}
	}
}
