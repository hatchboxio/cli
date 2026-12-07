package auth

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// fakeServer is a Hatchbox OAuth provider that hands out numbered tokens.
type fakeServer struct {
	*httptest.Server
	challenge string
	refreshes atomic.Int32
	revoked   []string
	mu        sync.Mutex
}

func newFakeServer(t *testing.T) *fakeServer {
	f := &fakeServer{}
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.ParseForm()
		if r.Form.Get("client_id") != ClientID {
			t.Errorf("client_id = %q", r.Form.Get("client_id"))
		}
		switch r.URL.Path {
		case "/oauth/token":
			switch r.Form.Get("grant_type") {
			case "authorization_code":
				if challenge(r.Form.Get("code_verifier")) != f.challenge || r.Form.Get("code") != "good-code" {
					w.WriteHeader(http.StatusBadRequest)
					json.NewEncoder(w).Encode(map[string]string{"error": "invalid_grant"})
					return
				}
				json.NewEncoder(w).Encode(map[string]any{"access_token": "access-1", "refresh_token": "refresh-1", "expires_in": 3600, "scope": Scopes})
			case "refresh_token":
				n := f.refreshes.Add(1)
				if r.Form.Get("refresh_token") == "revoked" {
					w.WriteHeader(http.StatusBadRequest)
					json.NewEncoder(w).Encode(map[string]string{"error": "invalid_grant"})
					return
				}
				time.Sleep(50 * time.Millisecond) // long enough for a second refresher to pile up
				json.NewEncoder(w).Encode(map[string]any{"access_token": "access-" + string(rune('1'+n)), "refresh_token": "refresh-" + string(rune('1'+n)), "expires_in": 3600})
			}
		case "/oauth/revoke":
			f.mu.Lock()
			f.revoked = append(f.revoked, r.Form.Get("token"))
			f.mu.Unlock()
		}
	}))
	t.Cleanup(f.Close)
	return f
}

