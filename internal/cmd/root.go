// Package cmd defines the hatchbox commands.
package cmd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/hatchboxio/cli/internal/api"
	"github.com/hatchboxio/cli/internal/apps"
	"github.com/hatchboxio/cli/internal/auth"
	"github.com/hatchboxio/cli/internal/config"
	"github.com/hatchboxio/cli/internal/picker"
	"github.com/hatchboxio/cli/internal/version"
)

// usageError is a mistake in how the command was run. It exits 2, like the server's command.
type usageError struct{ error }

// flags shared by every command
type globals struct {
	app, environment, account string
	noInput                   bool
}

// Execute runs the CLI and returns the process exit code.
func Execute() int {
	return run(os.Args[1:], os.Stdout, os.Stderr)
}

func run(args []string, out, errOut io.Writer) int {
	root := newRoot()
	root.SetArgs(args)
	root.SetOut(out)
	root.SetErr(errOut)
	err := root.Execute()
	if err == nil {
		return 0
	}
	var remote exitCode
	if errors.As(err, &remote) {
		return int(remote)
	}
	fmt.Fprintln(errOut, err)
	var lookup *apps.Error
	var usage usageError
	if errors.As(err, &lookup) || errors.As(err, &usage) {
		return 2
	}
	return 1
}

func newRoot() *cobra.Command {
	g := &globals{}
	root := &cobra.Command{
		Use:           "hatchbox",
		Short:         "Deploy and manage your Hatchbox apps from the terminal",
		Version:       version.Version,
		SilenceUsage:  true,
		SilenceErrors: true,
		// With Args set, an unknown command reaches the root instead of cobra's own message
		Args: func(_ *cobra.Command, args []string) error {
			if len(args) > 0 {
				return usageError{fmt.Errorf("Unknown command: %s. See hatchbox help", args[0])}
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, _ []string) error { return cmd.Help() },
	}
	root.PersistentFlags().StringVarP(&g.app, "app", "a", os.Getenv("HATCHBOX_APP"), "app name or id (default: the app this repository deploys to)")
	root.PersistentFlags().StringVarP(&g.environment, "environment", "e", os.Getenv("HATCHBOX_ENV"), "environment of the app, like staging or production")
	root.PersistentFlags().StringVar(&g.account, "account", "", "account name or id, when an app name is in several")
	root.PersistentFlags().BoolVar(&g.noInput, "no-input", false, "never ask; fail instead")
	// The output has no colour yet; accepted so commands written for the server's hatchbox work
	root.PersistentFlags().Bool("no-color", false, "plain output")
	root.SetFlagErrorFunc(func(_ *cobra.Command, err error) error { return usageError{err} })

	root.AddCommand(newLogin(), newLogout(), newWhoami(), newInfo(g),
		newRemote(g, "console", "[args…]", "Open a Rails console on one of the app's servers", false),
		newRemote(g, "rails", "args…", "Run bin/rails with the app's environment, like hatchbox rails db:migrate:status", false),
		newRemote(g, "run", "[--] command [args…]", "Run a command once with the app's environment", true),
		newShell(g), newSSH(g), newLogs(g), newDeploy(g), newRestart(g), newStatus(g), newOpen(g),
		newReleases(g), newRollback(g), newPromote(g))
	for _, sub := range root.Commands() {
		if sub.Args != nil {
			sub.Args = usageArgs(sub.Args)
		}
	}
	return root
}

// usageArgs makes argument errors exit 2, like flag errors.
func usageArgs(check cobra.PositionalArgs) cobra.PositionalArgs {
	return func(cmd *cobra.Command, args []string) error {
		if err := check(cmd, args); err != nil {
			return usageError{err}
		}
		return nil
	}
}

// session is what a command needs to talk to Hatchbox.
type session struct {
	host   string
	store  *auth.Store
	oauth  *auth.OAuth
	client *api.Client
}

func newSession() (*session, error) {
	host, err := config.Host()
	if err != nil {
		return nil, usageError{err}
	}
	dir, err := config.Dir()
	if err != nil {
		return nil, err
	}
	store := auth.NewStore(dir)
	oauth := &auth.OAuth{Host: host, HTTP: api.DefaultHTTP, Open: openBrowser}
	if term.IsTerminal(int(os.Stdin.Fd())) {
		oauth.Paste = os.Stdin
	}
	return &session{
		host:   host,
		store:  store,
		oauth:  oauth,
		client: &api.Client{Host: host, HTTP: api.DefaultHTTP, Tokens: &auth.Source{OAuth: oauth, Store: store}},
	}, nil
}

// resolveApp finds the app a command is for, asking when the repository deploys to several
// and the CLI is allowed to ask.
func (s *session) resolveApp(ctx context.Context, g *globals) (api.App, error) {
	all, skipped, err := apps.Load(ctx, s.client)
	if err != nil {
		return api.App{}, err
	}
	q := apps.Query{App: g.app, Environment: g.environment, Account: g.account}
	for _, r := range apps.Remotes() {
		if path, ok := apps.RepoPath(r.URL); ok {
			q.RepoPaths = append(q.RepoPaths, path)
		}
	}
	var pick apps.Picker
	if !g.noInput && picker.Interactive() {
		pick = picker.Pick
	}
	return apps.Resolve(all, skipped, q, pick)
}

func openBrowser(url string) error {
	switch runtime.GOOS {
	case "darwin":
		return exec.Command("open", url).Start()
	case "windows":
		return exec.Command("rundll32", "url.dll,FileProtocolHandler", url).Start()
	default:
		return exec.Command("xdg-open", url).Start()
	}
}

func stdout(cmd *cobra.Command) io.Writer { return cmd.OutOrStdout() }
func stderr(cmd *cobra.Command) io.Writer { return cmd.ErrOrStderr() }
