package image

import (
	"bufio"
	"flag"
	"os"
	"path/filepath"
	"testing"

	"github.com/frkcn/regent/internal/progress"
	"github.com/frkcn/regent/profiles"
)

var update = flag.Bool("update", false, "rewrite golden files")

// TestTrackerReplaysRealBuild feeds a recorded BuildKit log (an opencode image built on
// 2026-11-30) through the tracker and compares the step events with a golden file.
func TestTrackerReplaysRealBuild(t *testing.T) {
	f, err := os.Open("testdata/build-opencode.buildkit.txt")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	feats, err := profiles.Resolve([]string{"opencode"})
	if err != nil {
		t.Fatal(err)
	}
	rec := &progress.Recorder{}
	tr := NewTracker(rec, feats)
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		tr.Line(sc.Text())
	}
	tr.Finish(nil)
	got := rec.String() + "\n"

	golden := filepath.Join("testdata", "build-opencode.golden")
	if *update {
		if err := os.WriteFile(golden, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatalf("%v (run go test -update to create it)", err)
	}
	if got != string(want) {
		t.Errorf("events differ from %s (go test -update to accept):\n--- got\n%s--- want\n%s", golden, got, want)
	}
}

func TestClassify(t *testing.T) {
	cases := map[string]string{
		"[linux/arm64 9/20] RUN bash -l /opt/regent/features/claude-code.sh":                 "feature:claude-code",
		"[linux/arm64 1/6] RUN apt-get update && apt-get install -y":                         "packages",
		"[linux/arm64 3/6] RUN curl -fsSL https://pkgs.superlogical.com/rex/install.sh | sh": "rex",
		"[linux/arm64 4/6] RUN set -eu; v=$(curl -fsSL https://nodejs.org/dist/index.json":   "node",
		"[resolver] fetching image...docker.io/library/debian:trixie-slim":                   "base",
		"exporting to oci image format":                                                      "save",
		"[linux/arm64 5/20] COPY features/pi.sh /opt/regent/features/pi.sh":                  "",
		"[internal] load build context":                                                      "",
	}
	for in, want := range cases {
		if got := classify(in); got != want {
			t.Errorf("classify(%q) = %q, want %q", in, got, want)
		}
	}
}
