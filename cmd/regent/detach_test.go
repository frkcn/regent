package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/frkcn/regent/internal/ui"
)

// detachScript runs in the environment's shell: it must return at once with the pid, and
// the command (quotes and all) must run on with its output in the log.
func TestDetachScriptRunsInTheBackground(t *testing.T) {
	home := t.TempDir()
	log := ".local/state/regent/background/test.log"
	command := `echo "it's here"; sleep 1; echo done`

	start := time.Now()
	c := exec.Command("bash", "-c", detachScript(command, log))
	c.Env = append(os.Environ(), "HOME="+home)
	out, err := c.Output()
	if err != nil {
		t.Fatal(err)
	}
	if took := time.Since(start); took > 900*time.Millisecond {
		t.Errorf("detachScript waited %v for the command", took)
	}
	if _, err := strconv.Atoi(strings.TrimSpace(string(out))); err != nil {
		t.Fatalf("detachScript printed %q, want a pid", out)
	}
	path := filepath.Join(home, log)
	var b []byte
	for i := 0; i < 40; i++ {
		b, _ = os.ReadFile(path)
		if strings.Contains(string(b), "done") {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if got := string(b); got != "it's here\ndone\n" {
		t.Errorf("log = %q", got)
	}
}

func TestDetachResult(t *testing.T) {
	log := ".local/state/regent/background/20261203-005501.log"
	if got := detachResult(ui.Theme{ASCII: true}, "web", "1234\n", log); got != "1234\n" {
		t.Errorf("for scripts: %q", got)
	}
	want := "ok Running in the background on web (pid 1234)\n" +
		"  log   ~/" + log + "  (regent ssh web -- tail -f " + log + ")\n" +
		"  stop  regent ssh web -- kill -- -1234\n"
	if got := detachResult(ui.Theme{ASCII: true, TTY: true}, "web", "1234\n", log); got != want {
		t.Errorf("in a terminal:\n%s\nwant:\n%s", got, want)
	}
}
