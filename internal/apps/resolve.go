package apps

import (
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/hatchboxio/cli/internal/api"
)

// Query is what the user told the CLI about which app they mean.
type Query struct {
	App         string   // -a / HATCHBOX_APP: a name or id
	Environment string   // -e / HATCHBOX_ENV
	Account     string   // --account: a name or id
	RepoPaths   []string // the current repo's remotes as repo paths, origin first
}

// Skipped is an account whose apps couldn't be listed, like one without a subscription.
type Skipped struct {
	Account api.Account
	Reason  string
}

// Picker asks the user to choose one of options and returns its index. Nil when the CLI
// can't ask (not a terminal, or --no-input).
type Picker func(title string, options []string) (int, error)

// Error is a lookup that didn't find exactly one app. Commands exit 2 with it, like other
// usage errors.
type Error struct{ Message string }

func (e *Error) Error() string { return e.Message }

// Resolve finds the one app the query means among every app the user can see.
func Resolve(all []api.App, skipped []Skipped, q Query, pick Picker) (api.App, error) {
	fail := func(format string, args ...any) (api.App, error) {
		return api.App{}, &Error{fmt.Sprintf(format, args...) + skippedNote(skipped)}
	}

	if q.Account != "" {
		all = filter(all, func(a api.App) bool { return matches(q.Account, a.Account.Name, a.Account.ID) })
	}

	if q.App != "" {
		found := filter(all, func(a api.App) bool { return matches(q.App, a.Name, a.ID) })
		if len(found) > 1 && q.Environment != "" {
			found = filter(found, func(a api.App) bool { return strings.EqualFold(a.Environment, q.Environment) })
		}
		switch len(found) {
		case 0:
			return fail("No app named %s.", q.App)
		case 1:
			return found[0], nil
		}
		// Names are only unique within a cluster, so tell them apart by id
		lines := []string{fmt.Sprintf("Several apps are named %s. Pick one by its id:", q.App)}
		for _, a := range found {
			lines = append(lines, fmt.Sprintf("  -a %-8d # %s", a.ID, label(a, true)))
		}
		return fail("%s", strings.Join(lines, "\n"))
	}

	if len(q.RepoPaths) == 0 {
		return fail("Which app? Use -a, or run this inside the app's git repository.")
	}
	var candidates []api.App
	var repo string
	for _, path := range q.RepoPaths {
		candidates = filter(all, func(a api.App) bool { return appRepoPath(a) == path })
		if len(candidates) > 0 {
			repo = path
			break
		}
	}
	if len(candidates) == 0 {
		return fail("No app deploys from this repository (%s). Use -a.", q.RepoPaths[0])
	}

	if q.Environment != "" {
		env, ok := matchEnvironment(q.Environment, candidates)
		if !ok {
			return fail("No %s app deploys %s. It deploys to: %s.", q.Environment, repo, environments(candidates))
		}
		candidates = filter(candidates, func(a api.App) bool { return a.Environment == env })
	}
	if len(candidates) == 1 {
		return candidates[0], nil
	}

	sortForPicker(candidates)
	// Apps from different accounts can share a name, so the account tells them apart
	manyAccounts := len(distinct(candidates, func(a api.App) string { return a.Account.Name })) > 1
	if pick != nil {
		labels := make([]string, len(candidates))
		for i, a := range candidates {
			labels[i] = label(a, manyAccounts)
		}
		i, err := pick(fmt.Sprintf("Which app? %s deploys to:", repo), labels)
		if err != nil {
			return api.App{}, err
		}
		return candidates[i], nil
	}

	var lines []string
	for _, a := range candidates {
		line := fmt.Sprintf("  -e %-12s -a %s", a.Environment, a.Name)
		if manyAccounts {
			line += fmt.Sprintf(" --account %q", a.Account.Name)
		}
		lines = append(lines, line)
	}
	return fail("Which app? %s deploys to:\n%s", repo, strings.Join(lines, "\n"))
}

// matchEnvironment matches an environment exactly, or by a prefix only one of them has.
func matchEnvironment(want string, apps []api.App) (string, bool) {
	want = strings.ToLower(want)
	var prefixed []string
	for _, env := range distinctEnvironments(apps) {
		if env == want {
			return env, true
		}
		if strings.HasPrefix(env, want) {
			prefixed = append(prefixed, env)
		}
	}
	if len(prefixed) == 1 {
		return prefixed[0], true
	}
	return "", false
}

// sortForPicker puts production last, so it's never the first thing under the cursor.
func sortForPicker(apps []api.App) {
	sort.SliceStable(apps, func(i, j int) bool {
		pi, pj := apps[i].Environment == "production", apps[j].Environment == "production"
		if pi != pj {
			return pj
		}
		if apps[i].Environment != apps[j].Environment {
			return apps[i].Environment < apps[j].Environment
		}
		return apps[i].Name < apps[j].Name
	})
}

// appRepoPath is the app's repository in the same form as RepoPath. Apps connected to a git
// provider store owner/repo, while apps added by Git URL store the whole URL.
func appRepoPath(a api.App) string {
	if path, ok := RepoPath(a.RepoPath); ok {
		return path
	}
	return strings.ToLower(strings.Trim(strings.TrimSuffix(a.RepoPath, ".git"), "/"))
}

// SameRepository reports whether two apps deploy from the same repository.
func SameRepository(a, b api.App) bool {
	return appRepoPath(a) != "" && appRepoPath(a) == appRepoPath(b)
}

func label(a api.App, withAccount bool) string {
	if withAccount {
		return fmt.Sprintf("%s (%s, %s)", a.Name, a.Environment, a.Account.Name)
	}
	return fmt.Sprintf("%s (%s)", a.Name, a.Environment)
}

func matches(query, name string, id int) bool {
	return strings.EqualFold(query, name) || query == strconv.Itoa(id)
}

func filter(apps []api.App, keep func(api.App) bool) []api.App {
	var kept []api.App
	for _, a := range apps {
		if keep(a) {
			kept = append(kept, a)
		}
	}
	return kept
}

func distinctEnvironments(apps []api.App) []string {
	return distinct(apps, func(a api.App) string { return a.Environment })
}

// distinct returns the different values of field across apps, sorted.
func distinct(apps []api.App, field func(api.App) string) []string {
	seen := map[string]bool{}
	var values []string
	for _, a := range apps {
		if v := field(a); !seen[v] {
			seen[v] = true
			values = append(values, v)
		}
	}
	sort.Strings(values)
	return values
}

func environments(apps []api.App) string { return strings.Join(distinctEnvironments(apps), ", ") }

func skippedNote(skipped []Skipped) string {
	if len(skipped) == 0 {
		return ""
	}
	var lines []string
	for _, s := range skipped {
		lines = append(lines, fmt.Sprintf("  %s: %s", s.Account.Name, s.Reason))
	}
	return "\nThese accounts' apps weren't searched:\n" + strings.Join(lines, "\n")
}
