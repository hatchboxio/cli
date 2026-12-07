// Package apps works out which Hatchbox app a command is for.
package apps

import (
	"bufio"
	"bytes"
	"net/url"
	"os/exec"
	"strings"
)

// RepoPath turns a git remote URL into the repository path Hatchbox stores for an app
// (`repo_path`): everything after the host, lowercased, without `.git`. The host is ignored
// so SSH aliases like git@github-work:acme/shop.git still match. GitLab paths can have
// nested groups (group/subgroup/project), so the whole path is kept.
func RepoPath(remote string) (string, bool) {
	remote = strings.TrimSpace(remote)
	var path string
	if strings.Contains(remote, "://") {
		u, err := url.Parse(remote)
		if err != nil || u.Scheme == "file" || u.Host == "" {
			return "", false
		}
		path = u.Path
	} else {
		// scp-like syntax: [user@]host:path. A local path has no colon before its first slash,
		// and like git, a single letter before the colon is a Windows drive (C:/repos/shop).
		colon := strings.Index(remote, ":")
		if colon <= 1 || strings.Contains(remote[:colon], "/") {
			return "", false
		}
		path = remote[colon+1:]
	}
	path = strings.Trim(strings.TrimSuffix(strings.Trim(path, "/"), ".git"), "/")
	if !strings.Contains(path, "/") {
		return "", false
	}
	return strings.ToLower(path), true
}

// Remote is one of the current repository's git remotes.
type Remote struct {
	Name string
	URL  string
}

// Remotes lists the git remotes of the repository in the current directory, origin first.
// Outside a repository it returns none.
func Remotes() []Remote {
	out, err := exec.Command("git", "config", "--local", "--get-regexp", `^remote\..*\.url$`).Output()
	if err != nil {
		return nil
	}
	return parseRemotes(out)
}

func parseRemotes(out []byte) []Remote {
	var origin, others []Remote
	scanner := bufio.NewScanner(bytes.NewReader(out))
	for scanner.Scan() {
		key, value, ok := strings.Cut(scanner.Text(), " ")
		if !ok {
			continue
		}
		name := strings.TrimSuffix(strings.TrimPrefix(key, "remote."), ".url")
		if name == "origin" {
			origin = append(origin, Remote{name, value})
		} else {
			others = append(others, Remote{name, value})
		}
	}
	return append(origin, others...)
}
