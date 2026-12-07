package cmd

import (
	"encoding/json"
	"io"
	"net/http"
	"os/exec"
	"strings"
	"testing"
)

func jsonHandler(body any) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) { json.NewEncoder(w).Encode(body) }
}

// gitRepo makes a repository with two commits in a new directory, changes to it, and returns
// the older and newer commit.
func gitRepo(t *testing.T) (older, newer string) {
	t.Helper()
	t.Chdir(t.TempDir())
	git := func(args ...string) string {
		out, err := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@example.com"}, args...)...).Output()
		if err != nil {
			t.Fatalf("git %v: %v", args, err)
		}
		return strings.TrimSpace(string(out))
	}
	git("init", "-q")
	git("commit", "-q", "--allow-empty", "-m", "one")
	older = git("rev-parse", "HEAD")
	git("commit", "-q", "--allow-empty", "-m", "two")
	return older, git("rev-parse", "HEAD")
}

// promoteFake serves a staging and a production app of one repository, at the given commits,
// and records the sha production is deployed with.
func promoteFake(t *testing.T, stagingSHA, productionSHA string, deployed *string) {
	staging := map[string]any{"id": 11, "name": "shop-staging", "cluster_id": 5, "environment": "staging", "repo_path": "acme/shop", "last_deploy_sha": stagingSHA}
	production := map[string]any{"id": 10, "name": "shop", "cluster_id": 5, "environment": "production", "repo_path": "acme/shop", "last_deploy_sha": productionSHA,
		"dashboard_url": "https://hatchbox.test/apps/10", "repo_url": "https://github.com/acme/shop"}
	fakeHatchbox(t, fake{handle: map[string]http.HandlerFunc{
		"GET /api/v1/accounts/1/apps": jsonHandler([]any{staging, production}),
		"GET /api/v1/apps/11":         jsonHandler(staging),
		"GET /api/v1/apps/10":         jsonHandler(production),
		"GET /api/v1/apps/11/logs":    jsonHandler([]any{map[string]any{"id": 5, "state": "completed", "commit_sha": stagingSHA}}),
		"POST /api/v1/apps/10/deploy": func(w http.ResponseWriter, r *http.Request) {
			var params map[string]string
			json.NewDecoder(r.Body).Decode(&params)
			*deployed = params["sha"]
			w.Write([]byte(`{"id": 77}`))
		},
	}})
}

func TestPromoteDeploysTheSourceCommit(t *testing.T) {
	older, newer := gitRepo(t)
	var deployed string
	promoteFake(t, newer, older, &deployed)
	var errOut strings.Builder
	if code := run([]string{"promote", "staging", "production", "--from-app", "shop-staging", "--to-app", "shop", "--detach"}, io.Discard, &errOut); code != 0 {
		t.Fatalf("exit %d: %s", code, errOut.String())
	}
	if deployed != newer {
		t.Errorf("deployed %q, want %q", deployed, newer)
	}
	if !strings.Contains(errOut.String(), "https://github.com/acme/shop/compare/"+older+"..."+newer) {
		t.Errorf("stderr %q", errOut.String())
	}
}

func TestPromoteRefusesToGoBackwardsWithoutForce(t *testing.T) {
	older, newer := gitRepo(t)
	var deployed string
	promoteFake(t, older, newer, &deployed)
	args := []string{"promote", "staging", "production", "--from-app", "shop-staging", "--to-app", "shop", "--detach"}
	var errOut strings.Builder
	if code := run(args, io.Discard, &errOut); code != 1 || deployed != "" || !strings.Contains(errOut.String(), "Use --force") {
		t.Fatalf("exit %d, deployed %q: %s", code, deployed, errOut.String())
	}
	if code := run(append(args, "--force"), io.Discard, io.Discard); code != 0 || deployed != older {
		t.Errorf("--force: exit %d, deployed %q", code, deployed)
	}
}

func TestRollbackGoesBackOneRelease(t *testing.T) {
	var deployed string
	app := map[string]any{"id": 10, "name": "shop", "cluster_id": 5, "environment": "production", "repo_path": "acme/shop", "last_deploy_sha": "ccc333"}
	fakeHatchbox(t, fake{handle: map[string]http.HandlerFunc{
		"GET /api/v1/accounts/1/apps": jsonHandler([]any{app}),
		"GET /api/v1/apps/10/logs": func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Query().Get("releases") != "true" {
				t.Errorf("query %q", r.URL.RawQuery)
			}
			jsonHandler([]any{map[string]any{"commit_sha": "ccc333"}, map[string]any{"commit_sha": "ccc333"}, map[string]any{"commit_sha": "bbb222"}, map[string]any{"commit_sha": "aaa111"}})(w, r)
		},
		"POST /api/v1/apps/10/deploy": func(w http.ResponseWriter, r *http.Request) {
			var params map[string]string
			json.NewDecoder(r.Body).Decode(&params)
			deployed = params["sha"]
			w.Write([]byte(`{"id": 77}`))
		},
	}})
	if code := run([]string{"rollback", "-a", "shop", "--detach"}, io.Discard, io.Discard); code != 0 || deployed != "bbb222" {
		t.Errorf("exit %d, deployed %q", code, deployed)
	}
	if code := run([]string{"rollback", "-a", "shop", "--detach", "aaa"}, io.Discard, io.Discard); code != 0 || deployed != "aaa111" {
		t.Errorf("rollback aaa: exit %d, deployed %q", code, deployed)
	}
	if code := run([]string{"rollback", "-a", "shop", "zzz"}, io.Discard, io.Discard); code != 2 {
		t.Errorf("unknown release: exit %d", code)
	}
}

func TestCompareURL(t *testing.T) {
	cases := map[string]string{
		"https://github.com/acme/shop":    "https://github.com/acme/shop/compare/a...b",
		"https://gitlab.com/acme/shop":    "https://gitlab.com/acme/shop/-/compare/a...b",
		"https://bitbucket.org/acme/shop": "https://bitbucket.org/acme/shop/branches/compare/b%0Da",
		"":                                "",
		"https://git.example.com/acme":    "",
	}
	for repo, want := range cases {
		if got := compareURL(repo, "a", "b"); got != want {
			t.Errorf("compareURL(%q) = %q, want %q", repo, got, want)
		}
	}
}
