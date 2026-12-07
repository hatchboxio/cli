package cmd

import (
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/hatchboxio/cli/internal/api"
	"github.com/hatchboxio/cli/internal/picker"
	"github.com/hatchboxio/cli/internal/ssh"
)

// exitCode ends the CLI with a remote command's exit code, without printing anything more.
type exitCode int

func (e exitCode) Error() string { return "" }

// newRemote is a command that runs `hatchbox <name>` on one of the app's servers. Its own flags
// come first; everything from the first other argument (or after --) goes to the app
// untouched, so `hatchbox console --sandbox` and `hatchbox run -- ls -la` work.
func newRemote(g *globals, name, args, short string, needsArgs bool) *cobra.Command {
	cmd := &cobra.Command{
		Use:                name + " [-a app] [-e environment] [--server name] " + args,
		Short:              short,
		DisableFlagParsing: true,
		RunE: func(cmd *cobra.Command, raw []string) error {
			var server string
			rest, help, err := parseFront(raw, g, &server)
			if err != nil {
				return err
			}
			if help {
				return cmd.Help()
			}
			if needsArgs && len(rest) == 0 {
				return usageError{fmt.Errorf("hatchbox %s needs a command to run, like hatchbox %s -- bin/rake about", name, name)}
			}
			return connect(cmd, g, server, name, rest)
		},
	}
	// Only for help: parseFront reads it
	cmd.Flags().String("server", "", "server to connect to (default: a worker or cron server)")
	return cmd
}

func newShell(g *globals) *cobra.Command {
	var server string
	cmd := &cobra.Command{
		Use:   "shell [-a app] [-e environment] [--server name]",
		Short: "Open a shell where the app runs, with its environment",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return connect(cmd, g, server, "shell", nil)
		},
	}
	cmd.Flags().StringVar(&server, "server", "", "server to connect to (default: a worker or cron server)")
	return cmd
}

func newSSH(g *globals) *cobra.Command {
	var server string
	cmd := &cobra.Command{
		Use:   "ssh [-a app] [-e environment] [--server name]",
		Short: "SSH to one of the app's servers as deploy",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return connect(cmd, g, server, "", nil)
		},
	}
	cmd.Flags().StringVar(&server, "server", "", "server to connect to (default: a worker or cron server)")
	return cmd
}

// connect runs `hatchbox <command> -a <app> -- <args>` on one of the app's servers over the
// user's own ssh, or logs in when command is empty, and exits with its exit code.
func connect(cmd *cobra.Command, g *globals, serverName, command string, args []string) error {
	s, app, err := sessionApp(cmd, g)
	if err != nil {
		return err
	}
	cluster, servers, err := s.servers(cmd, app, nil)
	if err != nil {
		return err
	}
	server, err := ssh.Choose(servers, serverName)
	if err != nil {
		return usageError{err}
	}
	target, err := ssh.NewTarget(cluster, server)
	if err != nil {
		return err
	}
	var remote []string
	if command != "" {
		// The server finds the app by name, so -e and the repository never reach it. The --
		// keeps the app's arguments from being read as the server command's own flags.
		remote = []string{"hatchbox", command, "-a", app.Name}
		if len(args) > 0 {
			remote = append(append(remote, "--"), args...)
		}
	}

	fmt.Fprintf(stderr(cmd), "→ %s (%s) on %s\n", app.Name, app.Environment, server.Name)
	code, err := ssh.Run(ssh.Args(target, ssh.Options{TTY: picker.Interactive()}, remote))
	if err != nil {
		return err
	}
	return s.sshFailed(cmd, app, server, code)
}

// servers are the app's cluster and the active servers that run processes (all of them
// when processes is nil).
func (s *session) servers(cmd *cobra.Command, app api.App, processes []api.Process) (api.Cluster, []api.Server, error) {
	cluster, err := s.client.Cluster(cmd.Context(), app.ClusterID)
	if err != nil {
		return api.Cluster{}, nil, err
	}
	if processes == nil {
		if processes, err = s.client.Processes(cmd.Context(), app.ID); err != nil {
			return api.Cluster{}, nil, err
		}
	}
	servers := ssh.Servers(cluster.Servers, processes)
	if len(servers) == 0 {
		return api.Cluster{}, nil, fmt.Errorf("%s doesn't run on any active server yet", app.Name)
	}
	return cluster, servers, nil
}

// sshFailed explains the exit codes that mean ssh or the server's tools are the problem,
// and passes the code on.
func (s *session) sshFailed(cmd *cobra.Command, app api.App, server api.Server, code int) error {
	switch code {
	case 0:
		return nil
	case 255:
		fmt.Fprintf(stderr(cmd), "Couldn't connect to %s. Is your SSH key on %s? Hatchbox puts the account's SSH keys on every server: %s/ssh_keys\n", server.Name, app.Account.Name, s.dashboard(app))
	case 127:
		fmt.Fprintf(stderr(cmd), "%s doesn't have the hatchbox command yet. Redeploy %s to update the server tools.\n", server.Name, app.Name)
	}
	return exitCode(code)
}

// dashboard is the dashboard's origin, from the app's dashboard address.
func (s *session) dashboard(app api.App) string {
	if u, err := url.Parse(app.DashboardURL); err == nil && u.Host != "" {
		return u.Scheme + "://" + u.Host
	}
	return s.host
}

// parseFront reads the CLI's own flags from the front of args and returns the rest as is.
func parseFront(args []string, g *globals, server *string) (rest []string, help bool, err error) {
	values := map[string]*string{
		"-a": &g.app, "--app": &g.app,
		"-e": &g.environment, "--environment": &g.environment,
		"--account": &g.account,
		"--server":  server,
	}
	var noColor bool
	switches := map[string]*bool{"--no-input": &g.noInput, "--no-color": &noColor}
	for i := 0; i < len(args); i++ {
		arg := args[i]
		name, value, hasValue := strings.Cut(arg, "=")
		switch {
		case arg == "--":
			return args[i+1:], false, nil
		case arg == "-h" || arg == "--help":
			return nil, true, nil
		case switches[name] != nil:
			on := true
			if hasValue {
				if on, err = strconv.ParseBool(value); err != nil {
					return nil, false, usageError{fmt.Errorf("invalid value for %s: %s", name, value)}
				}
			}
			*switches[name] = on
		case values[name] != nil && hasValue:
			*values[name] = value
		case values[arg] != nil:
			if i+1 == len(args) {
				return nil, false, usageError{fmt.Errorf("flag needs an argument: %s", arg)}
			}
			i++
			*values[arg] = args[i]
		default:
			return args[i:], false, nil
		}
	}
	return nil, false, nil
}
