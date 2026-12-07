package cmd

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// Without a terminal to paste into, login prints the sign-in page and exits, and a second
// login finishes with the address the browser was sent to.
func TestLoginInTwoSteps(t *testing.T) {
	var challenge string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/oauth/token":
			r.ParseForm()
			sum := sha256.Sum256([]byte(r.Form.Get("code_verifier")))
			if base64.RawURLEncoding.EncodeToString(sum[:]) != challenge || r.Form.Get("code") != "good-code" {
				w.WriteHeader(http.StatusBadRequest)
				json.NewEncoder(w).Encode(map[string]string{"error": "invalid_grant"})
				return
			}
			json.NewEncoder(w).Encode(map[string]any{"access_token": "access-1", "refresh_token": "refresh-1", "expires_in": 3600, "scope": "apps:read apps:write"})
		case "/api/v1/me":
			json.NewEncoder(w).Encode(map[string]any{"id": 1, "name": "Ada"})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	dir := t.TempDir()
	t.Setenv("HATCHBOX_URL", server.URL)
	t.Setenv("HATCHBOX_API_TOKEN", "")
	t.Setenv("XDG_CONFIG_HOME", dir)
	pendingFile := filepath.Join(dir, "hatchbox", "pending-login.json")

	var out strings.Builder
	if code := run([]string{"login"}, &out, io.Discard); code != 0 {
		t.Fatalf("start: exit %d", code)
	}
	authorize, err := url.Parse(regexp.MustCompile(`http\S+/oauth/authorize\S+`).FindString(out.String()))
	if err != nil || !strings.Contains(out.String(), "hatchbox login '<that address>'") {
		t.Fatalf("start printed %q", out.String())
	}
	q := authorize.Query()
	challenge = q.Get("code_challenge")
	callback := q.Get("redirect_uri") + "?" + url.Values{"code": {"good-code"}, "state": {q.Get("state")}, "iss": {server.URL}}.Encode()

	refused := map[string]string{
		"cut short by the shell's &": q.Get("redirect_uri") + "?code=good-code",
		"another sign-in":            q.Get("redirect_uri") + "?code=good-code&state=other",
		"another redirect":           "http://127.0.0.1:1/callback?" + url.Values{"code": {"good-code"}, "state": {q.Get("state")}, "iss": {server.URL}}.Encode(),
		"without its iss":            q.Get("redirect_uri") + "?" + url.Values{"code": {"good-code"}, "state": {q.Get("state")}}.Encode(),
	}
	for name, address := range refused {
		var errOut strings.Builder
		if code := run([]string{"login", address}, io.Discard, &errOut); code != 1 {
			t.Errorf("%s: exit %d", name, code)
		}
		if name == "cut short by the shell's &" && !strings.Contains(errOut.String(), "single quotes") {
			t.Errorf("didn't suggest quoting: %q", errOut.String())
		}
	}

	out.Reset()
	if code := run([]string{"login", callback}, &out, io.Discard); code != 0 || !strings.Contains(out.String(), "Signed in to "+server.URL+" as Ada.") {
		t.Fatalf("finish: exit %d, %q", code, out.String())
	}
	creds, _ := os.ReadFile(filepath.Join(dir, "hatchbox", "credentials.json"))
	pending, _ := os.ReadFile(pendingFile)
	if !strings.Contains(string(creds), "refresh-1") || strings.Contains(string(pending), "verifier") {
		t.Errorf("credentials %s, pending %s", creds, pending)
	}

	var errOut strings.Builder
	if code := run([]string{"login", callback}, io.Discard, &errOut); code != 1 || !strings.Contains(errOut.String(), "run hatchbox login first") {
		t.Errorf("second use: exit %d, %q", code, errOut.String())
	}
}
