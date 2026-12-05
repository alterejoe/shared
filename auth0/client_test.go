// /home/altjoe/projects/shared/auth0/client_test.go FINAL
package auth0

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
)

func testClient(t *testing.T, handler http.HandlerFunc) *Client {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	client := NewClient(Config{
		Domain:       "example.auth0.test",
		ClientID:     "client-id",
		ClientSecret: "client-secret",
		Connection:   "email",
		Scope:        "openid profile email",
	}, server.Client())
	client.baseURL = server.URL
	return client
}

func TestSendCodeSendsPasswordlessRequest(t *testing.T) {
	var gotPath string
	var got map[string]string
	client := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		if r.Header.Get("Content-Type") != "application/json" {
			t.Errorf("content-type = %q, want application/json", r.Header.Get("Content-Type"))
		}
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
			t.Errorf("decode body: %v", err)
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{}`))
	})

	if err := client.SendCode(context.Background(), "player@example.com"); err != nil {
		t.Fatalf("SendCode: %v", err)
	}
	if gotPath != "/passwordless/start" {
		t.Errorf("path = %q, want /passwordless/start", gotPath)
	}
	if got["connection"] != "email" || got["send"] != "code" {
		t.Errorf("body = %v, want connection=email send=code", got)
	}
	if got["email"] != "player@example.com" {
		t.Errorf("email = %q", got["email"])
	}
	if got["client_id"] != "client-id" || got["client_secret"] != "client-secret" {
		t.Errorf("missing client credentials in body: %v", got)
	}
}

func TestVerifyCodeReturnsEmailFromIDToken(t *testing.T) {
	var form url.Values
	client := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/oauth/token" {
			t.Errorf("path = %q, want /oauth/token", r.URL.Path)
		}
		_ = r.ParseForm()
		form = r.PostForm
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id_token":"` + fakeIDToken(t, "player@example.com") + `"}`))
	})

	email, err := client.VerifyCode(context.Background(), "player@example.com", "123456")
	if err != nil {
		t.Fatalf("VerifyCode: %v", err)
	}
	if email != "player@example.com" {
		t.Errorf("email = %q, want player@example.com", email)
	}
	if form.Get("grant_type") != "http://auth0.com/oauth/grant-type/passwordless/otp" {
		t.Errorf("grant_type = %q", form.Get("grant_type"))
	}
	if form.Get("realm") != "email" || form.Get("otp") != "123456" {
		t.Errorf("form = %v, want realm=email otp=123456", form)
	}
}

func TestVerifyCodeMaps4xxToInvalidCode(t *testing.T) {
	client := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"error":"invalid_grant"}`))
	})

	_, err := client.VerifyCode(context.Background(), "player@example.com", "000000")
	if !errors.Is(err, ErrInvalidCode) {
		t.Fatalf("err = %v, want ErrInvalidCode", err)
	}
}

func TestNotConfigured(t *testing.T) {
	client := NewClient(Config{}, nil)
	if client.Configured() {
		t.Fatal("Configured() = true with empty config")
	}
	if err := client.SendCode(context.Background(), "player@example.com"); !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("err = %v, want ErrNotConfigured", err)
	}
}

func fakeIDToken(t *testing.T, email string) string {
	t.Helper()
	payload, err := json.Marshal(map[string]string{"email": email})
	if err != nil {
		t.Fatalf("marshal claims: %v", err)
	}
	return "header." + base64.RawURLEncoding.EncodeToString(payload) + ".signature"
}
