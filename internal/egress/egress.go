// Package egress is regent's outbound proxy for guarded environments. A guarded
// environment sits on a host-only network whose only way out is this proxy on the Mac:
// it allows the domains in the environment's policy and refuses the rest, and it swaps
// secret placeholders for real values in requests to each secret's hosts, so agents
// never hold the real keys. For those hosts it terminates TLS with regent's own CA,
// which only guarded environments trust; other HTTPS passes through untouched.
package egress

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Port is where the proxy listens, on the guarded network's gateway.
const Port = 3128

// ValidEnvName returns an error unless name can be a secret's environment variable: a
// shell name ([A-Za-z_][A-Za-z0-9_]*). The guest writes it into /etc/environment and a
// profile.d script, where anything else could run as shell code.
func ValidEnvName(name string) error {
	if name == "" {
		return errors.New("empty")
	}
	for i, r := range name {
		if r == '_' || r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z' || i > 0 && r >= '0' && r <= '9' {
			continue
		}
		return fmt.Errorf("%q: use letters, digits and _, not starting with a digit", name)
	}
	return nil
}

// Placeholder is what a guarded environment sees instead of secret name's value.
func Placeholder(name string) string { return "regent-secret-" + name }

// DefaultAllow is what a guarded environment may reach unless told otherwise: the
// tailnet (Rex), agent APIs and the usual package registries.
var DefaultAllow = []string{
	"*.tailscale.com", "*.tailscale.io", "tailscale.com",
	"api.anthropic.com", "*.anthropic.com", "claude.ai", "*.claude.ai", "*.claude.com",
	"api.openai.com", "*.openai.com", "chatgpt.com", "*.chatgpt.com",
	"github.com", "*.github.com", "*.githubusercontent.com", "ghcr.io",
	"registry.npmjs.org", "*.npmjs.org", "nodejs.org",
	"pypi.org", "files.pythonhosted.org",
	"deb.debian.org", "security.debian.org",
	"proxy.golang.org", "sum.golang.org", "go.dev", "*.golang.org",
	"astral.sh", "*.astral.sh", "mise.run", "mise.jdx.dev", "*.jdx.dev",
	"pkgs.superlogical.com",
	"acme-v02.api.letsencrypt.org", "*.letsencrypt.org", // tailnet HTTPS certificates
}

// Policy is what the proxy knows, written by regent (Path) and reloaded on change.
type Policy struct {
	Envs    map[string]EnvPolicy `json:"envs"` // by environment name
	Secrets []Secret             `json:"secrets"`
}

// EnvPolicy is one guarded environment's rules.
type EnvPolicy struct {
	IP      string   `json:"ip,omitempty"`
	Port    int      `json:"port"`    // the proxy's loopback port for it (its ssh tunnel ends there)
	Allow   []string `json:"allow"`   // host patterns: exact, *.suffix, or *
	Secrets []string `json:"secrets"` // names of the secrets it gets
}

// Secret is a value the proxy injects: Ref (op://, keychain:, file:, env:) replaces
// Placeholder(Name) in requests to Hosts.
type Secret struct {
	Name  string   `json:"name"`
	Env   string   `json:"env"` // the variable the environment sees it as
	Hosts []string `json:"hosts"`
	Ref   string   `json:"ref"`
}

// Dir holds the proxy's state: policy, CA, log.
func Dir(stateRoot string) string { return filepath.Join(stateRoot, "egress") }

// PolicyPath is where regent writes the policy.
func PolicyPath(stateRoot string) string { return filepath.Join(Dir(stateRoot), "policy.json") }

// LoadPolicy reads a policy file (missing: empty).
func LoadPolicy(path string) (*Policy, error) {
	p := &Policy{Envs: map[string]EnvPolicy{}}
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return p, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(data, p); err != nil {
		return nil, err
	}
	if p.Envs == nil {
		p.Envs = map[string]EnvPolicy{}
	}
	return p, nil
}

