package main

import (
	"reflect"
	"testing"

	"github.com/frkcn/regent/internal/store"
)

func TestOpenURL(t *testing.T) {
	tests := []struct{ arg, want string }{
		{"3000", "http://localhost:3000"},
		{"localhost:8080/admin", "http://localhost:8080/admin"},
		{"https://example.com/a?b=1", "https://example.com/a?b=1"},
		{"http://127.0.0.1:5173", "http://127.0.0.1:5173"},
		{"/docs", "http://localhost/docs"},
	}
	for _, tt := range tests {
		if got, err := openURL(tt.arg); err != nil || got != tt.want {
			t.Errorf("openURL(%q) = %q, %v; want %q", tt.arg, got, err, tt.want)
		}
	}
	for _, bad := range []string{"0", "70000", "", "file:///etc/passwd", "javascript:alert(1)"} {
		if got, err := openURL(bad); err == nil {
			t.Errorf("openURL(%q) = %q, want an error", bad, got)
		}
	}
}

// The environment's own browser: Chromium on a Linux desktop, the default browser on macOS.
// A Linux environment without a desktop has no screen to open it on.
func TestOpenArgs(t *testing.T) {
	u := "http://localhost:3000"
	tests := []struct {
		env  store.Env
		want []string
	}{
		{store.Env{Name: "web", Backend: "container", Desktop: true}, []string{"--", "chromium", u}},
		{store.Env{Name: "mac", Backend: "tart"}, []string{"--", "open", u}},
		{store.Env{Name: "plain", Backend: "container"}, nil},
	}
	for _, tt := range tests {
		if got := openArgs(&tt.env, u); !reflect.DeepEqual(got, tt.want) {
			t.Errorf("%s: got %q, want %q", tt.env.Name, got, tt.want)
		}
	}
}
