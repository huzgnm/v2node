package cmd

import (
	"os"

	"github.com/spf13/cobra"
)

var command = &cobra.Command{
	Use: "v2node",
}

func Run() {
	if err := command.Execute(); err != nil {
		os.Exit(1)
	}
}
