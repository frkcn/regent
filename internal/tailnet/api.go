package tailnet

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"
)

// API is a Tailscale API client authenticated with an OAuth client. It needs the scopes
// "devices:core" (write) and "auth_keys" (write), both for the tags regent uses.
type API struct {
	BaseURL string // default https://api.tailscale.com
	// Credentials returns the OAuth client ID and secret; it's called on first use.
	Credentials func(ctx context.Context) (id, secret []byte, err error)
	HTTP        *http.Client

	mu      sync.Mutex
	token   string
	expires time.Time
}

// Device is a tailnet device.
type Device struct {
	ID       string    `json:"id"`
	Name     string    `json:"name"` // FQDN, e.g. regent-dev.tail1234.ts.net
	Hostname string    `json:"hostname"`
	Tags     []string  `json:"tags"`
	LastSeen time.Time `json:"lastSeen"`
}

// HasTag reports whether the device carries tag.
func (d Device) HasTag(tag string) bool { return slices.Contains(d.Tags, tag) }

func (a *API) base() string {
	if a.BaseURL != "" {
		return strings.TrimRight(a.BaseURL, "/")
	}
	return "https://api.tailscale.com"
}

func (a *API) client() *http.Client {
	if a.HTTP != nil {
		return a.HTTP
	}
	return &http.Client{Timeout: 30 * time.Second}
}

func (a *API) accessToken(ctx context.Context) (string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.token != "" && time.Now().Before(a.expires) {
		return a.token, nil
	}
	id, secret, err := a.Credentials(ctx)
	if err != nil {
		return "", fmt.Errorf("tailscale oauth client: %w", err)
	}
	form := url.Values{"client_id": {string(id)}, "client_secret": {string(secret)}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.base()+"/api/v2/oauth/token", strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	var tok struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int    `json:"expires_in"`
	}
	if err := a.do(req, &tok); err != nil {
		return "", fmt.Errorf("tailscale oauth token: %w", err)
	}
	if tok.AccessToken == "" {
		return "", fmt.Errorf("tailscale oauth token: empty response")
	}
	a.token = tok.AccessToken
	a.expires = time.Now().Add(time.Duration(tok.ExpiresIn)*time.Second - time.Minute)
	return a.token, nil
}

func (a *API) call(ctx context.Context, method, path string, body, out any) error {
	tok, err := a.accessToken(ctx)
	if err != nil {
		return err
	}
	var r io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		r = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, a.base()+path, r)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	return a.do(req, out)
}

func (a *API) do(req *http.Request, out any) error {
	resp, err := a.client().Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode/100 != 2 {
		var e struct {
			Message string `json:"message"`
		}
		_ = json.Unmarshal(b, &e)
		if e.Message == "" {
			e.Message = strings.TrimSpace(string(b))
		}
		return fmt.Errorf("%s %s: %s: %s", req.Method, req.URL.Path, resp.Status, e.Message)
	}
	if out != nil && len(b) > 0 {
		return json.Unmarshal(b, out)
	}
	return nil
}

// CreateAuthKey creates a one-time, pre-approved, non-ephemeral auth key for tags that
// expires in ten minutes. It is used once, to enroll one environment.
func (a *API) CreateAuthKey(ctx context.Context, description string, tags []string) ([]byte, error) {
	body := map[string]any{
		"capabilities": map[string]any{"devices": map[string]any{"create": map[string]any{
			"reusable": false, "ephemeral": false, "preauthorized": true, "tags": tags,
		}}},
		"expirySeconds": 600,
		"description":   description,
	}
	var out struct {
		Key string `json:"key"`
	}
	if err := a.call(ctx, http.MethodPost, "/api/v2/tailnet/-/keys", body, &out); err != nil {
		return nil, err
	}
	if out.Key == "" {
		return nil, fmt.Errorf("create auth key: empty key in response")
	}
	return []byte(out.Key), nil
}

// Devices lists the tailnet's devices.
func (a *API) Devices(ctx context.Context) ([]Device, error) {
	var out struct {
		Devices []Device `json:"devices"`
	}
	err := a.call(ctx, http.MethodGet, "/api/v2/tailnet/-/devices", nil, &out)
	return out.Devices, err
}

// DeleteDevice removes a device from the tailnet.
func (a *API) DeleteDevice(ctx context.Context, id string) error {
	return a.call(ctx, http.MethodDelete, "/api/v2/device/"+url.PathEscape(id), nil, nil)
}

// MintedKey is a KeySource that creates a one-time key through the API for each use.
type MintedKey struct {
	API         *API
	Tags        []string
	Description string
}

func (m MintedKey) String() string { return "a one-time key from the Tailscale API" }

// Open creates the key.
func (m MintedKey) Open(ctx context.Context) (io.ReadCloser, error) {
	k, err := m.API.CreateAuthKey(ctx, m.Description, m.Tags)
	if err != nil {
		return nil, err
	}
	return io.NopCloser(bytes.NewReader(k)), nil
}

// RefKey is a KeySource reading a reusable auth key from a secret reference.
type RefKey string

func (r RefKey) String() string { return redact(string(r)) }

// Open reads the key.
func (r RefKey) Open(ctx context.Context) (io.ReadCloser, error) {
	b, err := ReadSecret(ctx, string(r))
	if err != nil {
		return nil, err
	}
	return io.NopCloser(bytes.NewReader(b)), nil
}

// RefCredentials reads an OAuth client's ID and secret from secret references.
func RefCredentials(idRef, secretRef string) func(context.Context) ([]byte, []byte, error) {
	return func(ctx context.Context) ([]byte, []byte, error) {
		id, err := ReadSecret(ctx, idRef)
		if err != nil {
			return nil, nil, err
		}
		secret, err := ReadSecret(ctx, secretRef)
		if err != nil {
			return nil, nil, err
		}
		return id, secret, nil
	}
}

// Check verifies the OAuth client: it gets a token, lists devices (devices:core) and
// lists auth keys (auth_keys). It returns the number of tag:regent devices.
func (a *API) Check(ctx context.Context, tag string) (int, error) {
	devs, err := a.Devices(ctx)
	if err != nil {
		return 0, fmt.Errorf("devices: %w", err)
	}
	if err := a.call(ctx, http.MethodGet, "/api/v2/tailnet/-/keys", nil, nil); err != nil {
		return 0, fmt.Errorf("auth keys: %w", err)
	}
	n := 0
	for _, d := range devs {
		if d.HasTag(tag) {
			n++
		}
	}
	return n, nil
}
