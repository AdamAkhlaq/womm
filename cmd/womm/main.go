// Command womm runs a project's checks locally and marks the commit on GitHub
// only if they pass.
package main

import (
	"context"
	"os"

	"github.com/AdamAkhlaq/womm/internal/cli"
)

func main() {
	os.Exit(cli.Main(context.Background(), os.Args[1:], cli.System()))
}
