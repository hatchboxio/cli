// Package config finds the Hatchbox host the CLI talks to and where it keeps its files.
package config

import (
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

// DefaultHost is the Hatchbox the CLI signs in to unless HATCHBOX_URL says otherwise.
const DefaultHost = "https://hatchbox.io"

// Host returns the origin (scheme://host[:port]) of the Hatchbox to use. HATCHBOX_URL
// overrides it for development, and must be https unless it's on this machine.
func Host() (string, error) {
	raw := os.Getenv("HATCHBOX_URL")
	if raw == "" {
		return DefaultHost, nil
	}
	return Origin(raw)
}

// Origin normalizes a URL to its origin and rejects plain http to anything but loopback.
func Origin(raw string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") {
		return "", fmt.Errorf("HATCHBOX_URL must be a URL like https://hatchbox.io, not %q", raw)
	}
	if u.Scheme == "http" && !isLoopback(u.Hostname()) {
		return "", fmt.Errorf("HATCHBOX_URL must use https unless it's localhost: %q", raw)
	}
	return strings.ToLower(u.Scheme + "://" + u.Host), nil
}

func isLoopback(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// Dir is where the CLI keeps its credentials: $XDG_CONFIG_HOME/hatchbox or ~/.config/hatchbox.
func Dir() (string, error) {
	if dir := os.Getenv("XDG_CONFIG_HOME"); dir != "" {
		return filepath.Join(dir, "hatchbox"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".config", "hatchbox"), nil
}
