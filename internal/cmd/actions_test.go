package cmd

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

// growingLog serves log 77 as a script that prints a line on each fetch, then ends in state.
func growingLog(state string) http.HandlerFunc {
	fetches := 0
	return func(w http.ResponseWriter, _ *http.Request) {
		fetches++
		body := strings.Repeat("step\n", fetches)
		current := "processing"
		if fetches == 3 {
			current = state
		}
		json.NewEncoder(w).Encode(map[string]any{"id": 77, "state": current, "body": body})
	}
}

func TestDeployFollowsTheLog(t *testing.T) {
	followEvery = time.Millisecond
	var sent map[string]string
	fakeHatchbox(t, fake{handle: map[string]http.HandlerFunc{
		"POST /api/v1/apps/10/deploy": func(w http.ResponseWriter, r *http.Request) {
			json.NewDecoder(r.Body).Decode(&sent)
			w.Write([]byte(`{"id": 77}`))
		},
		"GET /api/v1/logs/77": growingLog("completed"),
	}})
	var out, errOut strings.Builder
	if code := run([]string{"deploy", "-a", "shop", "--sha", "abc1234"}, &out, &errOut); code != 0 {
		t.Fatalf("exit %d: %s", code, errOut.String())
	}
	if out.String() != "step\nstep\nstep\n" {
		t.Errorf("output %q", out.String())
	}
	if sent["sha"] != "abc1234" || !strings.Contains(errOut.String(), "https://hatchbox.test/apps/10/logs/77") {
		t.Errorf("sent %v, stderr %q", sent, errOut.String())
	}
}

func TestFailedDeployExits1(t *testing.T) {
	followEvery = time.Millisecond
	fakeHatchbox(t, fake{handle: map[string]http.HandlerFunc{
		"POST /api/v1/apps/10/deploy": func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte(`{"id": 77}`)) },
		"GET /api/v1/logs/77":         growingLog("failed"),
	}})
	var errOut strings.Builder
	if code := run([]string{"deploy", "-a", "shop"}, io.Discard, &errOut); code != 1 || !strings.Contains(errOut.String(), "the deploy failed") {
		t.Errorf("exit %d, stderr %q", code, errOut.String())
	}
}

func TestRestartOneProcess(t *testing.T) {
	restarted := false
	fakeHatchbox(t, fake{handle: map[string]http.HandlerFunc{
		"POST /api/v1/apps/10/processes/1/restart": func(w http.ResponseWriter, _ *http.Request) {
			restarted = true
			w.Write([]byte(`{"id": 78}`))
		},
	}})
	if code := run([]string{"restart", "-a", "shop", "--detach", "WORKER"}, io.Discard, io.Discard); code != 0 || !restarted {
		t.Errorf("exit %d, restarted %v", code, restarted)
	}
	var errOut strings.Builder
	if code := run([]string{"restart", "-a", "shop", "web"}, io.Discard, &errOut); code != 2 || !strings.Contains(errOut.String(), "Its processes: worker") {
		t.Errorf("unknown process: exit %d, stderr %q", code, errOut.String())
	}
}

func TestLogsFromSeveralServersArePrefixed(t *testing.T) {
	log := fakeHatchbox(t, fake{say: true, servers: []any{
		map[string]any{"id": 3, "name": "worker-22", "state": "active", "roles": []string{"worker"}, "public_ip": "203.0.113.3", "ssh_port": 22},
	}})
	var out strings.Builder
	if code := run([]string{"logs", "-a", "shop", "-n", "5", "--grep", "it's", "worker"}, &out, io.Discard); code != 0 {
		t.Fatalf("exit %d", code)
	}
	for _, line := range []string{"worker-1  | hello from deploy@203.0.113.2\n", "worker-22 | hello from deploy@203.0.113.3\n"} {
		if !strings.Contains(out.String(), line) {
			t.Errorf("output %q lacks %q", out.String(), line)
		}
	}
	args := sshArgs(t, log)
	if !strings.Contains(strings.Join(args, " "), "BatchMode=yes") || args[len(args)-1] != `'hatchbox' 'logs' '-a' 'shop' '-n' '5' '--grep' 'it'\''s' 'worker'` {
		t.Errorf("args %q", args)
	}
}

