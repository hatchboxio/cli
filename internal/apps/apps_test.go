package apps

import (
	"strings"
	"testing"

	"github.com/hatchboxio/cli/internal/api"
)

func TestRepoPath(t *testing.T) {
	cases := map[string]string{
		"git@github.com:acme/shop.git":                 "acme/shop",
		"git@github-work:Acme/Shop.git":                "acme/shop",
		"github.com:acme/shop":                         "acme/shop",
		"https://github.com/acme/shop.git":             "acme/shop",
		"https://user@github.com/acme/shop/":           "acme/shop",
		"ssh://git@github.com:22/acme/shop.git":        "acme/shop",
		"git@gitlab.com:group/subgroup/project.git":    "group/subgroup/project",
		"https://gitlab.example.com/group/sub/project": "group/sub/project",
		"git@bitbucket.org:acme/shop.git":              "acme/shop",
	}
	for remote, want := range cases {
		if got, ok := RepoPath(remote); !ok || got != want {
			t.Errorf("RepoPath(%q) = %q, %v; want %q", remote, got, ok, want)
		}
	}
	for _, remote := range []string{"/srv/git/shop.git", "../shop", "file:///srv/git/acme/shop.git", "https://github.com/", "C:/repos/shop"} {
		if got, ok := RepoPath(remote); ok {
			t.Errorf("RepoPath(%q) = %q; want no match", remote, got)
		}
	}
}

func TestRemotesPutOriginFirst(t *testing.T) {
	remotes := parseRemotes([]byte("remote.upstream.url git@github.com:rails/shop.git\nremote.origin.url git@github.com:acme/shop.git\n"))
	if len(remotes) != 2 || remotes[0].Name != "origin" || remotes[1].Name != "upstream" {
		t.Errorf("remotes = %v", remotes)
	}
}

var (
	acme   = api.Account{ID: 1, Name: "Acme"}
	client = api.Account{ID: 2, Name: "Client Co"}

	shop        = api.App{ID: 10, Name: "shop", Environment: "production", RepoPath: "acme/shop", Account: acme}
	shopStaging = api.App{ID: 11, Name: "shop-staging", Environment: "staging", RepoPath: "acme/shop", Account: acme}
	shopAPI     = api.App{ID: 12, Name: "shop-api", Environment: "production", RepoPath: "acme/shop", Account: acme}
	otherShop   = api.App{ID: 20, Name: "shop", Environment: "production", RepoPath: "client/shop", Account: client}
	blog        = api.App{ID: 30, Name: "blog", Environment: "production", RepoPath: "acme/blog", Account: acme}
)

func resolve(t *testing.T, all []api.App, q Query, pick Picker) (api.App, error) {
	t.Helper()
	return Resolve(all, nil, q, pick)
}

func TestResolveByRepository(t *testing.T) {
	app, err := resolve(t, []api.App{blog, otherShop}, Query{RepoPaths: []string{"client/shop"}}, nil)
	if err != nil || app.ID != otherShop.ID {
		t.Fatalf("got %v, %v", app.Name, err)
	}
}

func TestResolveAppAddedByGitURL(t *testing.T) {
	byURL := api.App{ID: 40, Name: "todo", Environment: "production", RepoPath: "git@github.com:HatchboxIO/todolist.git", Account: acme}
	app, err := resolve(t, []api.App{blog, byURL}, Query{RepoPaths: []string{"hatchboxio/todolist"}}, nil)
	if err != nil || app.ID != byURL.ID {
		t.Fatalf("got %v, %v", app.Name, err)
	}
}

func TestResolveOriginWinsOverOtherRemotes(t *testing.T) {
	app, err := resolve(t, []api.App{blog, otherShop}, Query{RepoPaths: []string{"acme/blog", "client/shop"}}, nil)
	if err != nil || app.ID != blog.ID {
		t.Fatalf("got %v, %v", app.Name, err)
	}
}

func TestResolveEnvironment(t *testing.T) {
	all := []api.App{shop, shopStaging}
	for env, want := range map[string]int{"staging": shopStaging.ID, "production": shop.ID, "prod": shop.ID, "STAG": shopStaging.ID} {
		app, err := resolve(t, all, Query{Environment: env, RepoPaths: []string{"acme/shop"}}, nil)
		if err != nil || app.ID != want {
			t.Errorf("-e %s: got %v, %v", env, app.Name, err)
		}
	}
	_, err := resolve(t, all, Query{Environment: "qa", RepoPaths: []string{"acme/shop"}}, nil)
	if err == nil || !strings.Contains(err.Error(), "It deploys to: production, staging") {
		t.Errorf("-e qa: %v", err)
	}
}

