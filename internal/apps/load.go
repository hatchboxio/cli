package apps

import (
	"context"
	"errors"
	"net/http"

	"github.com/hatchboxio/cli/internal/api"
)

// Load lists the apps in every account the user belongs to. Accounts whose apps the API
// won't list (no subscription, 2FA required) are returned as skipped instead of failing.
func Load(ctx context.Context, client *api.Client) ([]api.App, []Skipped, error) {
	accounts, err := client.Accounts(ctx)
	if err != nil {
		return nil, nil, err
	}
	var all []api.App
	var skipped []Skipped
	for _, account := range accounts {
		apps, err := client.AccountApps(ctx, account)
		var apiErr *api.Error
		if errors.As(err, &apiErr) && (apiErr.Status == http.StatusPaymentRequired || apiErr.Status == http.StatusForbidden) {
			skipped = append(skipped, Skipped{Account: account, Reason: apiErr.Message})
			continue
		}
		if err != nil {
			return nil, nil, err
		}
		all = append(all, apps...)
	}
	return all, skipped, nil
}
