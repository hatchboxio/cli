package cmd

import (
	"encoding/json"
	"fmt"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/hatchboxio/cli/internal/ssh"
)

func newInfo(g *globals) *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "info",
		Short: "Show an app's environment, repository and last deploy",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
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
			domains, err := s.client.Domains(cmd.Context(), app.ID)
			if err != nil {
				return err
			}
			servers := ssh.Servers(cluster.Servers, processes)
			// Empty lists stay lists in --json
			domainNames, serverNames, processNames := []string{}, []string{}, []string{}
			for _, p := range processes {
				name := p.Name
				if !p.Active {
					name += " (disabled)"
				}
				processNames = append(processNames, name)
			}
			for _, d := range domains {
				domainNames = append(domainNames, d.Name)
			}
			for _, server := range servers {
				serverNames = append(serverNames, server.Name)
			}

			if asJSON {
				return json.NewEncoder(stdout(cmd)).Encode(map[string]any{
					"schema":          1,
					"id":              app.ID,
					"name":            app.Name,
					"account":         app.Account.Name,
					"environment":     app.Environment,
					"repo_path":       app.RepoPath,
					"branch":          app.Branch,
					"last_deploy_sha": app.LastDeploySHA,
					"last_deploy_at":  app.LastDeployAt,
					"maintenance":     app.Maintenance,
					"cluster":         cluster.Name,
					"strategy":        cluster.DeployStrategy,
					"processes":       processNames,
					"servers":         serverNames,
					"domains":         domainNames,
					"dashboard_url":   app.DashboardURL,
				})
			}

			w := tabwriter.NewWriter(stdout(cmd), 0, 0, 2, ' ', 0)
			fmt.Fprintln(w, app.Name)
			fmt.Fprintf(w, "  Account\t%s\n", app.Account.Name)
			fmt.Fprintf(w, "  Environment\t%s\n", app.Environment)
			fmt.Fprintf(w, "  Repository\t%s (%s)\n", app.RepoPath, app.Branch)
			if app.LastDeployAt != nil {
				fmt.Fprintf(w, "  Deployed\t%s at %s\n", short(app.LastDeploySHA), app.LastDeployAt.Local().Format(time.DateTime))
			} else {
				fmt.Fprintf(w, "  Deployed\tnever\n")
			}
			if app.Maintenance {
				fmt.Fprintf(w, "  Maintenance\ton\n")
			}
			fmt.Fprintf(w, "  Cluster\t%s (%s)\n", cluster.Name, cluster.DeployStrategy)
			fmt.Fprintf(w, "  Processes\t%s\n", orNone(processNames))
			fmt.Fprintf(w, "  Servers\t%s\n", orNone(serverNames))
			fmt.Fprintf(w, "  Domains\t%s\n", orNone(domainNames))
			fmt.Fprintf(w, "  Dashboard\t%s\n", app.DashboardURL)
			return w.Flush()
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print JSON")
	return cmd
}

func short(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}

func orNone(list []string) string {
	if len(list) == 0 {
		return "none"
	}
	return strings.Join(list, ", ")
}