func TestResolveNeverGuessesWithoutAPicker(t *testing.T) {
	_, err := resolve(t, []api.App{shop, shopStaging}, Query{RepoPaths: []string{"acme/shop"}}, nil)
	if err == nil || !strings.Contains(err.Error(), "-e staging") || !strings.Contains(err.Error(), "-e production") {
		t.Fatalf("err = %v", err)
	}
	if _, ok := err.(*Error); !ok {
		t.Errorf("err is %T, want *Error so it exits 2", err)
	}
}

func TestResolvePickerListsProductionLast(t *testing.T) {
	var offered []string
	pick := func(_ string, options []string) (int, error) {
		offered = options
		return 0, nil
	}
	app, err := resolve(t, []api.App{shop, shopAPI, shopStaging}, Query{RepoPaths: []string{"acme/shop"}}, pick)
	if err != nil || app.ID != shopStaging.ID {
		t.Fatalf("got %v, %v", app.Name, err)
	}
	want := []string{"shop-staging (staging)", "shop (production)", "shop-api (production)"}
	if strings.Join(offered, "|") != strings.Join(want, "|") {
		t.Errorf("offered %v, want %v", offered, want)
	}
}

func TestResolveSeveralAppsInOneEnvironment(t *testing.T) {
	_, err := resolve(t, []api.App{shop, shopAPI, shopStaging}, Query{Environment: "production", RepoPaths: []string{"acme/shop"}}, nil)
	if err == nil || !strings.Contains(err.Error(), "-a shop-api") {
		t.Fatalf("err = %v", err)
	}
}

func TestResolveByNameAcrossAccounts(t *testing.T) {
	all := []api.App{shop, otherShop}
	if _, err := resolve(t, all, Query{App: "shop"}, nil); err == nil || !strings.Contains(err.Error(), "-a 20 ") {
		t.Errorf("ambiguous name: %v", err)
	}
	app, err := resolve(t, all, Query{App: "shop", Account: "client co"}, nil)
	if err != nil || app.ID != otherShop.ID {
		t.Errorf("--account: got %v, %v", app.Name, err)
	}
	app, err = resolve(t, all, Query{App: "20"}, nil)
	if err != nil || app.ID != otherShop.ID {
		t.Errorf("by id: got %v, %v", app.Name, err)
	}
}

func TestResolveExplainsSkippedAccounts(t *testing.T) {
	skipped := []Skipped{{Account: client, Reason: "An active subscription is required for Client Co"}}
	_, err := Resolve([]api.App{blog}, skipped, Query{RepoPaths: []string{"client/shop"}}, nil)
	if err == nil || !strings.Contains(err.Error(), "No app deploys from this repository (client/shop)") || !strings.Contains(err.Error(), "subscription is required for Client Co") {
		t.Fatalf("err = %v", err)
	}
}

func TestResolveOutsideARepository(t *testing.T) {
	if _, err := resolve(t, []api.App{blog}, Query{}, nil); err == nil || !strings.Contains(err.Error(), "Use -a") {
		t.Fatalf("err = %v", err)
	}
}

func TestResolveSameNameInTwoAccountsNamesTheAccounts(t *testing.T) {
	theirs := api.App{ID: 21, Name: "shop", Environment: "production", RepoPath: "acme/shop", Account: client}
	var offered []string
	pick := func(_ string, options []string) (int, error) {
		offered = options
		return 1, nil
	}
	app, err := resolve(t, []api.App{shop, theirs}, Query{RepoPaths: []string{"acme/shop"}}, pick)
	if err != nil || app.ID != theirs.ID || strings.Join(offered, "|") != "shop (production, Acme)|shop (production, Client Co)" {
		t.Fatalf("got %v, %v; offered %v", app.Name, err, offered)
	}
	_, err = resolve(t, []api.App{shop, theirs}, Query{RepoPaths: []string{"acme/shop"}}, nil)
	if err == nil || !strings.Contains(err.Error(), `-a shop --account "Client Co"`) {
		t.Fatalf("err = %v", err)
	}
}

func TestResolveSameNameNarrowedByEnvironment(t *testing.T) {
	staging := otherShop
	staging.Environment = "staging"
	app, err := resolve(t, []api.App{shop, staging}, Query{App: "shop", Environment: "staging"}, nil)
	if err != nil || app.ID != staging.ID {
		t.Errorf("got %v, %v", app.Name, err)
	}
}
