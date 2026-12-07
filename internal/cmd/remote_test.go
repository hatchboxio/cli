package cmd

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// fake is what fakeHatchbox serves and how its ssh behaves.
type fake struct {
	jumpHost string
	sshExit  string
	say      bool  // the fake ssh prints "hello from <destination>"
	servers  []any // more servers in the cluster, each running the worker
	handle   map[string]http.HandlerFunc
}

// fakeHatchbox serves the API calls the commands make, signs the CLI in to it, and puts a
// fake ssh on PATH that records its arguments. It returns where the arguments are recorded.
func fakeHatchbox(t *testing.T, f fake) (sshLog string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the fake ssh is a shell script")
	}
	if f.sshExit == "" {
		f.sshExit = "0"
	}
	servers := append([]any{map[string]any{"id": 2, "name": "worker-1", "state": "active", "roles": []string{"worker"}, "public_ip": "203.0.113.2", "ssh_port": 22}}, f.servers...)
	serverIDs := []int{}
	for _, s := range servers {
		serverIDs = append(serverIDs, s.(map[string]any)["id"].(int))
	}
	app := map[string]any{"id": 10, "name": "shop", "cluster_id": 5, "environment": "production", "repo_path": "acme/shop", "dashboard_url": "https://hatchbox.test/apps/10"}
	routes := map[string]any{
		"/api/v1/accounts":          []any{map[string]any{"id": 1, "name": "Acme"}},
		"/api/v1/accounts/1/apps":   []any{app},
		"/api/v1/apps/10/processes": []any{map[string]any{"id": 1, "name": "worker", "active": true, "server_ids": serverIDs}},
		"/api/v1/apps/10/domains":   []any{map[string]any{"name": "shop.example.com", "primary": true}},
		"/api/v1/clusters/5":        map[string]any{"id": 5, "name": "Main", "deploy_strategy": "native", "jump_host": f.jumpHost, "servers": servers},
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-token" {
			http.Error(w, "{}", http.StatusUnauthorized)
			return
		}
		if handle, ok := f.handle[r.Method+" "+r.URL.Path]; ok {
			handle(w, r)
			return
		}
		body, ok := routes[r.URL.Path]
		if !ok || r.Method != http.MethodGet {
			http.NotFound(w, r)
			return
		}
		json.NewEncoder(w).Encode(body)
	}))
	t.Cleanup(server.Close)

	dir := t.TempDir()
	t.Setenv("HATCHBOX_URL", server.URL)
	t.Setenv("HATCHBOX_APP", "")
	t.Setenv("HATCHBOX_ENV", "")
	t.Setenv("XDG_CONFIG_HOME", dir)
	os.MkdirAll(filepath.Join(dir, "hatchbox"), 0o700)
	creds, _ := json.Marshal(map[string]any{server.URL: map[string]string{"access_token": "test-token"}})
	os.WriteFile(filepath.Join(dir, "hatchbox", "credentials.json"), creds, 0o600)

	sshLog = filepath.Join(dir, "ssh.log")
	script := "#!/bin/sh\nfor arg in \"$@\"; do printf '%s\\n' \"$arg\"; done > " + sshLog + "\n"
	if f.say {
		script += "for arg in \"$@\"; do case \"$arg\" in deploy@*) echo \"hello from $arg\";; esac; done\n"
	}
	script += "exit " + f.sshExit + "\n"
	os.WriteFile(filepath.Join(dir, "ssh"), []byte(script), 0o755)
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return sshLog
}

func sshArgs(t *testing.T, log string) []string {
	t.Helper()
	data, err := os.ReadFile(log)
	if err != nil {
		t.Fatalf("ssh wasn't run: %v", err)
	}
	return strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
}

