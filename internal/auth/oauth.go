package auth

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	mathrand "math/rand/v2"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/hatchboxio/cli/internal/version"
)

// ClientID is the "Hatchbox CLI" OAuth application, created with this fixed id on every
// Hatchbox (development and production alike) as a public client with the redirect
// http://127.0.0.1/callback. Loopback redirects match on any port.
const ClientID = "hatchbox-cli"

// Scopes is what the CLI asks for: deploy and restart apps, read clusters, logs and
// accounts, and read the signed-in user for whoami.
const Scopes = "apps:read apps:write clusters:read logs:read accounts:read users:read"

// LoginTimeout is how long `hatchbox login` waits for the browser.
const LoginTimeout = 5 * time.Minute

// PendingTimeout is how long a sign-in started with Start waits for its second step, as long
// as Hatchbox keeps the authorization code.
const PendingTimeout = 10 * time.Minute

// ErrInvalidGrant means the refresh token no longer works (revoked, expired or reused), so
// the user has to sign in again.
var ErrInvalidGrant = errors.New("invalid_grant")

// OAuth signs in to one Hatchbox host with the authorization code flow, PKCE and a
// loopback redirect (RFC 8252).
type OAuth struct {
	Host string
	HTTP *http.Client
	// Open shows the sign-in page, usually in the browser. The URL is printed too, so an
	// error here isn't fatal.
	Open func(url string) error
	// Paste, when set, is read for the callback address pasted by hand (usually stdin, when
	// it's a terminal), for a browser that can't reach this computer's loopback address.
	Paste io.Reader
}

// Login runs the browser sign-in and returns the new credential.
func (o *OAuth) Login(ctx context.Context, out io.Writer) (Credential, error) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return Credential{}, fmt.Errorf("can't listen for the sign-in callback: %w", err)
	}
	defer listener.Close()

	redirectURI := fmt.Sprintf("http://%s/callback", listener.Addr())
	authorizeURL, verifier, state := o.authorize(redirectURI)

	fmt.Fprintf(out, "Opening %s to sign in. If the browser doesn't open, visit:\n\n  %s\n\n", o.Host, authorizeURL)
	if o.Paste != nil {
		fmt.Fprintln(out, "If that browser is on another computer, paste the address from the \"Return to your app\" page here:")
	}
	if o.Open != nil {
		_ = o.Open(authorizeURL)
	}

	ctx, cancel := context.WithTimeout(ctx, LoginTimeout)
	defer cancel()
	code, err := o.waitForCode(ctx, listener, state, out)
	if err != nil {
		return Credential{}, err
	}
	return o.exchange(ctx, code, verifier, redirectURI)
}

// Pending is a sign-in started by Start, waiting for the address the browser was sent to.
type Pending struct {
	Verifier    string    `json:"verifier"`
	State       string    `json:"state"`
	RedirectURI string    `json:"redirect_uri"`
	ExpiresAt   time.Time `json:"expires_at"`
}

// Start begins a sign-in that a later run finishes, for when this one can't wait for the
// browser or read a pasted address. Nothing listens on the redirect: Hatchbox's "Return to
// your app" page shows the address to copy, and the port only has to be unlikely to be in use.
func (o *OAuth) Start() (authorizeURL string, p Pending) {
	p.RedirectURI = fmt.Sprintf("http://127.0.0.1:%d/callback", 49152+mathrand.IntN(16384))
	authorizeURL, p.Verifier, p.State = o.authorize(p.RedirectURI)
	p.ExpiresAt = time.Now().Add(PendingTimeout)
	return authorizeURL, p
}

// Pasted checks the address pasted from the "Return to your app" page and returns its code.
// An error means it can't be this sign-in's code (mistyped, cut short or from another
// sign-in), so the sign-in keeps waiting for the right one.
func (o *OAuth) Pasted(p Pending, address string) (string, error) {
	if time.Now().After(p.ExpiresAt) {
		return "", errors.New("that sign-in expired; run hatchbox login again")
	}
	u, err := url.Parse(strings.TrimSpace(address))
	if err != nil || u.Scheme+"://"+u.Host+u.Path != p.RedirectURI {
		return "", errors.New("that isn't the address from the \"Return to your app\" page for the sign-in hatchbox login started")
	}
	q := u.Query()
	result, ok := o.callback(q, p.State)
	switch {
	case q.Get("state") == "":
		return "", errors.New("that address is cut short; wrap it in single quotes: hatchbox login '<address>'")
	case !ok:
		return "", errors.New("that address is from a different sign-in; use the one from the last hatchbox login")
	}
	return result.code, result.err
}

// Finish trades the code Pasted returned for a credential.
func (o *OAuth) Finish(ctx context.Context, p Pending, code string) (Credential, error) {
	c, err := o.exchange(ctx, code, p.Verifier, p.RedirectURI)
	if errors.Is(err, ErrInvalidGrant) {
		return Credential{}, errors.New("that address expired or was already used; run hatchbox login again")
	}
	return c, err
}

// authorize builds the sign-in page's address, with a new PKCE verifier and state.
func (o *OAuth) authorize(redirectURI string) (authorizeURL, verifier, state string) {
	verifier, state = randomString(32), randomString(16)
	authorizeURL = o.Host + "/oauth/authorize?" + url.Values{
		"response_type":         {"code"},
		"client_id":             {ClientID},
		"redirect_uri":          {redirectURI},
		"scope":                 {Scopes},
		"state":                 {state},
		"code_challenge":        {challenge(verifier)},
		"code_challenge_method": {"S256"},
	}.Encode()
	return authorizeURL, verifier, state
}

