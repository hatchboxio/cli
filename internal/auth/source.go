package auth

import (
	"context"
	"errors"
	"os"
	"time"

	"github.com/hatchboxio/cli/internal/config"
)

// ErrSignedOut means there's no usable credential for the host.
var ErrSignedOut = errors.New("not signed in; run hatchbox login")

// refreshMargin refreshes a little early, so a token doesn't expire mid-request.
const refreshMargin = time.Minute

// Source hands out a working access token for one host, refreshing it when it's about to
// expire. HATCHBOX_API_TOKEN, when set, is used as is, but only for the default host: it's
// often set for other tools, and a repo's .envrc pointing HATCHBOX_URL elsewhere must not
// collect it.
type Source struct {
	OAuth *OAuth
	Store *Store
	Now   func() time.Time
}

// Token returns the access token to send to Source's host.
func (s *Source) Token(ctx context.Context) (string, error) {
	if token := EnvToken(s.OAuth.Host); token != "" {
		return token, nil
	}

	c, ok, err := s.Store.Get(s.OAuth.Host)
	if err != nil {
		return "", err
	}
	if !ok {
		return "", ErrSignedOut
	}
	if s.fresh(c) {
		return c.AccessToken, nil
	}

	// A rotated refresh token presented again after the server's short reuse window revokes
	// the whole sign-in, so only one process refreshes at a time, and the others pick up
	// what it wrote instead of refreshing with the old token.
	err = s.Store.Locked(func() error {
		c, ok, err = s.Store.Get(s.OAuth.Host)
		if err != nil {
			return err
		}
		if !ok {
			return ErrSignedOut
		}
		if s.fresh(c) {
			return nil
		}

		refreshed, err := s.OAuth.Refresh(ctx, c.RefreshToken)
		if errors.Is(err, ErrInvalidGrant) {
			if err := s.Store.Delete(s.OAuth.Host); err != nil {
				return err
			}
			return errors.New("your Hatchbox sign-in expired or was revoked; run hatchbox login")
		}
		if err != nil {
			return err
		}
		c = refreshed
		return s.Store.Put(s.OAuth.Host, c)
	})
	if err != nil {
		return "", err
	}
	return c.AccessToken, nil
}

// EnvToken is HATCHBOX_API_TOKEN when host is the default Hatchbox, and empty otherwise.
func EnvToken(host string) string {
	if host != config.DefaultHost {
		return ""
	}
	return os.Getenv("HATCHBOX_API_TOKEN")
}

func (s *Source) fresh(c Credential) bool {
	return c.Personal() || s.now().Add(refreshMargin).Before(c.ExpiresAt)
}

func (s *Source) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}