func TestRemoteCommandsPassArgumentsThrough(t *testing.T) {
	cases := map[string]struct {
		args   []string
		remote string
	}{
		"console flag":         {[]string{"console", "-a", "shop", "--sandbox"}, `'hatchbox' 'console' '-a' 'shop' '--' '--sandbox'`},
		"app before command":   {[]string{"-a", "shop", "console"}, `'hatchbox' 'console' '-a' 'shop'`},
		"run after --":         {[]string{"run", "-a", "shop", "--", "ls", "-la"}, `'hatchbox' 'run' '-a' 'shop' '--' 'ls' '-la'`},
		"rails with = flag":    {[]string{"rails", "--app=shop", "db:migrate:status"}, `'hatchbox' 'rails' '-a' 'shop' '--' 'db:migrate:status'`},
		"quotes reach the app": {[]string{"run", "-a", "shop", "bin/rails", "runner", "puts 'hi'"}, `'hatchbox' 'run' '-a' 'shop' '--' 'bin/rails' 'runner' 'puts '\''hi'\'''`},
		"shell":                {[]string{"shell", "-a", "shop"}, `'hatchbox' 'shell' '-a' 'shop'`},
		"app's own -a":         {[]string{"run", "-a", "shop", "--", "-a", "other", "env"}, `'hatchbox' 'run' '-a' 'shop' '--' '-a' 'other' 'env'`},
		"short flag with =":    {[]string{"-a=shop", "console", "--no-input=true"}, `'hatchbox' 'console' '-a' 'shop'`},
	}
	for name, c := range cases {
		log := fakeHatchbox(t, fake{})
		var errOut strings.Builder
		if code := run(c.args, io.Discard, &errOut); code != 0 {
			t.Errorf("%s: exit %d: %s", name, code, errOut.String())
			continue
		}
		args := sshArgs(t, log)
		if got := args[len(args)-1]; got != c.remote {
			t.Errorf("%s: remote = %s\nwant %s", name, got, c.remote)
		}
		if args[len(args)-2] != "deploy@203.0.113.2" || args[len(args)-3] != "--" {
			t.Errorf("%s: args = %q", name, args)
		}
		if !strings.Contains(errOut.String(), "→ shop (production) on worker-1") {
			t.Errorf("%s: stderr = %q", name, errOut.String())
		}
	}
}

func TestSSHLogsInWithoutARemoteCommand(t *testing.T) {
	log := fakeHatchbox(t, fake{})
	if code := run([]string{"ssh", "-a", "shop"}, io.Discard, io.Discard); code != 0 {
		t.Fatalf("exit %d", code)
	}
	if args := sshArgs(t, log); args[len(args)-1] != "deploy@203.0.113.2" {
		t.Errorf("args = %q", args)
	}
}

func TestRemoteExitCodeComesBack(t *testing.T) {
	fakeHatchbox(t, fake{sshExit: "3"})
	if code := run([]string{"run", "-a", "shop", "false"}, io.Discard, io.Discard); code != 3 {
		t.Errorf("exit %d, want 3", code)
	}
}

func TestSSHFailureSuggestsTheAccountsKeys(t *testing.T) {
	fakeHatchbox(t, fake{sshExit: "255"})
	var errOut strings.Builder
	if code := run([]string{"console", "-a", "shop"}, io.Discard, &errOut); code != 255 || !strings.Contains(errOut.String(), "Is your SSH key on Acme?") {
		t.Errorf("exit %d, stderr %q", code, errOut.String())
	}
}

func TestAJumpHostThatIsAnOptionNeverReachesSSH(t *testing.T) {
	log := fakeHatchbox(t, fake{jumpHost: "-oProxyCommand=touch /tmp/pwned"})
	if code := run([]string{"console", "-a", "shop"}, io.Discard, io.Discard); code == 0 {
		t.Error("want a failure")
	}
	if _, err := os.Stat(log); err == nil {
		t.Error("ssh was run")
	}
}

func TestUnknownServerIsAUsageError(t *testing.T) {
	fakeHatchbox(t, fake{})
	var errOut strings.Builder
	if code := run([]string{"console", "-a", "shop", "--server", "web-9"}, io.Discard, &errOut); code != 2 || !strings.Contains(errOut.String(), "Use one of: worker-1") {
		t.Errorf("exit %d, stderr %q", code, errOut.String())
	}
}

func TestMissingServerToolsSuggestARedeploy(t *testing.T) {
	fakeHatchbox(t, fake{sshExit: "127"})
	var errOut strings.Builder
	if code := run([]string{"console", "-a", "shop"}, io.Discard, &errOut); code != 127 || !strings.Contains(errOut.String(), "Redeploy shop") {
		t.Errorf("exit %d, stderr %q", code, errOut.String())
	}
}

func TestRunNeedsACommand(t *testing.T) {
	fakeHatchbox(t, fake{})
	if code := run([]string{"run", "-a", "shop"}, io.Discard, io.Discard); code != 2 {
		t.Errorf("exit %d, want 2", code)
	}
}

func TestParseFrontStopsAtTheFirstOtherArgument(t *testing.T) {
	g := &globals{}
	var server string
	rest, _, err := parseFront([]string{"-e", "staging", "--server", "web-1", "db:migrate", "-e", "x"}, g, &server)
	if err != nil || g.environment != "staging" || server != "web-1" || strings.Join(rest, " ") != "db:migrate -e x" {
		t.Errorf("rest %q, env %q, server %q, err %v", rest, g.environment, server, err)
	}
}
