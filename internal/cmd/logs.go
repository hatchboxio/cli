package cmd

import (
	"bytes"
	"fmt"
	"io"
	"os/exec"
	"slices"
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
			processes, err := s.client.Processes(cmd.Context(), app.ID)
			if err != nil {
				return err
			}
			var chosen []api.Process
			for _, name := range names {
				p, err := findProcess(app, processes, name)
				if err != nil {
					return err
				}
				chosen = append(chosen, p)
			}
			if chosen == nil {
				chosen = processes
			}
			cluster, servers, err := s.servers(cmd, app, chosen)
			if err != nil {
				return err
			}
			if server != "" {
				one, err := ssh.Choose(servers, server)
				if err != nil {
					return usageError{err}
				}
				servers = []api.Server{one}
			}

			// Flags first, then the processes each server runs: one that doesn't run a
			// named process would fail on it
			flags := []string{"-a", app.Name}
			if cmd.Flags().Changed("lines") {
				flags = append(flags, "-n", strconv.Itoa(lines))
			}
			if follow {
				flags = append(flags, "-f")
			}
			for _, f := range [][2]string{{"--since", since}, {"--until", until}, {"--grep", grep}} {
				if f[1] != "" {
					flags = append(flags, f[0], f[1])
				}
			}
			runs := make([]logsRun, len(servers))
			for i, srv := range servers {
				target, err := ssh.NewTarget(cluster, srv)
				if err != nil {
					return err
				}
				remote := append([]string{"hatchbox", "logs"}, flags...)
				for _, p := range chosen {
					if len(names) > 0 && slices.Contains(p.ServerIDs, srv.ID) {
						remote = append(remote, p.Name)
					}
				}
				runs[i] = logsRun{srv, target, remote}
			}

			if len(runs) == 1 {
				// One server: no prefix, and ssh may ask about its host key
				code, err := ssh.Run(ssh.Args(runs[0].target, ssh.Options{}, runs[0].remote))
				if err != nil {
					return err
				}
				return s.sshFailed(cmd, app, runs[0].server, code)
			}
			return s.logsFromEach(cmd, app, runs)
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

type logsRun struct {
	server api.Server
	target ssh.Target
	remote []string
}

// logsFromEach runs the logs command on every server at once, each line prefixed with the
// server's name. ssh never prompts here: prompts from several servers would collide.
func (s *session) logsFromEach(cmd *cobra.Command, app api.App, runs []logsRun) error {
	var mu sync.Mutex
	var wg sync.WaitGroup
	codes := make([]int, len(runs))
	errs := make([]error, len(runs))
	width := 0
	for _, r := range runs {
		width = max(width, len(r.server.Name))
	}
	for i, r := range runs {
		prefix := fmt.Sprintf("%-*s | ", width, r.server.Name)
		out := &prefixed{prefix: prefix, out: stdout(cmd), mu: &mu}
		errOut := &prefixed{prefix: prefix, out: stderr(cmd), mu: &mu}
		run := exec.Command("ssh", ssh.Args(r.target, ssh.Options{Batch: true}, r.remote)...)
		run.Stdout, run.Stderr = out, errOut
		wg.Go(func() {
			codes[i], errs[i] = ssh.ExitCode(run.Run())
			out.flush()
			errOut.flush()
		})
	}
	wg.Wait()

	code := 0
	for i, r := range runs {
		if errs[i] != nil {
			return errs[i]
		}
		if codes[i] == 255 {
			fmt.Fprintf(stderr(cmd), "Couldn't connect to %s without a prompt. Run hatchbox ssh --server %s once first.\n", r.server.Name, r.server.Name)
		} else if codes[i] == 127 {
			s.sshFailed(cmd, app, r.server, 127)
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

func findProcess(app api.App, processes []api.Process, name string) (api.Process, error) {
	var names []string
	for _, p := range processes {
		if strings.EqualFold(p.Name, name) {
			return p, nil
		}
		names = append(names, p.Name)
	}
	return api.Process{}, usageError{fmt.Errorf("%s has no process named %s. Its processes: %s", app.Name, name, strings.Join(names, ", "))}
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
