package tailnet

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestAPI(t *testing.T) {
	var tokens, deleted int
	var keyReq map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/v2/oauth/token":
			r.ParseForm()
			if r.Form.Get("client_id") != "cid" || r.Form.Get("client_secret") != "csecret" {
				w.WriteHeader(401)
				io.WriteString(w, `{"message":"bad client"}`)
				return
			}
			tokens++
			io.WriteString(w, `{"access_token":"tok","expires_in":3600}`)
		case r.Header.Get("Authorization") != "Bearer tok":
			w.WriteHeader(401)
		case r.Method == "POST" && r.URL.Path == "/api/v2/tailnet/-/keys":
			json.NewDecoder(r.Body).Decode(&keyReq)
			io.WriteString(w, `{"key":"tskey-auth-new"}`)
		case r.Method == "GET" && r.URL.Path == "/api/v2/tailnet/-/devices":
			io.WriteString(w, `{"devices":[{"id":"1","name":"regent-dev.t.ts.net","hostname":"regent-dev","tags":["tag:regent"]},{"id":"2","name":"mac.t.ts.net","hostname":"mac"}]}`)
		case r.Method == "DELETE" && r.URL.Path == "/api/v2/device/1":
			deleted++
		default:
			w.WriteHeader(404)
			io.WriteString(w, `{"message":"not found"}`)
		}
	}))
	defer srv.Close()

	a := &API{BaseURL: srv.URL, Credentials: RefCredentials("cid", "csecret")}
	ctx := context.Background()

	k, err := MintedKey{API: a, Tags: []string{"tag:regent"}, Description: "regent dev"}.Open(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := io.ReadAll(k); string(b) != "tskey-auth-new" {
		t.Errorf("key = %q", b)
	}
	create := keyReq["capabilities"].(map[string]any)["devices"].(map[string]any)["create"].(map[string]any)
	if create["reusable"] != false || create["ephemeral"] != false || create["preauthorized"] != true {
		t.Errorf("key must be one-time, persistent and pre-approved: %v", create)
	}

	devs, err := a.Devices(ctx)
	if err != nil || len(devs) != 2 || !devs[0].HasTag("tag:regent") || devs[1].HasTag("tag:regent") {
		t.Fatalf("devices = %+v, %v", devs, err)
	}
	if err := a.DeleteDevice(ctx, "1"); err != nil || deleted != 1 {
		t.Fatalf("delete: %v (deleted %d)", err, deleted)
	}
	if err := a.DeleteDevice(ctx, "9"); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Errorf("delete unknown: err = %v", err)
	}
	if tokens != 1 {
		t.Errorf("token requested %d times, want 1 (cached)", tokens)
	}

	bad := &API{BaseURL: srv.URL, Credentials: RefCredentials("cid", "wrong")}
	if _, err := bad.Devices(ctx); err == nil || !strings.Contains(err.Error(), "bad client") {
		t.Errorf("bad secret: err = %v", err)
	}
}

func TestReadSecret(t *testing.T) {
	t.Setenv("REGENT_TEST_SECRET", " s3cret\n")
	if b, err := ReadSecret(context.Background(), "env:REGENT_TEST_SECRET"); err != nil || string(b) != "s3cret" {
		t.Errorf("env: %q, %v", b, err)
	}
	if _, err := ReadSecret(context.Background(), "env:REGENT_TEST_UNSET"); err == nil || !strings.Contains(err.Error(), "empty") {
		t.Errorf("empty: err = %v", err)
	}
	if b, _ := ReadSecret(context.Background(), "plain-id"); string(b) != "plain-id" {
		t.Errorf("literal = %q", b)
	}
}
