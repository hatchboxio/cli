package cmd

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/hatchboxio/cli/internal/api"
	"github.com/hatchboxio/cli/internal/auth"
)

func newLogin() *cobra.Command {
	var withToken bool
	cmd := &cobra.Command{
		Use:   "login",
		Short: "Sign in to Hatchbox in your browser",
		Long: `Sign in to Hatchbox in your browser.

Without a browser (an SSH session, CI), use --token and paste a personal API token, or set
HATCHBOX_API_TOKEN instead of signing in.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			s, err := newSession()
			if err != nil {
				return err
			}
			if auth.EnvToken(s.host) != "" {
				fmt.Fprintln(stderr(cmd), "Note: HATCHBOX_API_TOKEN is set, so commands will use it instead of this sign-in.")
			}

			var c auth.Credential
			if withToken {
				c, err = readToken(cmd, s.host)
			} else {
				c, err = s.oauth.Login(cmd.Context(), stderr(cmd))
			}
			if err != nil {
				return err
			}

			// Checked before it's saved, so a mistyped token isn't kept
			check := &api.Client{Host: s.host, HTTP: api.DefaultHTTP, Tokens: staticToken(c.AccessToken)}
			user, err := check.Me(cmd.Context())
			if err != nil {
				return err
			}

			var previous auth.Credential
			err = s.store.Locked(func() error {
				previous, _, _ = s.store.Get(s.host)
				return s.store.Put(s.host, c)
			})
			if err != nil {
				return err
			}
			if !previous.Personal() && previous.RefreshToken != c.RefreshToken {
				_ = s.oauth.Revoke(cmd.Context(), previous.RefreshToken)
			}

			fmt.Fprintf(stdout(cmd), "Signed in to %s as %s.\n", s.host, user.Label())
			if !c.Personal() && !strings.Contains(" "+c.Scope+" ", " apps:write ") {
				fmt.Fprintln(stdout(cmd), "This sign-in is read only, so deploy and restart won't work. Run hatchbox login again and allow full access to change that.")
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&withToken, "token", false, "read a personal API token from stdin instead of opening the browser")
	return cmd
}

func readToken(cmd *cobra.Command, host string) (auth.Credential, error) {
	var token string
	if term.IsTerminal(int(os.Stdin.Fd())) {
		fmt.Fprintf(stderr(cmd), "Paste an API token from %s/api_tokens: ", host)
		b, err := term.ReadPassword(int(os.Stdin.Fd()))
		fmt.Fprintln(stderr(cmd))
		if err != nil {
			return auth.Credential{}, err
		}
		token = string(b)
	} else {
		line, err := bufio.NewReader(os.Stdin).ReadString('\n')
		if err != nil && line == "" {
			return auth.Credential{}, errors.New("no token on stdin")
		}
		token = line
	}
	token = strings.TrimSpace(token)
	if token == "" {
		return auth.Credential{}, usageError{errors.New("no token given")}
	}
	return auth.Credential{AccessToken: token}, nil
}

type staticToken string

func (t staticToken) Token(context.Context) (string, error) { return string(t), nil }

func newLogout() *cobra.Command {
	return &cobra.Command{
		Use:   "logout",
		Short: "Sign out of Hatchbox on this computer",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			s, err := newSession()
			if err != nil {
				return err
			}
			var c auth.Credential
			var ok bool
			err = s.store.Locked(func() error {
				c, ok, err = s.store.Get(s.host)
				if err != nil || !ok {
					return err
				}
				return s.store.Delete(s.host)
			})
			if err != nil {
				return err
			}
			if !ok {
				fmt.Fprintf(stdout(cmd), "Not signed in to %s.\n", s.host)
				return nil
			}
			if c.Personal() {
				fmt.Fprintf(stdout(cmd), "Signed out of %s. The API token still works until you delete it at %s/api_tokens.\n", s.host, s.host)
				return nil
			}
			if err := s.oauth.Revoke(cmd.Context(), c.RefreshToken); err != nil {
				fmt.Fprintf(stderr(cmd), "Signed out here, but couldn't end the sign-in on %s (%v). Revoke \"Hatchbox CLI\" under Authorized applications in your account settings.\n", s.host, err)
				return nil
			}
			fmt.Fprintf(stdout(cmd), "Signed out of %s.\n", s.host)
			return nil
		},
	}
}

func newWhoami() *cobra.Command {
	return &cobra.Command{
		Use:   "whoami",
		Short: "Show who you're signed in as",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			s, err := newSession()
			if err != nil {
				return err
			}
			user, err := s.client.Me(cmd.Context())
			if err != nil {
				return err
			}
			accounts, err := s.client.Accounts(cmd.Context())
			if err != nil {
				return err
			}
			fmt.Fprintf(stdout(cmd), "%s on %s\n", user.Label(), s.host)
			for _, a := range accounts {
				fmt.Fprintf(stdout(cmd), "  %s\n", a.Name)
			}
			return nil
		},
	}
}
