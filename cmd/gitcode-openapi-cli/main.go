package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/karanocave/gitcode-openapi-cli/internal/app"
	"github.com/karanocave/gitcode-openapi-cli/internal/catalog"
)

var version = "dev"

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	spec, err := catalog.Embedded()
	if err == nil {
		err = app.New(spec, version).ExecuteContext(ctx)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "gitcode-openapi-cli:", err)
		os.Exit(1)
	}
}
