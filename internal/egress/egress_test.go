package egress

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
)

// rig: an upstream TLS server that echoes the Authorization header, and the proxy in
// front of it with a policy for 127.0.0.1.
func rig(t *testing.T, allow []string) (proxyURL *url.URL, ca *CA) {
	t.Helper()
	up := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "auth="+r.Header.Get("Authorization"))
	}))
	t.Cleanup(up.Close)
	dir := t.TempDir()
	ca, err := LoadOrCreateCA(dir)
	if err != nil {
		t.Fatal(err)
	}
	pol := &Policy{
		Envs:    map[string]EnvPolicy{"dev": {IP: "127.0.0.1", Allow: allow, Secrets: []string{"api"}}},
		Secrets: []Secret{{Name: "api", Env: "API_KEY", Hosts: []string{"secret.test"}, Ref: "env:X"}},
	}
	path := filepath.Join(dir, "policy.json")
	if err := pol.Save(path); err != nil {
		t.Fatal(err)
	}
	upRoots := x509.NewCertPool()
	upRoots.AddCert(up.Certificate())
	p := &Proxy{
		PolicyPath: path, CA: ca,
		Resolve: func(context.Context, string) ([]byte, error) { return []byte("REAL-VALUE\n"), nil },
		// Every host is the upstream server.
		Dial: func(ctx context.Context, n, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, n, up.Listener.Addr().String())
		},
		UpstreamTLS: &tls.Config{RootCAs: upRoots, ServerName: "example.com"},
	}
	srv := httptest.NewServer(p)
	t.Cleanup(srv.Close)
	u, _ := url.Parse(srv.URL)
	return u, ca
}

func client(proxy *url.URL, roots *x509.CertPool, serverName string) *http.Client {
	return &http.Client{Transport: &http.Transport{
		Proxy:           http.ProxyURL(proxy),
		TLSClientConfig: &tls.Config{RootCAs: roots, ServerName: serverName},
	}}
}

func get(t *testing.T, c *http.Client, u string) (int, string) {
	t.Helper()
	req, _ := http.NewRequest("GET", u, nil)
	req.Header.Set("Authorization", "Bearer "+Placeholder("api"))
	resp, err := c.Do(req)
	if err != nil {
		return 0, err.Error()
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func TestSecretIsInjectedForItsHost(t *testing.T) {
	pu, ca := rig(t, []string{"secret.test", "plain.test"})
	roots := x509.NewCertPool()
	roots.AddCert(ca.Cert)
	code, body := get(t, client(pu, roots, "secret.test"), "https://secret.test/")
	if code != 200 || body != "auth=Bearer REAL-VALUE" {
		t.Errorf("secret host: %d %q", code, body)
	}
}

func TestOtherHostsPassThroughUntouched(t *testing.T) {
	pu, _ := rig(t, []string{"secret.test", "plain.test"})
	// Not MITM'd: the client sees the upstream's own certificate (example.com).
	tr := &http.Transport{Proxy: http.ProxyURL(pu), TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}
	code, body := get(t, &http.Client{Transport: tr}, "https://plain.test/")
	if code != 200 || !strings.Contains(body, Placeholder("api")) {
		t.Errorf("plain host: %d %q (the placeholder must not be replaced)", code, body)
	}
}

func TestDeniedHost(t *testing.T) {
	pu, _ := rig(t, []string{"secret.test"})
	tr := &http.Transport{Proxy: http.ProxyURL(pu), TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}
	_, body := get(t, &http.Client{Transport: tr}, "https://evil.test/")
	if !strings.Contains(body, "Forbidden") && !strings.Contains(body, "403") {
		t.Errorf("denied host: %q", body)
	}
}

func TestMatch(t *testing.T) {
	cases := []struct {
		p, h string
		ok   bool
	}{
		{"*", "x.y", true}, {"github.com", "github.com", true}, {"github.com", "api.github.com", false},
		{"*.github.com", "api.github.com", true}, {"*.github.com", "github.com", false}, {"*.github.com", "evilgithub.com", false},
	}
	for _, c := range cases {
		if Match(c.p, c.h) != c.ok {
			t.Errorf("Match(%q, %q) = %v", c.p, c.h, !c.ok)
		}
	}
}

func TestUnknownSourceIsRefused(t *testing.T) {
	p := &Proxy{PolicyPath: filepath.Join(t.TempDir(), "none.json")}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("CONNECT", "http://x.test:443", nil)
	req.RemoteAddr = "10.9.9.9:1234"
	p.ServeHTTP(rec, req)
	if rec.Code != 403 {
		t.Errorf("code = %d", rec.Code)
	}
}

// Inside the TLS connection the guest picks the Host header. One that differs from the
// host it connected to could have a CDN route the real key to another site.
func TestSecretNotSentToAnotherHost(t *testing.T) {
	pu, ca := rig(t, []string{"secret.test"})
	roots := x509.NewCertPool()
	roots.AddCert(ca.Cert)
	req, _ := http.NewRequest("GET", "https://secret.test/", nil)
	req.Host = "attacker.test"
	req.Header.Set("Authorization", "Bearer "+Placeholder("api"))
	resp, err := client(pu, roots, "secret.test").Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if strings.Contains(string(b), "REAL-VALUE") || resp.StatusCode != http.StatusMisdirectedRequest {
		t.Errorf("Host attacker.test on secret.test: %d %q, want 421 without the secret", resp.StatusCode, b)
	}
}

// Plain HTTP would carry the real key unencrypted from the Mac: a request that asks for
// one is refused.
func TestSecretNotSentOverPlainHTTP(t *testing.T) {
	pu, _ := rig(t, []string{"secret.test"})
	code, body := get(t, client(pu, nil, ""), "http://secret.test/")
	if code != http.StatusForbidden || strings.Contains(body, "REAL-VALUE") {
		t.Errorf("plain HTTP with a placeholder: %d %q, want 403", code, body)
	}
}

func TestValidEnvName(t *testing.T) {
	for name, ok := range map[string]bool{
		"ANTHROPIC_API_KEY": true,
		"_x":                true,
		"a1":                true,
		"":                  false,
		"1KEY":              false,
		"KEY-NAME":          false,
		"KEY NAME":          false,
		"KEY=1":             false,
		"K;touch /x":        false,
		"K$(id)":            false,
		"K\nexport X":       false,
		"KÉY":               false,
	} {
		if err := ValidEnvName(name); (err == nil) != ok {
			t.Errorf("ValidEnvName(%q) = %v, want ok=%v", name, err, ok)
		}
	}
}
