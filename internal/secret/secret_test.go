package secret

import (
	"context"
	"strings"
	"testing"
)

func TestRead(t *testing.T) {
	t.Setenv("REGENT_TEST_SECRET", " s3cret\n")
	tests := []struct {
		ref     string
		want    string
		wantErr string
	}{
		{ref: "env:REGENT_TEST_SECRET", want: "s3cret"},
		{ref: "env:REGENT_TEST_UNSET", wantErr: "empty"},
		// A literal secret would end up in config.toml and in regent secret ls.
		{ref: "sk-proj-abc123", wantErr: "not a secret reference"},
		{ref: "plain-id", wantErr: "not a secret reference"},
	}
	for _, tt := range tests {
		b, err := Read(context.Background(), tt.ref, "")
		if tt.wantErr != "" {
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("Read(%q) err = %v, want %q", tt.ref, err, tt.wantErr)
			}
			if err != nil && strings.Contains(err.Error(), "abc123") {
				t.Errorf("Read(%q) err shows the value: %v", tt.ref, err)
			}
			continue
		}
		if err != nil || string(b) != tt.want {
			t.Errorf("Read(%q) = %q, %v; want %q", tt.ref, b, err, tt.want)
		}
	}
}

func TestCheckRef(t *testing.T) {
	for s, ok := range map[string]bool{
		"op://Vault/Item/field":    true,
		"keychain:regent/openai":   true,
		"file:/tmp/key":            true,
		"env:KEY":                  true,
		" op://Vault/Item/field\n": true,
		"sk-proj-abc":              false,
		"":                         false,
		"keychain":                 false,
	} {
		if err := CheckRef(s); (err == nil) != ok {
			t.Errorf("CheckRef(%q) = %v, want ok=%v", s, err, ok)
		}
	}
}
