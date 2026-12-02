package main

import (
	"testing"

	"github.com/frkcn/regent/internal/store"
)

func TestDesktopFromForwards(t *testing.T) {
	out := []byte(`{"forwards": [
		{"state": "orphaned", "listen": "127.0.0.1:1111", "connect": "localhost:8080"},
		{"state": "active", "listen": "127.0.0.1:2222", "connect": "localhost:3000"},
		{"state": "active", "listen": "127.0.0.1:59719", "connect": "localhost:8080"}]}`)
	if got := desktopFromForwards(out, &store.Env{Name: "desk"}); got != "http://localhost:59719/" {
		t.Errorf("linux: %q", got)
	}
	mac := &store.Env{Name: "mac", Backend: "tart", DesktopToken: "tok"}
	if got := desktopFromForwards(out, mac); got != "http://localhost:59719/#token=tok" {
		t.Errorf("macos: %q", got)
	}
	if got := desktopFromForwards([]byte(`{"forwards": []}`), mac); got != "" {
		t.Errorf("none open: %q", got)
	}
}
