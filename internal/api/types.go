package api

import (
	"context"
	"fmt"
	"time"
)

// User is the signed-in user, from GET /api/v1/me.
type User struct {
	ID    int    `json:"id"`
	Name  string `json:"name"`
	Email string `json:"email"`
}

// Label is how the CLI names the user: their email when Hatchbox sends it, otherwise their name.
func (u User) Label() string {
	if u.Email == "" {
		return u.Name
	}
	return u.Name + " <" + u.Email + ">"
}

// Account is one of the user's accounts, from GET /api/v1/accounts.
type Account struct {
	ID       int    `json:"id"`
	Name     string `json:"name"`
	Personal bool   `json:"personal"`
}

// App is an app as GET /api/v1/apps/:id and the account apps list return it.
type App struct {
	ID            int        `json:"id"`
	Name          string     `json:"name"`
	ClusterID     int        `json:"cluster_id"`
	Environment   string     `json:"environment"`
	RepoPath      string     `json:"repo_path"`
	Branch        string     `json:"branch"`
	Maintenance   bool       `json:"maintenance"`
	AutoDeploy    bool       `json:"auto_deploy"`
	LastDeployAt  *time.Time `json:"last_deploy_at"`
	LastDeploySHA string     `json:"last_deploy_sha"`
	DashboardURL  string     `json:"dashboard_url"`
	RepoURL       string     `json:"repo_url"` // only from GET /api/v1/apps/:id

	// Account is filled in by the CLI, not the API.
	Account Account `json:"-"`
}

func (c *Client) Me(ctx context.Context) (User, error) {
	var u User
	return u, c.Get(ctx, "/api/v1/me", &u)
}

func (c *Client) Accounts(ctx context.Context) ([]Account, error) {
	var a []Account
	return a, c.Get(ctx, "/api/v1/accounts", &a)
}

func (c *Client) AccountApps(ctx context.Context, account Account) ([]App, error) {
	var apps []App
	if err := c.Get(ctx, fmt.Sprintf("/api/v1/accounts/%d/apps", account.ID), &apps); err != nil {
		return nil, err
	}
	for i := range apps {
		apps[i].Account = account
	}
	return apps, nil
}

// Cluster is GET /api/v1/clusters/:id, with its servers.
type Cluster struct {
	ID             int      `json:"id"`
	Name           string   `json:"name"`
	DeployStrategy string   `json:"deploy_strategy"`
	JumpHost       string   `json:"jump_host"`
	JumpUser       string   `json:"jump_user"`
	JumpPort       int      `json:"jump_port"`
	Servers        []Server `json:"servers"`
}

// Server is one of a cluster's servers.
type Server struct {
	ID         int      `json:"id"`
	Name       string   `json:"name"`
	State      string   `json:"state"`
	Roles      []string `json:"roles"`
	PublicIP   string   `json:"public_ip"`
	PublicIPv6 string   `json:"public_ipv6"`
	PrivateIP  string   `json:"private_ip"`
	SSHPort    int      `json:"ssh_port"`
}

// Process is one of an app's processes, with the servers in rotation that run it.
type Process struct {
	ID        int    `json:"id"`
	Name      string `json:"name"`
	Active    bool   `json:"active"`
	ServerIDs []int  `json:"server_ids"`
}

// Domain is one of an app's domains.
type Domain struct {
	Name    string `json:"name"`
	Primary bool   `json:"primary"`
}

// Log is a deploy, restart or other script run, with its output when fetched on its own.
type Log struct {
	ID          int        `json:"id"`
	Name        string     `json:"name"`
	Description string     `json:"description"`
	State       string     `json:"state"`
	CommitSHA   string     `json:"commit_sha"`
	Username    string     `json:"username"`
	CreatedAt   time.Time  `json:"created_at"`
	CompletedAt *time.Time `json:"completed_at"`
	Body        string     `json:"body"`
}

// Finished reports whether the log's script is done, one way or another.
func (l Log) Finished() bool {
	switch l.State {
	case "pending", "waiting", "processing":
		return false
	}
	return true
}

func (c *Client) App(ctx context.Context, id int) (App, error) {
	var a App
	return a, c.Get(ctx, fmt.Sprintf("/api/v1/apps/%d", id), &a)
}

func (c *Client) Cluster(ctx context.Context, id int) (Cluster, error) {
	var cl Cluster
	return cl, c.Get(ctx, fmt.Sprintf("/api/v1/clusters/%d", id), &cl)
}

func (c *Client) Processes(ctx context.Context, appID int) ([]Process, error) {
	var p []Process
	return p, c.Get(ctx, fmt.Sprintf("/api/v1/apps/%d/processes", appID), &p)
}

func (c *Client) Domains(ctx context.Context, appID int) ([]Domain, error) {
	var d []Domain
	return d, c.Get(ctx, fmt.Sprintf("/api/v1/apps/%d/domains", appID), &d)
}

func (c *Client) Log(ctx context.Context, id int) (Log, error) {
	var l Log
	return l, c.Get(ctx, fmt.Sprintf("/api/v1/logs/%d", id), &l)
}
