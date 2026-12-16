package main

import (
	"os"

	"github.com/mudssky/agent-repos/internal/cli"
)

// version is overridden at release build time via -ldflags "-X main.version=vX.Y.Z".
var version = "dev"

func main() {
	os.Exit(cli.Execute(version))
}
