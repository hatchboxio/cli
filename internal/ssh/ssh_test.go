package ssh

import (
	"os/exec"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/hatchboxio/cli/internal/api"
)

var worker = api.Server{ID: 2, Name: "worker-1", State: "active", Roles: []string{"worker"}, PublicIP: "203.0.113.2", PrivateIP: "10.0.0.2", SSHPort: 22}

func TestJumpHostsThatCouldBeOptionsAreRefused(t *testing.T) {
	for _, cluster := range []api.Cluster{
		{Name: "c", JumpHost: "-oProxyCommand=touch /tmp/pwned"},
		{Name: "c", JumpHost: "-oVisualHostKey"},
		{Name: "c", JumpHost: "bastion.example.com", JumpUser: "-oProxyCommand=x"},
		{Name: "c", JumpHost: "bastion example.com"},
		{Name: "c", JumpHost: "bastion.example.com", JumpPort: 70000},
	} {
		if _, err := NewTarget(cluster, worker); err == nil {
			t.Errorf("%+v: want an error", cluster)
		}
	}
}

func TestServerAddressesThatAreNotIPsAreRefused(t *testing.T) {
	bad := worker
	bad.PublicIP = "-oProxyCommand=x"
	if _, err := NewTarget(api.Cluster{}, bad); err == nil {
		t.Error("want an error")
	}
}

func TestThroughAJumpServerUsesThePrivateAddress(t *testing.T) {
	target, err := NewTarget(api.Cluster{JumpHost: "bastion.example.com", JumpUser: "ops", JumpPort: 2222}, worker)
	if err != nil {
		t.Fatal(err)
	}
	got := Args(target, Options{TTY: true}, []string{"hatchbox", "console"})
	want := []string{"-p", "22", "-J", "ops@bastion.example.com:2222", "-t", "--", "deploy@10.0.0.2", "'hatchbox' 'console'"}
	if !slices.Equal(got, want) {
		t.Errorf("args = %q\nwant   %q", got, want)
	}

	ipv6, _ := NewTarget(api.Cluster{JumpHost: "2001:db8::1"}, worker)
	if ipv6.Jump != "[2001:db8::1]:22" {
		t.Errorf("jump = %q", ipv6.Jump)
	}
}

func TestWithoutAJumpServerUsesThePublicAddress(t *testing.T) {
	target, err := NewTarget(api.Cluster{}, worker)
	if err != nil {
		t.Fatal(err)
	}
	got := Args(target, Options{Batch: true}, []string{"hatchbox", "logs"})
	want := []string{"-p", "22", "-T", "-o", "BatchMode=yes", "--", "deploy@203.0.113.2", "'hatchbox' 'logs'"}
	if !slices.Equal(got, want) {
		t.Errorf("args = %q\nwant   %q", got, want)
	}
}

func TestCommandSurvivesTheServersShell(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs sh")
	}
	words := []string{"bin/rails", "runner", `puts "it's $HOME"; exit 1`, "a b", "", "$(touch /tmp/x)", "*", `\`}
	out, err := exec.Command("sh", "-c", `printf '%s\n' `+Command(words)).Output()
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Split(strings.TrimSuffix(string(out), "\n"), "\n"); !slices.Equal(got, words) {
		t.Errorf("got %q\nwant %q", got, words)
	}
}

func TestServersPreferWorkersAndSkipOthers(t *testing.T) {
	web := api.Server{ID: 1, Name: "web-1", State: "active", Roles: []string{"web"}}
	other := api.Server{ID: 3, Name: "other-app", State: "active", Roles: []string{"worker"}}
	gone := api.Server{ID: 4, Name: "cron-1", State: "destroying", Roles: []string{"cron"}}
	processes := []api.Process{{Name: "web", ServerIDs: []int{1}}, {Name: "worker", ServerIDs: []int{2, 4}}}

	got := Servers([]api.Server{web, other, gone, worker}, processes)
	if len(got) != 2 || got[0].Name != "worker-1" || got[1].Name != "web-1" {
		t.Fatalf("servers = %v", got)
	}
	if s, err := Choose(got, "WEB-1"); err != nil || s.ID != 1 {
		t.Errorf("--server web-1: %v, %v", s.Name, err)
	}
	if _, err := Choose(got, "other-app"); err == nil || !strings.Contains(err.Error(), "worker-1, web-1") {
		t.Errorf("--server other-app: %v", err)
	}
}
