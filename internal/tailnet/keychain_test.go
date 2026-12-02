package tailnet

import (
	"strings"
	"testing"
)

func TestKeychainLine(t *testing.T) {
	for secret, ok := range map[string]bool{
		"tskey-auth-kAbc-123":         true,
		"sk-ant-api03_AB.c/d+e=f:g~h": true,
		"a!#$%&'()*+,;<>?@[]^`{|}~b":  true,
		"has space":                   false,
		`has"quote`:                   false,
		`back\slash`:                  false,
		"":                            false,
	} {
		line, err := keychainLine("regent-secret", "openai", secret)
		if (err == nil) != ok {
			t.Errorf("%q: err = %v, want ok=%v", secret, err, ok)
			continue
		}
		if ok && !strings.HasSuffix(line, ` -w "`+secret+"\"\n") {
			t.Errorf("%q: line = %q", secret, line)
		}
	}
	if _, err := keychainLine("regent secret", "x", "v"); err == nil {
		t.Error("a service name with a space was accepted")
	}
}
