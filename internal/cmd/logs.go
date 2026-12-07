package cmd

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strconv"
	"strings"
	"sync"

	"github.com/spf13/cobra"

	"github.com/hatchboxio/cli/internal/api"
	"github.com/hatchboxio/cli/internal/ssh"
)

func newLogs(g *globals) *cobra.Command {
	var lines int
	var follow bool
	var since, until, grep, server string
	cmd := &cobra.Command{
		Use:   "logs [-a app] [-e environment] [-n lines] [-f] [--since time] [--until time] [--grep pattern] [process…]",
		Short: "Show the app's process logs from every server it runs on",
		RunE: func(cmd *cobra.Command, names []string) error {
			s, app, err := sessionApp(cmd, g)
			if err != nil {
				return err
			}
			cluster, err := s.client.Cluster(cmd.Context(), app.ClusterID)
			if err != nil {
				return err
			}
			processes, err := s.client.Processes(cmd.Context(), app.ID)
			if err != nil {
				return err
			}
			if len(names) > 0 {
				var chosen []api.Process
				for _, name := range names {
					p, err := s.process(cmd.Context(), app, name)
					if err != nil {
						return err
					}
					chosen = append(chosen, p)
				}
				processes = chosen
			}
			servers := ssh.Servers(cluster.Servers, processes)
			if len(servers) == 0 {
				return fmt.Errorf("%s doesn't run on any active server yet", app.Name)
			}
			if server != "" {
				one, err := ssh.Choose(servers, server)
				if err != nil {
					return usageError{err}
				}
				servers = []api.Server{one}
			}

			remote := append([]string{"hatchbox", "logs", "-a", app.Name}, names...)
			if cmd.Flags().Changed("lines") {
				remote = append(remote, "-n", strconv.Itoa(lines))
			}
			if follow {
				remote = append(remote, "-f")
			}
			for _, f := range [][2]string{{"--since", since}, {"--until", until}, {"--grep", grep}} {
				if f[1] != "" {
					remote = append(remote, f[0], f[1])
				}
			}

			if len(servers) == 1 {
				target, err := ssh.NewTarget(cluster, servers[0])
				if err != nil {
					return err
				}
				code, err := ssh.Run(ssh.Args(target, ssh.Options{}, remote))
				if err != nil {
					return err
				}
				if code != 0 {
					return exitCode(code)
				}
				return nil
			}
			return logsFromEach(cmd, cluster, servers, remote)
		},
	}
	cmd.Flags().IntVarP(&lines, "lines", "n", 100, "lines to show from each process")
	cmd.Flags().BoolVarP(&follow, "follow", "f", false, "keep printing new lines")
	cmd.Flags().StringVar(&since, "since", "", `start at this time, like "1 hour ago" or "2026-10-26 14:00"`)
	cmd.Flags().StringVar(&until, "until", "", "stop at this time")
	cmd.Flags().StringVar(&grep, "grep", "", "only lines matching this pattern (case-insensitive)")
	cmd.Flags().StringVar(&server, "server", "", "only this server")
	return cmd
}

// logsFromEach runs the logs command on every server at once, each line prefixed with the
// server's name. ssh never prompts here: prompts from several servers would collide.
func logsFromEach(cmd *cobra.Command, cluster api.Cluster, servers []api.Server, remote []string) error {
	var mu sync.Mutex
	var wg sync.WaitGroup
	codes := make([]int, len(servers))
	errs := make([]error, len(servers))
	width := 0
	for _, s := range servers {
		width = max(width, len(s.Name))
	}
	for i, server := range servers {
		target, err := ssh.NewTarget(cluster, server)
		if err != nil {
			return err
		}
		prefix := fmt.Sprintf("%-*s | ", width, server.Name)
		run := exec.Command("ssh", ssh.Args(target, ssh.Options{Batch: true}, remote)...)
		run.Stdout = &prefixed{prefix: prefix, out: stdout(cmd), mu: &mu}
		run.Stderr = &prefixed{prefix: prefix, out: stderr(cmd), mu: &mu}
		wg.Go(func() {
			err := run.Run()
			var exit *exec.ExitError
			if errors.As(err, &exit) {
				codes[i] = exit.ExitCode()
			} else {
				errs[i] = err
			}
			run.Stdout.(*prefixed).flush()
			run.Stderr.(*prefixed).flush()
		})
	}
	wg.Wait()

	code := 0
	for i, server := range servers {
		if errs[i] != nil {
			return errs[i]
		}
		if codes[i] == 255 {
			fmt.Fprintf(stderr(cmd), "Couldn't connect to %s without a prompt. Run hatchbox ssh --server %s once first.\n", server.Name, server.Name)
		}
		if codes[i] != 0 && code == 0 {
			code = codes[i]
		}
	}
	if code != 0 {
		return exitCode(code)
	}
	return nil
}

// prefixed writes whole lines to out, each starting with prefix, so lines from several
// servers never interleave mid-line.
type prefixed struct {
	prefix string
	out    io.Writer
	mu     *sync.Mutex
	buf    []byte
}

func (p *prefixed) Write(b []byte) (int, error) {
	p.buf = append(p.buf, b...)
	for {
		i := bytes.IndexByte(p.buf, '\n')
		if i < 0 {
			return len(b), nil
		}
		p.writeLine(string(p.buf[:i+1]))
		p.buf = p.buf[i+1:]
	}
}

func (p *prefixed) flush() {
	if len(p.buf) > 0 {
		p.writeLine(string(p.buf) + "\n")
		p.buf = nil
	}
}

func (p *prefixed) writeLine(line string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	io.WriteString(p.out, p.prefix+strings.TrimPrefix(line, "\r"))
}
