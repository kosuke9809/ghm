package main

import (
	"context"
	"os"

	"github.com/kosuke9809/ghm/internal/commands"
	"github.com/kosuke9809/ghm/internal/events"
	"github.com/kosuke9809/ghm/internal/output"
)

var version = "dev"

func main() {
	os.Exit(int(commands.Run(context.Background(), output.System(), os.Args[1:], commands.Config{Version: version, Listen: events.Listen})))
}
