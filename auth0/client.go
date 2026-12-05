// /home/altjoe/projects/shared/auth0/client.go FINAL-2
// Package auth0 implements the Auth0 passwordless email OTP flow: send a
// one-time code, then exchange it for tokens. It has no dependencies beyond the
// standard library so any application (web, scraper, cli) can import it and it
// can be unit-tested against a fake HTTP server.
//
// Auth0 only proves the email; the calling application decides access by
// matching the returned address against its own user records. See
// volleyball docs/18-auth0-passwordless.md for the tenant/terraform setup.
package auth0

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

// ErrNotConfigured means the AUTH0_* environment is missing (auth disabled).
var ErrNotConfigured = errors.New("auth0 not configured")

// ErrInvalidCode means Auth0 rejected the submitted one-time code.
var ErrInvalidCode = errors.New("invalid or expired code")

// Config is the Auth0 passwordless configuration, read from the environment.
type Config struct {
	Domain       string
	ClientID     string
	ClientSecret string
	Connection   string
	Scope        string
}

// ConfigFromEnv reads AUTH0_* with sane defaults for connection and scope.
func ConfigFromEnv() Config {
	connection := strings.TrimSpace(os.Getenv("AUTH0_CONNECTION"))
	if connection == "" {
		connection = "email"
	}
	scope := strings.TrimSpace(os.Getenv("AUTH0_SCOPE"))
	if scope == "" {
		scope = "openid profile email"
	}
	return Config{
		Domain:       strings.TrimRight(strings.TrimSpace(os.Getenv("AUTH0_DOMAIN")), "/"),
		ClientID:     strings.TrimSpace(os.Getenv("AUTH0_CLIENT_ID")),
		ClientSecret: strings.TrimSpace(os.Getenv("AUTH0_CLIENT_SECRET")),
		Connection:   connection,
		Scope:        scope,
	}
}

func (c Config) configured() bool {
	return c.Domain != "" && c.ClientID != "" && c.ClientSecret != ""
}

// Client talks to one Auth0 tenant.
type Client struct {
	cfg     Config
	http    *http.Client
	baseURL string // test override; empty means https://<Domain>
}

// NewClient builds a client. Pass a custom *http.Client for tests.
func NewClient(cfg Config, httpClient *http.Client) *Client {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 10 * time.Second}
	}
	return &Client{cfg: cfg, http: httpClient}
}

// Configured reports whether the tenant credentials are present.
func (c *Client) Configured() bool { return c.cfg.configured() }

// SendCode asks Auth0 to email a one-time code to address.
func (c *Client) SendCode(ctx context.Context, address string) error {
	return c.postJSON(ctx, "/passwordless/start", map[string]string{
		"client_id":     c.cfg.ClientID,
		"client_secret": c.cfg.ClientSecret,
		"connection":    c.cfg.Connection,
		"email":         address,
		"send":          "code",
	})
}

// VerifyCode exchanges address + code for tokens and returns the verified email.
func (c *Client) VerifyCode(ctx context.Context, address, code string) (string, error) {
	form := url.Values{}
	form.Set("grant_type", "http://auth0.com/oauth/grant-type/passwordless/otp")
	form.Set("client_id", c.cfg.ClientID)
	form.Set("client_secret", c.cfg.ClientSecret)
	form.Set("username", address)
	form.Set("otp", code)
	form.Set("realm", c.cfg.Connection)
	form.Set("scope", c.cfg.Scope)

	var out struct {
		IDToken string `json:"id_token"`
	}
	if err := c.postForm(ctx, "/oauth/token", form, &out); err != nil {
		var status *statusError
		if errors.As(err, &status) && status.code >= 400 && status.code < 500 {
			return "", ErrInvalidCode
		}
		return "", err
	}
	email, err := emailFromIDToken(out.IDToken)
	if err != nil {
		return "", err
	}
	if email == "" {
		// Fall back to the requested address if the token carried no email claim.
		return address, nil
	}
	return email, nil
}

// emailFromIDToken reads the `email` claim from the (already trusted, obtained
// server-to-server over TLS) id_token without re-verifying the signature.
func emailFromIDToken(token string) (string, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return "", fmt.Errorf("malformed id_token")
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return "", fmt.Errorf("decode id_token: %w", err)
	}
	var claims struct {
		Email string `json:"email"`
	}
	if err := json.Unmarshal(payload, &claims); err != nil {
		return "", fmt.Errorf("parse id_token: %w", err)
	}
	return claims.Email, nil
}

type statusError struct {
	code int
	body string
}

func (e *statusError) Error() string { return fmt.Sprintf("auth0 status %d", e.code) }

func (c *Client) postJSON(ctx context.Context, path string, body any) error {
	encoded, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.url(path), bytes.NewReader(encoded))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	return c.do(req, nil)
}

func (c *Client) postForm(ctx context.Context, path string, form url.Values, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.url(path), strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return c.do(req, out)
}

func (c *Client) url(path string) string {
	if c.baseURL != "" {
		return c.baseURL + path
	}
	return "https://" + c.cfg.Domain + path
}

func (c *Client) do(req *http.Request, out any) error {
	if !c.cfg.configured() {
		return ErrNotConfigured
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode >= 400 {
		return &statusError{code: resp.StatusCode, body: string(body)}
	}
	if out != nil {
		return json.Unmarshal(body, out)
	}
	return nil
}
