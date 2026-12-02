package image

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/frkcn/regent/internal/progress"
	"github.com/frkcn/regent/internal/vm/fake"
	"github.com/frkcn/regent/profiles"
)

// A first create sits through a build of a few minutes; it should say so up front (and
// that later ones are quick), so it doesn't look stuck. A cached image says nothing.
func TestEnsureSaysWhenItBuilds(t *testing.T) {
	prof, err := profiles.Get("linux")
	if err != nil {
		t.Fatal(err)
	}
	b := fake.New()
	plain, _ := Name(prof, nil, time.Time{})
	refreshed, _ := Name(prof, nil, time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC))

	for _, tt := range []struct {
		name, image, want string
	}{
		{"first build", plain, "a few minutes, once"},
		{"cached", plain, ""},
		{"refresh", refreshed, "a few minutes"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			rec := &progress.Recorder{}
			if _, err := Ensure(context.Background(), b, rec, prof, nil, tt.image, "", t.TempDir()); err != nil {
				t.Fatal(err)
			}
			var logs []string
			for _, l := range strings.Split(rec.String(), "\n") {
				if strings.HasPrefix(l, "log ") {
					logs = append(logs, l)
				}
			}
			got := strings.Join(logs, "\n")
			if tt.want == "" && got != "" || tt.want != "" && !strings.Contains(got, tt.want) {
				t.Errorf("logs = %q, want one with %q", got, tt.want)
			}
		})
	}
}
