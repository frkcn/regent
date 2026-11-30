package tailnet

import (
	"context"
	"os"
	"os/exec"
	"testing"
)

// TestSaveKeychain writes to the real login keychain, so it only runs when asked:
// REGENT_TEST_KEYCHAIN=1 go test ./internal/tailnet -run Keychain
func TestSaveKeychain(t *testing.T) {
	if os.Getenv("REGENT_TEST_KEYCHAIN") == "" {
		t.Skip("set REGENT_TEST_KEYCHAIN=1 to test against the login keychain")
	}
	ctx := context.Background()
	t.Cleanup(func() { exec.Command("security", "delete-generic-password", "-s", "regent-test", "-a", "probe").Run() })
	ref, err := SaveKeychain(ctx, "regent-test", "probe", []byte("tskey-auth-test123-abc"))
	if err != nil {
		t.Fatal(err)
	}
	if ref != "keychain:regent-test/probe" {
		t.Errorf("ref = %q", ref)
	}
	got, err := ReadSecret(ctx, ref)
	if err != nil || string(got) != "tskey-auth-test123-abc" {
		t.Errorf("read back %q, %v", got, err)
	}
	if _, err := SaveKeychain(ctx, "regent-test", "probe", []byte("bad secret; rm -rf")); err == nil {
		t.Error("accepted a value with shell characters")
	}
}

func TestHintOf(t *testing.T) {
	for in, want := range map[string]string{
		"tskey-client-kAbc-SECRETPART": "tskey-client-…",
		"tskey-auth-kXyz-SECRET":       "tskey-auth-…",
		"hunter2":                      "7 characters",
	} {
		if got := hintOf(in); got != want {
			t.Errorf("hintOf(%q) = %q, want %q", in, got, want)
		}
	}
}
