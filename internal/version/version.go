// Package version holds the CLI's version, set at build time with
// -ldflags "-X github.com/hatchboxio/cli/internal/version.Version=1.2.3".
package version

var Version = "dev"

// UserAgent identifies the CLI and its version to Hatchbox.
func UserAgent() string { return "hatchbox-cli/" + Version }
