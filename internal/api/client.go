// Package api calls Hatchbox's /api/v1 as the signed-in user.
package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/hatchboxio/cli/internal/version"
)

// Tokens gives the client an access token for its host.
type Tokens interface {
	Token(ctx context.Context) (string, error)
}

// Client talks to one Hatchbox host. Tokens are only ever sent to that host.
type Client struct {
	Host   string
	Tokens Tokens
	HTTP   *http.Client
}

// Error is an API response that wasn't a success, with Hatchbox's error message.
type Error struct {
	Status  int
	Message string
}

func (e *Error) Error() string { return e.Message }

// Get fetches path (like /api/v1/me) and decodes the JSON response into out.
func (c *Client) Get(ctx context.Context, path string, out any) error {
	return c.do(ctx, http.MethodGet, path, nil, out)
}

// Post sends params as JSON to path and decodes the JSON response into out.
func (c *Client) Post(ctx context.Context, path string, params, out any) error {
	body, err := json.Marshal(params)
	if err != nil {
		return err
	}
	return c.do(ctx, http.MethodPost, path, bytes.NewReader(body), out)
}

func (c *Client) do(ctx context.Context, method, path string, body io.Reader, out any) error {
	token, err := c.Tokens.Token(ctx)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, method, c.Host+path, body)
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", version.UserAgent())

	resp, err := c.HTTP.Do(req)
	if err != nil {
		return fmt.Errorf("can't reach %s: %w", c.Host, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 300 {
		var body struct {
			Error string `json:"error"`
		}
		json.NewDecoder(resp.Body).Decode(&body)
		message := body.Error
		switch {
		case resp.StatusCode == http.StatusUnauthorized:
			message = "Hatchbox didn't accept your sign-in; run hatchbox login"
		case resp.StatusCode == http.StatusForbidden && message == "":
			message = "your Hatchbox sign-in isn't allowed to do that"
		case message == "":
			message = fmt.Sprintf("%s returned %s for %s", c.Host, resp.Status, path)
		}
		return &Error{Status: resp.StatusCode, Message: message}
	}
	if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
		return fmt.Errorf("unexpected response from %s%s: %w", c.Host, path, err)
	}
	return nil
}

// DefaultHTTP is the HTTP client commands use. It never follows redirects, so a token or a
// refresh token is only ever sent to the host itself, never to wherever a redirect points.
var DefaultHTTP = &http.Client{
	Timeout:       30 * time.Second,
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}
