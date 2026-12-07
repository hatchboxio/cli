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
		Use:   "login [address]",
		Short: "Sign in to Hatchbox in your browser",
		Long: `Sign in to Hatchbox in your browser.

When your browser is on another computer, paste the address from Hatchbox's "Return to your
app" page into the terminal. Where you can't paste (a command run by an agent, say), hatchbox
login prints the sign-in page and exits; approve it, then finish with that address in quotes:

  hatchbox login 'http://127.0.0.1:...'

For CI, set HATCHBOX_API_TOKEN, or use --token and paste a personal API token.`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if withToken && len(args) > 0 {
				return usageError{errors.New("--token reads the token from stdin, not an address")}
			}
			s, err := newSession()
			if err != nil {
				return err
			}
			if auth.EnvToken(s.host) != "" {
				fmt.Fprintln(stderr(cmd), "Note: HATCHBOX_API_TOKEN is set, so commands will use it instead of this sign-in.")
			}

			var c auth.Credential
			switch {
			case withToken:
				c, err = readToken(cmd, s.host)
			case len(args) == 1:
				c, err = finishLogin(cmd.Context(), s, args[0])
			case s.oauth.Paste == nil:
				return startLogin(cmd, s)
			default:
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

// startLogin saves a sign-in for a later hatchbox login to finish, for when this one can't
// read the address pasted from the browser.
func startLogin(cmd *cobra.Command, s *session) error {
	authorizeURL, p := s.oauth.Start()
	if err := s.store.Locked(func() error { return s.store.PutPending(s.host, p) }); err != nil {
		return err
	}
	fmt.Fprintf(stdout(cmd), "Open this address in your browser to sign in to %s:\n\n  %s\n\n", s.host, authorizeURL)
	fmt.Fprintf(stdout(cmd), "Then copy the address from the \"Return to your app\" page and run, within %d minutes:\n\n  hatchbox login '<that address>'\n", int(auth.PendingTimeout.Minutes()))
	return nil
}

func finishLogin(ctx context.Context, s *session, address string) (auth.Credential, error) {
	var p auth.Pending
	var code string
	// Checked and taken under the lock, so two runs can't both use the code
	err := s.store.Locked(func() error {
		var ok bool
		var err error
		p, ok, err = s.store.GetPending(s.host)
		if err != nil {
			return err
		}
		if !ok {
			return errors.New("no sign-in is waiting for that address; run hatchbox login first")
		}
		if code, err = s.oauth.Pasted(p, address); err != nil {
			return err
		}
		return s.store.DeletePending(s.host)
	})
	if err != nil {
		return auth.Credential{}, err
	}
	return s.oauth.Finish(ctx, p, code)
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
				if err := s.store.DeletePending(s.host); err != nil {
					return err
				}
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
