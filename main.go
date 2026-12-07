// Command hatchbox deploys and manages Hatchbox apps from the terminal.
package main

import (
	"os"

	"github.com/hatchboxio/cli/internal/cmd"
)

func main() {
	os.Exit(cmd.Execute())
}
