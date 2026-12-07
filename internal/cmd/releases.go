package cmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/hatchboxio/cli/internal/api"
	"github.com/hatchboxio/cli/internal/apps"
)

func newReleases(g *globals) *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "releases [-a app] [-e environment]",
		Short: "List the releases rollback can go back to, newest first",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			s, app, err := sessionApp(cmd, g)
			if err != nil {
				return err
			}
			releases, err := s.releases(cmd.Context(), app, 20)
			if err != nil {
				return err
			}
			if asJSON {
				return json.NewEncoder(stdout(cmd)).Encode(map[string]any{"schema": 1, "releases": releases})
			}
			w := tabwriter.NewWriter(stdout(cmd), 0, 0, 2, ' ', 0)
			for _, r := range releases {
				live := ""
				if r.CommitSHA != "" && r.CommitSHA == app.LastDeploySHA {
					live = "live"
				}
				fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n", short(r.CommitSHA), r.CreatedAt.Local().Format(time.DateTime), r.Username, live, r.Description)
			}
			return w.Flush()
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print JSON")
	return cmd
}

func newRollback(g *globals) *cobra.Command {
	var detach bool
	cmd := &cobra.Command{
		Use:   "rollback [-a app] [-e environment] [sha]",
		Short: "Deploy an earlier release again, by default the one before the live one",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			s, app, err := sessionApp(cmd, g)
			if err != nil {
				return err
			}
			prefix := ""
			if len(args) == 1 {
				prefix = strings.ToLower(args[0])
				if !shaPrefix.MatchString(prefix) {
					return usageError{fmt.Errorf("%s isn't a commit. Use at least 4 characters of one from hatchbox releases", args[0])}
				}
			}
			releases, err := s.releases(cmd.Context(), app, 100)
			if err != nil {
				return err
			}
			var release *api.Log
			for _, r := range releases {
				switch {
				case r.CommitSHA == "":
				case prefix == "" && r.CommitSHA != app.LastDeploySHA:
					release = &r
				case prefix != "" && strings.HasPrefix(r.CommitSHA, prefix):
					if release != nil && release.CommitSHA != r.CommitSHA {
						return usageError{fmt.Errorf("%s matches more than one release. Use more of the commit", args[0])}
					}
					if release == nil {
						release = &r
					}
				}
				if prefix == "" && release != nil {
					break
				}
			}
			switch {
			case release == nil && prefix == "":
				return fmt.Errorf("%s has no earlier release to go back to", app.Name)
			case release == nil:
				return usageError{fmt.Errorf("%s has no release %s. See hatchbox releases", app.Name, args[0])}
			case release.CommitSHA == app.LastDeploySHA:
				return fmt.Errorf("%s is already on %s", app.Name, short(release.CommitSHA))
			}
			fmt.Fprintf(stderr(cmd), "Rolling %s (%s) back from %s to %s\n", app.Name, app.Environment, short(app.LastDeploySHA), short(release.CommitSHA))
			return s.startAndFollow(cmd, app, fmt.Sprintf("/api/v1/apps/%d/deploy", app.ID), map[string]string{"sha": release.CommitSHA}, "deploy", detach)
		},
	}
	cmd.Flags().BoolVar(&detach, "detach", false, "return once the deploy is queued")
	return cmd
}

