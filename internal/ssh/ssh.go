// Package ssh runs the system ssh to an app's servers, as the deploy user.
//
// Everything about where to connect comes from the API, and anyone in the account can edit a
// cluster's jump host. So every value is checked before it becomes an ssh argument, and none
// can start with a dash: a jump host of "-oProxyCommand=…" must never run a command on this
// computer.
package ssh

import (
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/hatchboxio/cli/internal/api"
)

// User is who the CLI connects as: the user apps run as, which has the account's SSH keys.
const User = "deploy"

var (
	hostname = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9.-]*[A-Za-z0-9])?$`)
	username = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_.-]*$`)
)

// Target is one server to connect to, and the jump server in front of it, if any.
type Target struct {
	Server api.Server
	Host   string // the address to connect to
	Port   int
	Jump   string // user@host:port for -J, or empty
}

// NewTarget works out how to reach server: through the cluster's jump server by its private
// address when there is one, as Hatchbox itself does, otherwise at its public address.
func NewTarget(cluster api.Cluster, server api.Server) (Target, error) {
	t := Target{Server: server, Host: server.PublicIP, Port: server.SSHPort}
	if t.Host == "" {
		t.Host = server.PublicIPv6
	}
	if cluster.JumpHost != "" {
		jump, err := jumpSpec(cluster)
		if err != nil {
			return Target{}, err
		}
		t.Jump = jump
		if ip := net.ParseIP(server.PrivateIP); ip != nil && ip.IsPrivate() {
			t.Host = server.PrivateIP
		}
	}
	if net.ParseIP(t.Host) == nil {
		return Target{}, fmt.Errorf("%s has no address to connect to", server.Name)
	}
	if t.Port == 0 {
		t.Port = 22
	}
	if t.Port < 1 || t.Port > 65535 {
		return Target{}, fmt.Errorf("%s has an invalid SSH port: %d", server.Name, t.Port)
	}
	return t, nil
}

func jumpSpec(cluster api.Cluster) (string, error) {
	host := cluster.JumpHost
	switch ip := net.ParseIP(strings.Trim(host, "[]")); {
	case ip != nil && ip.To4() == nil:
		host = "[" + ip.String() + "]"
	case ip != nil:
		host = ip.String()
	case !hostname.MatchString(host):
		return "", fmt.Errorf("the jump server of %s isn't a valid hostname: %q", cluster.Name, cluster.JumpHost)
	}
	if cluster.JumpUser != "" && !username.MatchString(cluster.JumpUser) {
		return "", fmt.Errorf("the jump server user of %s isn't a valid username: %q", cluster.Name, cluster.JumpUser)
	}
	port := cluster.JumpPort
	if port == 0 {
		port = 22
	}
	if port < 1 || port > 65535 {
		return "", fmt.Errorf("the jump server of %s has an invalid port: %d", cluster.Name, port)
	}
	spec := host + ":" + strconv.Itoa(port)
	if cluster.JumpUser != "" {
		spec = cluster.JumpUser + "@" + spec
	}
	return spec, nil
}

// Options change how ssh runs.
type Options struct {
	TTY   bool // -t, else -T
	Batch bool // never prompt (host keys, passphrases)
}

// Args are the arguments for the system ssh: the target, then the remote command, whose words
// are each quoted for the server's shell.
func Args(t Target, opts Options, remote []string) []string {
	args := []string{"-p", strconv.Itoa(t.Port)}
	if t.Jump != "" {
		args = append(args, "-J", t.Jump)
	}
	if len(remote) > 0 {
		if opts.TTY {
			args = append(args, "-t")
		} else {
			args = append(args, "-T")
		}
	}
	if opts.Batch {
		args = append(args, "-o", "BatchMode=yes")
	}
	args = append(args, "--", User+"@"+t.Host)
	if len(remote) > 0 {
		args = append(args, Command(remote))
	}
	return args
}

// Command joins words into one shell command line that the server's shell splits back into
// exactly those words.
func Command(words []string) string {
	quoted := make([]string, len(words))
	for i, w := range words {
		quoted[i] = "'" + strings.ReplaceAll(w, "'", `'\''`) + "'"
	}
	return strings.Join(quoted, " ")
}

// Run runs the system ssh with args, connected to this terminal, and returns its exit code.
// Ctrl-C reaches ssh, which ends the remote command; the CLI only waits for it. (Caught
// rather than ignored: ssh would inherit an ignored signal and never stop.)
func Run(args []string) (int, error) {
	cmd := exec.Command("ssh", args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	interrupts := make(chan os.Signal, 1)
	signal.Notify(interrupts, os.Interrupt)
	defer signal.Stop(interrupts)
	return ExitCode(cmd.Run())
}

// ExitCode is how an ssh run ended: its exit code, 130 when a signal like Ctrl-C ended it,
// or an error when it didn't run at all.
func ExitCode(err error) (int, error) {
	var exit *exec.ExitError
	switch {
	case err == nil:
		return 0, nil
	case errors.As(err, &exit) && exit.ExitCode() == -1:
		return 130, nil
	case errors.As(err, &exit):
		return exit.ExitCode(), nil
	case errors.Is(err, exec.ErrNotFound):
		return 0, errors.New("ssh isn't installed or isn't on your PATH")
	}
	return 0, err
}

// Servers are the active servers the app runs on: the ones its processes run on. Ones with
// the worker or cron role come first, which keeps consoles off web servers.
func Servers(cluster []api.Server, processes []api.Process) []api.Server {
	var ids []int
	for _, p := range processes {
		ids = append(ids, p.ServerIDs...)
	}
	var servers []api.Server
	for _, s := range cluster {
		if s.State == "active" && slices.Contains(ids, s.ID) {
			servers = append(servers, s)
		}
	}
	sort.SliceStable(servers, func(i, j int) bool {
		bi, bj := background(servers[i]), background(servers[j])
		if bi != bj {
			return bi
		}
		return servers[i].Name < servers[j].Name
	})
	return servers
}

func background(s api.Server) bool {
	return slices.Contains(s.Roles, "worker") || slices.Contains(s.Roles, "cron")
}

// Choose picks the server named name among servers, or the first when name is empty.
func Choose(servers []api.Server, name string) (api.Server, error) {
	if name == "" {
		return servers[0], nil
	}
	var names []string
	for _, s := range servers {
		if strings.EqualFold(s.Name, name) {
			return s, nil
		}
		names = append(names, s.Name)
	}
	return api.Server{}, fmt.Errorf("No server named %s runs this app. Use one of: %s", name, strings.Join(names, ", "))
}