func TestInfoAndStatusJSON(t *testing.T) {
	fakeHatchbox(t, fake{handle: map[string]http.HandlerFunc{
		"GET /api/v1/apps/10/logs": func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Query().Get("deploys") != "true" {
				t.Errorf("query %q", r.URL.RawQuery)
			}
			w.Write([]byte(`[{"id": 77, "state": "completed", "commit_sha": "abc1234def"}]`))
		},
	}})
	var info map[string]any
	var out strings.Builder
	if code := run([]string{"info", "-a", "shop", "--json"}, &out, io.Discard); code != 0 {
		t.Fatalf("info exit %d", code)
	}
	json.Unmarshal([]byte(out.String()), &info)
	if info["dashboard_url"] != "https://hatchbox.test/apps/10" || info["servers"].([]any)[0] != "worker-1" || info["domains"].([]any)[0] != "shop.example.com" {
		t.Errorf("info %v", info)
	}

	out.Reset()
	if code := run([]string{"status", "-a", "shop"}, &out, io.Discard); code != 0 || !strings.Contains(out.String(), "abc1234 completed") || !strings.Contains(out.String(), "worker-1") {
		t.Errorf("status exit %d: %q", code, out.String())
	}
}

func TestLogsSendEachServerOnlyItsProcesses(t *testing.T) {
	log := fakeHatchbox(t, fake{handle: map[string]http.HandlerFunc{
		"GET /api/v1/apps/10/processes": jsonHandler([]any{
			map[string]any{"id": 1, "name": "worker", "active": true, "server_ids": []int{2}},
			map[string]any{"id": 2, "name": "web", "active": true, "server_ids": []int{3}},
		}),
	}, servers: []any{
		map[string]any{"id": 3, "name": "web-1", "state": "active", "roles": []string{"web"}, "public_ip": "203.0.113.3", "ssh_port": 22},
	}})
	if code := run([]string{"logs", "-a", "shop", "--server", "web-1", "web", "worker"}, io.Discard, io.Discard); code != 0 {
		t.Fatalf("exit %d", code)
	}
	if args := sshArgs(t, log); args[len(args)-1] != `'hatchbox' 'logs' '-a' 'shop' 'web'` {
		t.Errorf("args %q", args)
	}
}

func TestFollowWaitsOutAFailedFetch(t *testing.T) {
	followEvery = time.Millisecond
	fetches := 0
	fakeHatchbox(t, fake{handle: map[string]http.HandlerFunc{
		"POST /api/v1/apps/10/restart": func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte(`{"id": 77}`)) },
		"GET /api/v1/logs/77": func(w http.ResponseWriter, _ *http.Request) {
			fetches++
			if fetches == 1 {
				http.Error(w, "{}", http.StatusBadGateway)
				return
			}
			w.Write([]byte(`{"id": 77, "state": "completed", "body": "restarted"}`))
		},
	}})
	var out strings.Builder
	if code := run([]string{"restart", "-a", "shop"}, &out, io.Discard); code != 0 || out.String() != "restarted\n" {
		t.Errorf("exit %d, output %q", code, out.String())
	}
}

func TestOpenRefusesAnAddressThatIsntAWebPage(t *testing.T) {
	fakeHatchbox(t, fake{handle: map[string]http.HandlerFunc{
		"GET /api/v1/accounts/1/apps": jsonHandler([]any{map[string]any{"id": 10, "name": "shop", "dashboard_url": "file:///etc/passwd"}}),
	}})
	var errOut strings.Builder
	if code := run([]string{"open", "-a", "shop"}, io.Discard, &errOut); code != 1 || !strings.Contains(errOut.String(), "unexpected dashboard address") {
		t.Errorf("exit %d, stderr %q", code, errOut.String())
	}
}