func newPromote(g *globals) *cobra.Command {
	var fromApp, toApp string
	var force, detach bool
	cmd := &cobra.Command{
		Use:   "promote <from> <to>",
		Short: "Deploy the commit live in one environment to another, like hatchbox promote staging production",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			s, err := newSession()
			if err != nil {
				return err
			}
			from, err := s.appIn(ctx, g, args[0], fromApp)
			if err != nil {
				return err
			}
			to, err := s.appIn(ctx, g, args[1], toApp)
			if err != nil {
				return err
			}

			if from.ID == to.ID {
				return usageError{fmt.Errorf("%s can't be promoted to itself", from.Name)}
			}
			sha := from.LastDeploySHA
			if sha == "" {
				return fmt.Errorf("%s has no successful deploy to promote", from.Name)
			}
			var deploys []api.Log
			if err := s.client.Get(ctx, fmt.Sprintf("/api/v1/apps/%d/logs?deploys=true&limit=1", from.ID), &deploys); err != nil {
				return err
			}
			if len(deploys) > 0 && deploys[0].State != "completed" {
				return fmt.Errorf("%s's latest deploy is %s, so it isn't running what it last deployed. Promote once it has deployed", from.Name, deploys[0].State)
			}
			if len(deploys) > 0 && deploys[0].CommitSHA != "" && deploys[0].CommitSHA != sha {
				return fmt.Errorf("%s deployed %s just now. Run promote again to promote it", from.Name, short(deploys[0].CommitSHA))
			}
			if !apps.SameRepository(from, to) {
				return fmt.Errorf("%s deploys %s but %s deploys %s", from.Name, from.RepoPath, to.Name, to.RepoPath)
			}
			if to.LastDeploySHA == sha {
				return fmt.Errorf("%s is already on %s", to.Name, short(sha))
			}
			if to.LastDeploySHA != "" && !force {
				switch ancestor(to.LastDeploySHA, sha) {
				case notAncestor:
					return fmt.Errorf("%s is on %s, which has commits %s doesn't have (a hotfix?). Use --force to deploy %s anyway", to.Name, short(to.LastDeploySHA), short(sha), short(sha))
				case unknown:
					fmt.Fprintf(stderr(cmd), "This repository doesn't have both commits, so it can't check that %s isn't going backwards.\n", to.Name)
				}
			}

			fmt.Fprintf(stderr(cmd), "Promoting %s from %s (%s) to %s (%s)\n", short(sha), from.Name, from.Environment, to.Name, to.Environment)
			if to.LastDeploySHA != "" {
				fmt.Fprintf(stderr(cmd), "%s is at %s\n", to.Environment, short(to.LastDeploySHA))
				if link := compareURL(to.RepoURL, to.LastDeploySHA, sha); link != "" {
					fmt.Fprintln(stderr(cmd), link)
				}
			}
			return s.startAndFollow(cmd, to, fmt.Sprintf("/api/v1/apps/%d/deploy", to.ID), map[string]string{"sha": sha}, "deploy", detach)
		},
	}
	cmd.Flags().StringVar(&fromApp, "from-app", "", "app to promote from, when several deploy to that environment")
	cmd.Flags().StringVar(&toApp, "to-app", "", "app to promote to, when several deploy to that environment")
	cmd.Flags().BoolVar(&force, "force", false, "deploy even if the target has commits the source doesn't")
	cmd.Flags().BoolVar(&detach, "detach", false, "return once the deploy is queued")
	return cmd
}

// appIn finds the repository's app in environment, or the named one, which has to be in it.
func (s *session) appIn(ctx context.Context, g *globals, environment, name string) (api.App, error) {
	q := *g
	q.environment, q.app = environment, name
	app, err := s.resolveApp(ctx, &q)
	if err != nil {
		return api.App{}, err
	}
	if !strings.EqualFold(app.Environment, environment) {
		return api.App{}, usageError{fmt.Errorf("%s deploys to %s, not %s", app.Name, app.Environment, environment)}
	}
	full, err := s.client.App(ctx, app.ID)
	full.Account = app.Account
	return full, err
}

func (s *session) releases(ctx context.Context, app api.App, limit int) ([]api.Log, error) {
	var releases []api.Log
	return releases, s.client.Get(ctx, fmt.Sprintf("/api/v1/apps/%d/logs?releases=true&limit=%d", app.ID, limit), &releases)
}

var (
	shaPrefix = regexp.MustCompile(`^[0-9a-f]{4,64}$`)
	fullSHA   = regexp.MustCompile(`^[0-9a-f]{7,64}$`)
)

type ancestry int

const (
	isAncestor ancestry = iota
	notAncestor
	unknown
)

// ancestor reports whether old is an ancestor of new in the repository in this directory,
// using only the commits it already has: no fetching, no prompts.
func ancestor(old, new string) ancestry {
	git := func(args ...string) *exec.Cmd {
		cmd := exec.Command("git", args...)
		cmd.Env = append(os.Environ(), "GIT_NO_LAZY_FETCH=1", "GIT_TERMINAL_PROMPT=0")
		return cmd
	}
	for _, sha := range []string{old, new} {
		if !fullSHA.MatchString(sha) || git("cat-file", "-e", sha+"^{commit}").Run() != nil {
			return unknown
		}
	}
	err := git("merge-base", "--is-ancestor", old, new).Run()
	var exit *exec.ExitError
	switch {
	case err == nil:
		return isAncestor
	case errors.As(err, &exit) && exit.ExitCode() == 1:
		// A shallow clone can be missing the commits in between
		if out, _ := git("rev-parse", "--is-shallow-repository").Output(); strings.TrimSpace(string(out)) == "true" {
			return unknown
		}
		return notAncestor
	}
	return unknown
}

// compareURL links to the commits between old and new on the repository's git host, for the
// hosts Hatchbox connects to.
func compareURL(repoURL, old, new string) string {
	u, err := url.Parse(repoURL)
	if err != nil || u.Scheme != "https" || u.User != nil || !fullSHA.MatchString(old) || !fullSHA.MatchString(new) {
		return ""
	}
	host := strings.ToLower(u.Host)
	repo := "https://" + host + strings.TrimSuffix(strings.TrimRight(u.EscapedPath(), "/"), ".git")
	switch host {
	case "github.com":
		return repo + "/compare/" + old + "..." + new
	case "gitlab.com":
		return repo + "/-/compare/" + old + "..." + new
	case "bitbucket.org":
		return repo + "/branches/compare/" + new + "%0D" + old
	}
	return ""
}