func TestLoginRejectsWrongStateThenSignsIn(t *testing.T) {
	server := newFakeServer(t)
	o := &OAuth{Host: server.URL, HTTP: server.Client()}
	o.Open = func(authorize string) error {
		u, _ := url.Parse(authorize)
		q := u.Query()
		redirect, _ := url.Parse(q.Get("redirect_uri"))
		if redirect.Hostname() != "127.0.0.1" {
			t.Errorf("redirect_uri %s isn't on 127.0.0.1", redirect)
		}
		if q.Get("code_challenge_method") != "S256" || q.Get("scope") != Scopes {
			t.Errorf("authorize params: %v", q)
		}
		server.challenge = q.Get("code_challenge")

		go func() {
			forged := redirect.String() + "?code=evil-code&state=wrong"
			if resp, err := http.Get(forged); err != nil || resp.StatusCode != http.StatusBadRequest {
				t.Errorf("wrong state: %v %v", resp.Status, err)
			}
			real := redirect.String() + "?" + url.Values{"code": {"good-code"}, "state": {q.Get("state")}, "iss": {server.URL}}.Encode()
			http.Get(real)
		}()
		return nil
	}

	c, err := o.Login(context.Background(), io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if c.AccessToken != "access-1" || c.RefreshToken != "refresh-1" || c.Personal() {
		t.Errorf("credential = %+v", c)
	}
}

func TestLoginRejectsCodeFromAnotherIssuer(t *testing.T) {
	server := newFakeServer(t)
	o := &OAuth{Host: server.URL, HTTP: server.Client()}
	o.Open = func(authorize string) error {
		u, _ := url.Parse(authorize)
		q := u.Query()
		go http.Get(q.Get("redirect_uri") + "?" + url.Values{"code": {"good-code"}, "state": {q.Get("state")}, "iss": {"https://evil.example"}}.Encode())
		return nil
	}
	if _, err := o.Login(context.Background(), io.Discard); err == nil || !strings.Contains(err.Error(), "evil.example") {
		t.Fatalf("err = %v", err)
	}
}

func TestLoginRejectsCodeWithoutIssuer(t *testing.T) {
	server := newFakeServer(t)
	o := &OAuth{Host: server.URL, HTTP: server.Client()}
	o.Open = func(authorize string) error {
		u, _ := url.Parse(authorize)
		q := u.Query()
		go http.Get(q.Get("redirect_uri") + "?" + url.Values{"code": {"good-code"}, "state": {q.Get("state")}}.Encode())
		return nil
	}
	if _, err := o.Login(context.Background(), io.Discard); err == nil || !strings.Contains(err.Error(), "an unknown server") {
		t.Fatalf("err = %v", err)
	}
}

func TestLoginCancelled(t *testing.T) {
	server := newFakeServer(t)
	o := &OAuth{Host: server.URL, HTTP: server.Client()}
	o.Open = func(authorize string) error {
		u, _ := url.Parse(authorize)
		q := u.Query()
		go http.Get(q.Get("redirect_uri") + "?" + url.Values{"error": {"access_denied"}, "state": {q.Get("state")}}.Encode())
		return nil
	}
	if _, err := o.Login(context.Background(), io.Discard); err == nil || err.Error() != "sign-in was cancelled" {
		t.Fatalf("err = %v", err)
	}
}

func TestConcurrentCommandsRefreshOnce(t *testing.T) {
	server := newFakeServer(t)
	store := NewStore(t.TempDir())
	store.Put(server.URL, Credential{AccessToken: "old", RefreshToken: "refresh-1", ExpiresAt: time.Now().Add(-time.Minute)})
	t.Setenv("HATCHBOX_API_TOKEN", "")

	// Separate Sources and Stores, like separate processes sharing the file
	tokens := make([]string, 4)
	var wg sync.WaitGroup
	for i := range tokens {
		wg.Add(1)
		go func() {
			defer wg.Done()
			s := &Source{OAuth: &OAuth{Host: server.URL, HTTP: server.Client()}, Store: NewStore(store.dir())}
			token, err := s.Token(context.Background())
			if err != nil {
				t.Error(err)
			}
			tokens[i] = token
		}()
	}
	wg.Wait()

	if n := server.refreshes.Load(); n != 1 {
		t.Errorf("refreshed %d times, want 1", n)
	}
	for _, token := range tokens {
		if token != "access-2" {
			t.Errorf("tokens = %v", tokens)
		}
	}
}

func TestRevokedRefreshTokenSignsOut(t *testing.T) {
	server := newFakeServer(t)
	store := NewStore(t.TempDir())
	store.Put(server.URL, Credential{AccessToken: "old", RefreshToken: "revoked", ExpiresAt: time.Now().Add(-time.Minute)})
	s := &Source{OAuth: &OAuth{Host: server.URL, HTTP: server.Client()}, Store: store}
	t.Setenv("HATCHBOX_API_TOKEN", "")

	if _, err := s.Token(context.Background()); err == nil || !strings.Contains(err.Error(), "hatchbox login") {
		t.Fatalf("err = %v", err)
	}
	if _, ok, _ := store.Get(server.URL); ok {
		t.Error("credential kept after invalid_grant")
	}
}

func TestTokensAreKeptPerHost(t *testing.T) {
	store := NewStore(t.TempDir())
	store.Put("https://hatchbox.io", Credential{AccessToken: "production-token"})
	s := &Source{OAuth: &OAuth{Host: "https://attacker.example"}, Store: store}
	t.Setenv("HATCHBOX_API_TOKEN", "")

	if token, err := s.Token(context.Background()); err != ErrSignedOut {
		t.Fatalf("got %q, %v; want ErrSignedOut", token, err)
	}
}

func TestPersonalTokenNeverRefreshes(t *testing.T) {
	store := NewStore(t.TempDir())
	store.Put("https://hatchbox.io", Credential{AccessToken: "personal"})
	s := &Source{OAuth: &OAuth{Host: "https://hatchbox.io"}, Store: store}
	t.Setenv("HATCHBOX_API_TOKEN", "")

	if token, err := s.Token(context.Background()); err != nil || token != "personal" {
		t.Fatalf("got %q, %v", token, err)
	}
}

func (s *Store) dir() string { return filepath.Dir(s.path) }

func TestLoginAcceptsAPastedAddress(t *testing.T) {
	server := newFakeServer(t)
	pasteReader, paste := io.Pipe()
	o := &OAuth{Host: server.URL, HTTP: server.Client(), Paste: pasteReader}
	o.Open = func(authorize string) error {
		u, _ := url.Parse(authorize)
		q := u.Query()
		server.challenge = q.Get("code_challenge")
		go func() {
			// The browser couldn't reach the loopback address, so the user pastes it
			io.WriteString(paste, "http://127.0.0.1:1/callback?code=evil-code&state=other-sign-in\n")
			io.WriteString(paste, "  "+q.Get("redirect_uri")+"?"+url.Values{"code": {"good-code"}, "state": {q.Get("state")}, "iss": {server.URL}}.Encode()+"\n")
		}()
		return nil
	}
	var out strings.Builder
	c, err := o.Login(context.Background(), &out)
	if err != nil || c.AccessToken != "access-1" {
		t.Fatalf("got %+v, %v", c, err)
	}
	if !strings.Contains(out.String(), "different sign-in") {
		t.Errorf("didn't explain the wrong address: %q", out.String())
	}
}

func TestEnvTokenOnlyGoesToTheDefaultHost(t *testing.T) {
	t.Setenv("HATCHBOX_API_TOKEN", "from-env")
	store := NewStore(t.TempDir())

	s := &Source{OAuth: &OAuth{Host: "https://attacker.example"}, Store: store}
	if token, err := s.Token(context.Background()); err != ErrSignedOut {
		t.Errorf("other host got %q, %v", token, err)
	}
	s = &Source{OAuth: &OAuth{Host: "https://hatchbox.io"}, Store: store}
	if token, _ := s.Token(context.Background()); token != "from-env" {
		t.Errorf("default host got %q", token)
	}
}

func TestGoroutinesSharingAStoreRefreshOnce(t *testing.T) {
	server := newFakeServer(t)
	store := NewStore(t.TempDir())
	store.Put(server.URL, Credential{AccessToken: "old", RefreshToken: "refresh-1", ExpiresAt: time.Now().Add(-time.Minute)})
	t.Setenv("HATCHBOX_API_TOKEN", "")
	s := &Source{OAuth: &OAuth{Host: server.URL, HTTP: server.Client()}, Store: store}

	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := s.Token(context.Background()); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if n := server.refreshes.Load(); n != 1 {
		t.Errorf("refreshed %d times, want 1", n)
	}
}

func TestPastedRefusesAnExpiredSignIn(t *testing.T) {
	_, p := (&OAuth{Host: "https://hatchbox.io"}).Start()
	address := p.RedirectURI + "?" + url.Values{"code": {"good-code"}, "state": {p.State}}.Encode()
	if _, err := p.Pasted(address); err != nil {
		t.Fatalf("fresh: %v", err)
	}
	p.ExpiresAt = time.Now().Add(-time.Second)
	if _, err := p.Pasted(address); err == nil || !strings.Contains(err.Error(), "expired") {
		t.Errorf("expired: %v", err)
	}
}

func TestFinishExplainsAUsedCode(t *testing.T) {
	server := newFakeServer(t)
	o := &OAuth{Host: server.URL, HTTP: server.Client()}
	_, p := o.Start()
	q, err := p.Pasted(p.RedirectURI + "?" + url.Values{"code": {"used-code"}, "state": {p.State}, "iss": {server.URL}}.Encode())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := o.Finish(context.Background(), p, q); err == nil || !strings.Contains(err.Error(), "already used") {
		t.Errorf("err = %v", err)
	}
}