// Save writes the policy atomically.
func (p *Policy) Save(path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	data, _ := json.MarshalIndent(p, "", "  ")
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// Match reports whether host matches pattern: "*", "host", or "*.suffix" (which also
// matches suffix's subdomains, not suffix itself).
func Match(pattern, host string) bool {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	pattern = strings.ToLower(pattern)
	switch {
	case pattern == "*":
		return true
	case strings.HasPrefix(pattern, "*."):
		return strings.HasSuffix(host, pattern[1:])
	default:
		return host == pattern
	}
}

func matchAny(patterns []string, host string) bool {
	for _, p := range patterns {
		if Match(p, host) {
			return true
		}
	}
	return false
}

// Proxy serves guarded environments.
type Proxy struct {
	PolicyPath string
	CA         *CA
	Log        *log.Logger
	// Resolve reads a secret reference.
	Resolve func(ctx context.Context, ref string) ([]byte, error)
	// Dial connects upstream (tests replace it).
	Dial func(ctx context.Context, network, addr string) (net.Conn, error)
	// UpstreamTLS is the client TLS config for MITM'd hosts (tests set RootCAs).
	UpstreamTLS *tls.Config
	// NameFor finds the environment with an IP (its address changes on every start).
	NameFor func(ip string) string

	mu       sync.Mutex
	policy   *Policy
	loaded   time.Time
	values   map[string]string
	valuesAt map[string]time.Time
}

func (p *Proxy) logf(f string, a ...any) {
	if p.Log != nil {
		p.Log.Printf(f, a...)
	}
}

// current returns the policy, reloading it when the file changed.
func (p *Proxy) current() *Policy {
	p.mu.Lock()
	defer p.mu.Unlock()
	fi, err := os.Stat(p.PolicyPath)
	if p.policy == nil || (err == nil && fi.ModTime().After(p.loaded)) {
		if pol, err := LoadPolicy(p.PolicyPath); err == nil {
			p.policy = pol
			if fi != nil {
				p.loaded = fi.ModTime()
			}
		}
	}
	if p.policy == nil {
		p.policy = &Policy{Envs: map[string]EnvPolicy{}}
	}
	return p.policy
}

// envFor finds the environment a connection comes from, by its address.
func (p *Proxy) envFor(remote string) (string, EnvPolicy, bool) {
	ip, _, _ := net.SplitHostPort(remote)
	pol := p.current()
	for name, e := range pol.Envs {
		if e.IP != "" && e.IP == ip {
			return name, e, true
		}
	}
	if p.NameFor != nil {
		if name := p.NameFor(ip); name != "" {
			e, ok := pol.Envs[name]
			return name, e, ok
		}
	}
	return "", EnvPolicy{}, false
}

// secretsFor are the secrets env gets that apply to host.
func (p *Proxy) secretsFor(e EnvPolicy, host string) []Secret {
	var out []Secret
	for _, s := range p.current().Secrets {
		if matchAny(e.Secrets, s.Name) && matchAny(s.Hosts, host) {
			out = append(out, s)
		}
	}
	return out
}

func (p *Proxy) value(ctx context.Context, s Secret) (string, error) {
	p.mu.Lock()
	if p.values == nil {
		p.values, p.valuesAt = map[string]string{}, map[string]time.Time{}
	}
	if v, ok := p.values[s.Name]; ok && time.Since(p.valuesAt[s.Name]) < 10*time.Minute {
		p.mu.Unlock()
		return v, nil
	}
	p.mu.Unlock()
	b, err := p.Resolve(ctx, s.Ref)
	if err != nil {
		return "", err
	}
	v := strings.TrimSpace(string(b))
	p.mu.Lock()
	p.values[s.Name], p.valuesAt[s.Name] = v, time.Now()
	p.mu.Unlock()
	return v, nil
}

// inject replaces placeholders in the request's headers (and URL query) with values.
func (p *Proxy) inject(ctx context.Context, r *http.Request, secrets []Secret) error {
	for _, s := range secrets {
		ph := Placeholder(s.Name)
		has := strings.Contains(r.URL.RawQuery, ph)
		for _, vs := range r.Header {
			for _, v := range vs {
				has = has || strings.Contains(v, ph)
			}
		}
		if !has {
			continue
		}
		v, err := p.value(ctx, s)
		if err != nil {
			return fmt.Errorf("secret %s: %w", s.Name, err)
		}
		for k, vs := range r.Header {
			for i := range vs {
				r.Header[k][i] = strings.ReplaceAll(vs[i], ph, v)
			}
		}
		r.URL.RawQuery = strings.ReplaceAll(r.URL.RawQuery, ph, v)
	}
	return nil
}

func (p *Proxy) dial(ctx context.Context, addr string) (net.Conn, error) {
	if p.Dial != nil {
		return p.Dial(ctx, "tcp", addr)
	}
	var d net.Dialer
	return d.DialContext(ctx, "tcp", addr)
}

// For serves one environment: everything arriving on its listener is its traffic.
func (p *Proxy) For(name string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		e, ok := p.current().Envs[name]
		p.serve(w, r, name, e, ok)
	})
}