func (o *OAuth) exchange(ctx context.Context, code, verifier, redirectURI string) (Credential, error) {
	return o.token(ctx, url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"code_verifier": {verifier},
		"redirect_uri":  {redirectURI},
		"client_id":     {ClientID},
	})
}

type callbackResult struct {
	code string
	err  error
}

// waitForCode waits for the sign-in to come back with the right state: through the loopback
// redirect, or, when the browser is on another computer that can't reach it, as the address
// pasted from Hatchbox's "Return to your app" page. Anything with another state is refused and
// ignored, so a stray request can't end the sign-in or slip in a code.
func (o *OAuth) waitForCode(ctx context.Context, listener net.Listener, state string, out io.Writer) (string, error) {
	results := make(chan callbackResult, 1)
	send := func(result callbackResult) {
		select {
		case results <- result:
		default:
		}
	}

	server := &http.Server{
		ReadHeaderTimeout: 10 * time.Second,
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", "no-store")
			if r.URL.Path != "/callback" {
				http.NotFound(w, r)
				return
			}
			result, ok := o.callback(r.URL.Query(), state)
			switch {
			case !ok:
				http.Error(w, "This sign-in link doesn't match the one hatchbox login started.", http.StatusBadRequest)
				return
			case result.err != nil:
				http.Error(w, result.err.Error(), http.StatusBadRequest)
			default:
				fmt.Fprint(w, "Signed in to Hatchbox. You can close this tab and go back to your terminal.")
			}
			// The browser gets the page before Login returns and shuts the server down
			w.(http.Flusher).Flush()
			send(result)
		}),
	}
	go server.Serve(listener)
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		server.Shutdown(ctx)
	}()

	if o.Paste != nil {
		go func() {
			lines := bufio.NewScanner(o.Paste)
			for lines.Scan() {
				pasted, err := url.Parse(strings.TrimSpace(lines.Text()))
				if err != nil || pasted.Query().Get("state") == "" {
					continue
				}
				result, ok := o.callback(pasted.Query(), state)
				if !ok {
					fmt.Fprintln(out, "That address is from a different sign-in. Paste the one this hatchbox login opened.")
					continue
				}
				send(result)
				return
			}
		}()
	}

	select {
	case result := <-results:
		return result.code, result.err
	case <-ctx.Done():
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return "", errors.New("gave up waiting for the browser; run hatchbox login again")
		}
		return "", ctx.Err()
	}
}

// callback reads the authorization response. ok is false when its state isn't this sign-in's.
func (o *OAuth) callback(q url.Values, state string) (result callbackResult, ok bool) {
	if q.Get("state") != state {
		return result, false
	}
	result.code = q.Get("code")
	switch {
	case q.Get("error") == "access_denied":
		result.err = errors.New("sign-in was cancelled")
	case q.Get("error") != "":
		result.err = fmt.Errorf("sign-in failed: %s", firstNonEmpty(q.Get("error_description"), q.Get("error")))
	case strings.TrimSuffix(q.Get("iss"), "/") != o.Host:
		// RFC 9207: the code must come from the server we started with. Hatchbox always says
		// which server it is, so a response without iss is refused too.
		result.err = fmt.Errorf("sign-in came back from %s instead of %s", firstNonEmpty(q.Get("iss"), "an unknown server"), o.Host)
	case result.code == "":
		result.err = errors.New("sign-in came back without a code")
	}
	return result, true
}

// Refresh trades a refresh token for a new access and refresh token.
func (o *OAuth) Refresh(ctx context.Context, refreshToken string) (Credential, error) {
	return o.token(ctx, url.Values{
		"grant_type":    {"refresh_token"},
		"refresh_token": {refreshToken},
		"client_id":     {ClientID},
	})
}

// Revoke ends the sign-in on the server, so the refresh token stops working everywhere.
func (o *OAuth) Revoke(ctx context.Context, token string) error {
	resp, err := o.post(ctx, "/oauth/revoke", url.Values{"token": {token}, "client_id": {ClientID}})
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("revoking the sign-in failed: %s", resp.Status)
	}
	return nil
}

func (o *OAuth) token(ctx context.Context, form url.Values) (Credential, error) {
	resp, err := o.post(ctx, "/oauth/token", form)
	if err != nil {
		return Credential{}, err
	}
	defer resp.Body.Close()

	var body struct {
		AccessToken      string `json:"access_token"`
		RefreshToken     string `json:"refresh_token"`
		ExpiresIn        int    `json:"expires_in"`
		Scope            string `json:"scope"`
		Error            string `json:"error"`
		ErrorDescription string `json:"error_description"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return Credential{}, fmt.Errorf("unexpected response from %s/oauth/token: %s", o.Host, resp.Status)
	}
	if body.Error == "invalid_grant" {
		return Credential{}, ErrInvalidGrant
	}
	if resp.StatusCode != http.StatusOK || body.AccessToken == "" {
		return Credential{}, fmt.Errorf("sign-in failed: %s", firstNonEmpty(body.ErrorDescription, body.Error, resp.Status))
	}
	return Credential{
		AccessToken:  body.AccessToken,
		RefreshToken: body.RefreshToken,
		ExpiresAt:    time.Now().Add(time.Duration(body.ExpiresIn) * time.Second),
		Scope:        body.Scope,
	}, nil
}

func (o *OAuth) post(ctx context.Context, path string, form url.Values) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, o.Host+path, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", version.UserAgent())
	resp, err := o.HTTP.Do(req)
	if err != nil {
		return nil, fmt.Errorf("can't reach %s: %w", o.Host, err)
	}
	return resp, nil
}

func randomString(bytes int) string {
	b := make([]byte, bytes)
	rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

func challenge(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}
