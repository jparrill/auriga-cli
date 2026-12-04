package main

import (
	"os"

	"github.com/jparrill/auriga-cli/internal/cli"
	"github.com/jparrill/auriga-cli/internal/ui"
)

func main() {
	if err := cli.NewRootCmd().Execute(); err != nil {
		_ = ui.Message(os.Stderr, "Error", err.Error())
		os.Exit(1)
	}
}
