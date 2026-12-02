package profiles

import (
	"os/exec"
	"strings"
	"testing"
)

// The macOS boot script runs with set -euo pipefail. Its shared-items block once ended
// the whole script when there was nothing to export (no git identity, only linked
// folders), so create and start failed without a reason.
func TestMacBootShareBlock(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("no bash")
	}
	b, err := files.ReadFile("macos/boot.sh")
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	start := strings.Index(s, "{\n  printf '%s\\n' \"${REGENT_SHARE_ENV:-}\"")
	end := strings.Index(s, "} | sudo tee /etc/regent/share.sh")
	if start < 0 || end < start {
		t.Fatal("shared-items block not found in macos/boot.sh")
	}
	script := "set -euo pipefail\n" + s[start:end] + "} | cat\necho reached"
	for _, v := range []string{"", "GIT_AUTHOR_NAME=A B", "X=1;Y=2;"} {
		cmd := exec.Command("bash", "-c", script)
		cmd.Env = []string{"PATH=/usr/bin:/bin", "REGENT_SHARE_ENV=" + v}
		out, err := cmd.CombinedOutput()
		if err != nil || !strings.HasSuffix(strings.TrimSpace(string(out)), "reached") {
			t.Errorf("REGENT_SHARE_ENV=%q: %v\n%s", v, err, out)
		}
	}
}
