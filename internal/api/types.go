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
