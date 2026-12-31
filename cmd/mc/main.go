// Command mc is the media-curator executable.
package main

import (
	"os"

	"github.com/markmybytes/media-curator/internal/cli"
)

// version is stamped at build time with -ldflags "-X main.version=...".
var version = "dev"

func main() {
	os.Exit(cli.Execute(version))
}
