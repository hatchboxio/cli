package cmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/hatchboxio/cli/internal/api"
	"github.com/hatchboxio/cli/internal/config"
)

// followEvery is how often a followed log is fetched again.
var followEvery = 2 * time.Second

func newDeploy(g *globals) *cobra.Command {
	var sha string
	var detach bool
	cmd := &cobra.Command{
		Use:   "deploy [-a app] [-e environment] [--sha sha]",
		Short: "Deploy the app's branch, or a commit, and follow the deploy",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			s, app, err := sessionApp(cmd, g)
			if err != nil {
				return err
			}
			params := map[string]string{}
			if sha != "" {
				params["sha"] = sha
			}
			return s.startAndFollow(cmd, app, fmt.Sprintf("/api/v1/apps/%d/deploy", app.ID), params, "deploy", detach)
		},
	}
	cmd.Flags().StringVar(&sha, "sha", "", "commit to deploy (default: the head of the app's branch)")
	cmd.Flags().BoolVar(&detach, "detach", false, "return once the deploy is queued")
	return cmd
}

func newRestart(g *globals) *cobra.Command {
	var detach bool
	cmd := &cobra.Command{
		Use:   "restart [-a app] [-e environment] [process]",
		Short: "Restart the app, or one of its processes",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			s, app, err := sessionApp(cmd, g)
			if err != nil {
				return err
			}
			path := fmt.Sprintf("/api/v1/apps/%d/restart", app.ID)
			if len(args) == 1 {
				processes, err := s.client.Processes(cmd.Context(), app.ID)
				if err != nil {
					return err
				}
				process, err := findProcess(app, processes, args[0])
				if err != nil {
					return err
				}
				path = fmt.Sprintf("/api/v1/apps/%d/processes/%d/restart", app.ID, process.ID)
			}
			return s.startAndFollow(cmd, app, path, map[string]string{}, "restart", detach)
		},
	}
	cmd.Flags().BoolVar(&detach, "detach", false, "return once the restart is queued")
	return cmd
}

func newOpen(g *globals) *cobra.Command {
	return &cobra.Command{
		Use:   "open [-a app] [-e environment]",
		Short: "Open the app's page in the Hatchbox dashboard",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			_, app, err := sessionApp(cmd, g)
			if err != nil {
				return err
			}
			// Only a web address reaches the browser opener, never a file path or a flag
			if _, err := config.Origin(app.DashboardURL); err != nil {
				return fmt.Errorf("Hatchbox sent an unexpected dashboard address for %s: %q", app.Name, app.DashboardURL)
			}
			fmt.Fprintln(stdout(cmd), app.DashboardURL)
			return openBrowser(app.DashboardURL)
		},
	}
}

func newStatus(g *globals) *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "status [-a app] [-e environment]",
		Short: "Show the app's latest deploy and where its processes run",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			s, app, err := sessionApp(cmd, g)
			if err != nil {
				return err
			}
			ctx := cmd.Context()
			var deploys []api.Log
			if err := s.client.Get(ctx, fmt.Sprintf("/api/v1/apps/%d/logs?deploys=true&limit=1", app.ID), &deploys); err != nil {
				return err
			}
			processes, err := s.client.Processes(ctx, app.ID)
			if err != nil {
				return err
			}
			cluster, err := s.client.Cluster(ctx, app.ClusterID)
			if err != nil {
				return err
			}
			names := map[int]string{}
			for _, server := range cluster.Servers {
				names[server.ID] = server.Name
			}

			if asJSON {
				type process struct {
					Name    string   `json:"name"`
					Active  bool     `json:"active"`
					Servers []string `json:"servers"`
				}
				out := map[string]any{"schema": 1, "name": app.Name, "environment": app.Environment, "maintenance": app.Maintenance, "latest_deploy": nil}
				if len(deploys) > 0 {
					out["latest_deploy"] = deploys[0]
				}
				list := []process{}
				for _, p := range processes {
					list = append(list, process{p.Name, p.Active, serverNames(p, names)})
				}
				out["processes"] = list
				return json.NewEncoder(stdout(cmd)).Encode(out)
			}

			w := tabwriter.NewWriter(stdout(cmd), 0, 0, 2, ' ', 0)
			fmt.Fprintf(w, "%s (%s)\n", app.Name, app.Environment)
			if len(deploys) > 0 {
				d := deploys[0]
				fmt.Fprintf(w, "  Latest deploy\t%s %s, %s\n", short(d.CommitSHA), d.State, d.CreatedAt.Local().Format(time.DateTime))
			} else {
				fmt.Fprintf(w, "  Latest deploy\tnone\n")
			}
			if app.Maintenance {
				fmt.Fprintf(w, "  Maintenance\ton\n")
			}
			for _, p := range processes {
				where := orNone(serverNames(p, names))
				if !p.Active {
					where = "disabled"
				}
				fmt.Fprintf(w, "  %s\t%s\n", p.Name, where)
			}
			return w.Flush()
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print JSON")
	return cmd
}

func serverNames(p api.Process, names map[int]string) []string {
	list := []string{}
	for _, id := range p.ServerIDs {
		if name, ok := names[id]; ok {
			list = append(list, name)
		}
	}
	return list
}

// sessionApp signs in and finds the app the command is for.
func sessionApp(cmd *cobra.Command, g *globals) (*session, api.App, error) {
	s, err := newSession()
	if err != nil {
		return nil, api.App{}, err
	}
	app, err := s.resolveApp(cmd.Context(), g)
	return s, app, err
}

// startAndFollow starts a deploy or restart, then prints its log as it runs and fails when it
// does, unless detach.
func (s *session) startAndFollow(cmd *cobra.Command, app api.App, path string, params map[string]string, what string, detach bool) error {
	var started struct {
		ID int `json:"id"`
	}
	if err := s.client.Post(cmd.Context(), path, params, &started); err != nil {
		return err
	}
	fmt.Fprintf(stderr(cmd), "Started a %s of %s (%s): %s/logs/%d\n", what, app.Name, app.Environment, app.DashboardURL, started.ID)
	if detach {
		return nil
	}
	log, err := s.follow(cmd.Context(), started.ID, stdout(cmd))
	if err != nil {
		return err
	}
	if log.State != "completed" {
		return fmt.Errorf("the %s %s", what, finished(log.State))
	}
	return nil
}

// follow prints the log's output as it grows, until its script finishes. A deploy runs on
// when a fetch fails, so a few failures in a row (a dropped connection, a 502) are waited out.
func (s *session) follow(ctx context.Context, id int, out io.Writer) (api.Log, error) {
	printed, failures := 0, 0
	for {
		log, err := s.client.Log(ctx, id)
		var apiErr *api.Error
		switch {
		case err != nil && (errors.As(err, &apiErr) && apiErr.Status < 500 || failures == 5):
			return api.Log{}, err
		case err != nil:
			failures++
		default:
			failures = 0
			if len(log.Body) > printed {
				io.WriteString(out, log.Body[printed:])
				printed = len(log.Body)
			}
			if log.Finished() {
				if printed > 0 && !strings.HasSuffix(log.Body, "\n") {
					io.WriteString(out, "\n")
				}
				return log, nil
			}
		}
		select {
		case <-ctx.Done():
			return api.Log{}, ctx.Err()
		case <-time.After(followEvery):
		}
	}
}

// finished says how a log ended, as in "the deploy failed".
func finished(state string) string {
	switch state {
	case "aborted":
		return "was cancelled"
	case "skipped":
		return "was skipped"
	}
	return state
}