// ServeHTTP handles CONNECT (HTTPS) and plain HTTP proxy requests, finding the
// environment by the client's address.
func (p *Proxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	name, e, ok := p.envFor(r.RemoteAddr)
	p.serve(w, r, name, e, ok)
}

func (p *Proxy) serve(w http.ResponseWriter, r *http.Request, name string, e EnvPolicy, ok bool) {
	host := r.URL.Hostname()
	if r.Method == http.MethodConnect {
		host, _, _ = net.SplitHostPort(r.Host)
	}
	if !ok {
		p.logf("deny  %-14s %s %s (not a guarded environment)", r.RemoteAddr, r.Method, host)
		http.Error(w, "regent: not a guarded environment", http.StatusForbidden)
		return
	}
	if !matchAny(e.Allow, host) {
		p.logf("deny  %-14s %s %s", name, r.Method, host)
		http.Error(w, "regent: "+host+" isn't allowed for "+name+" (regent egress allow "+name+" "+host+")", http.StatusForbidden)
		return
	}
	secrets := p.secretsFor(e, host)
	if r.Method == http.MethodConnect {
		p.connect(w, r, name, host, secrets)
		return
	}
	// Secrets only travel over TLS: plain HTTP would carry the real key unencrypted.
	if asksFor(r, secrets) {
		p.logf("deny  %-14s %s http://%s (secrets need https)", name, r.Method, host)
		http.Error(w, "regent: secrets are only sent over HTTPS: use https://"+host, http.StatusForbidden)
		return
	}
	p.logf("allow %-14s %s http://%s", name, r.Method, host)
	r.RequestURI = ""
	r.Header.Del("Proxy-Connection")
	resp, err := p.transport(host).RoundTrip(r)
	if err != nil {
		http.Error(w, "regent: "+err.Error(), http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()
	for k, vs := range resp.Header {
		for _, v := range vs {
			w.Header().Add(k, v)
		}
	}
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, resp.Body)
}

func (p *Proxy) transport(host string) *http.Transport {
	t := &http.Transport{
		DialContext:       func(ctx context.Context, _, addr string) (net.Conn, error) { return p.dial(ctx, addr) },
		TLSClientConfig:   p.UpstreamTLS,
		ForceAttemptHTTP2: false,
	}
	return t
}

// connect tunnels a CONNECT: passed through, or (when secrets apply) terminated with
// regent's CA so placeholders can be replaced.
func (p *Proxy) connect(w http.ResponseWriter, r *http.Request, name, host string, secrets []Secret) {
	hj, ok := w.(http.Hijacker)
	if !ok {
		http.Error(w, "regent: can't tunnel", http.StatusInternalServerError)
		return
	}
	if len(secrets) == 0 || p.CA == nil {
		up, err := p.dial(r.Context(), r.Host)
		if err != nil {
			p.logf("fail  %-14s CONNECT %s: %v", name, r.Host, err)
			http.Error(w, "regent: "+err.Error(), http.StatusBadGateway)
			return
		}
		p.logf("allow %-14s CONNECT %s", name, r.Host)
		c, buf, err := hj.Hijack()
		if err != nil {
			up.Close()
			return
		}
		_, _ = c.Write([]byte("HTTP/1.1 200 Connection established\r\n\r\n"))
		go func() {
			if buf.Reader.Buffered() > 0 {
				_, _ = io.CopyN(up, buf, int64(buf.Reader.Buffered()))
			}
			_, _ = io.Copy(up, c)
			up.Close()
		}()
		_, _ = io.Copy(c, up)
		c.Close()
		return
	}
	p.logf("allow %-14s CONNECT %s (secrets: %s)", name, r.Host, secretNames(secrets))
	c, _, err := hj.Hijack()
	if err != nil {
		return
	}
	defer c.Close()
	_, _ = c.Write([]byte("HTTP/1.1 200 Connection established\r\n\r\n"))
	cert, err := p.CA.Leaf(host)
	if err != nil {
		return
	}
	tc := tls.Server(c, &tls.Config{Certificates: []tls.Certificate{*cert}, NextProtos: []string{"http/1.1"}})
	if err := tc.Handshake(); err != nil {
		p.logf("fail  %-14s TLS %s: %v", name, host, err)
		return
	}
	defer tc.Close()
	rd := bufio.NewReader(tc)
	tr := p.transport(host)
	for {
		req, err := http.ReadRequest(rd)
		if err != nil {
			return
		}
		req.URL.Scheme, req.URL.Host = "https", r.Host
		req.RequestURI = ""
		// The guest writes the Host header. Another host than the one it connected to
		// could have a CDN that routes by Host send the injected key elsewhere.
		if reqHost := hostOnly(req.Host); reqHost != "" && !strings.EqualFold(reqHost, host) {
			p.logf("deny  %-14s %s Host %s inside CONNECT %s", name, req.Method, reqHost, host)
			resp := &http.Response{StatusCode: http.StatusMisdirectedRequest, ProtoMajor: 1, ProtoMinor: 1, Header: http.Header{},
				Body: io.NopCloser(strings.NewReader("regent: this connection is for " + host + ", not " + reqHost))}
			_ = resp.Write(tc)
			return
		}
		if err := p.inject(r.Context(), req, secrets); err != nil {
			resp := &http.Response{StatusCode: http.StatusBadGateway, ProtoMajor: 1, ProtoMinor: 1, Header: http.Header{},
				Body: io.NopCloser(strings.NewReader("regent: " + err.Error()))}
			_ = resp.Write(tc)
			return
		}
		resp, err := tr.RoundTrip(req)
		if err != nil {
			resp = &http.Response{StatusCode: http.StatusBadGateway, ProtoMajor: 1, ProtoMinor: 1, Header: http.Header{},
				Body: io.NopCloser(strings.NewReader("regent: " + err.Error()))}
		}
		err = resp.Write(tc)
		resp.Body.Close()
		if err != nil || req.Close || resp.Close {
			return
		}
	}
}

// asksFor reports whether r carries the placeholder of one of secrets.
func asksFor(r *http.Request, secrets []Secret) bool {
	for _, s := range secrets {
		ph := Placeholder(s.Name)
		if strings.Contains(r.URL.RawQuery, ph) {
			return true
		}
		for _, vs := range r.Header {
			for _, v := range vs {
				if strings.Contains(v, ph) {
					return true
				}
			}
		}
	}
	return false
}

// hostOnly is host without its port.
func hostOnly(hostport string) string {
	if h, _, err := net.SplitHostPort(hostport); err == nil {
		return h
	}
	return hostport
}

func secretNames(ss []Secret) string {
	var n []string
	for _, s := range ss {
		n = append(n, s.Name)
	}
	return strings.Join(n, ",")
}
