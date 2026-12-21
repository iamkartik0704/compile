package main

import (
	"context"
	"os"
	"os/signal"

	"compile-sidecar/internal/cirepro"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	os.Exit(cirepro.Run(ctx, os.Args[1:], os.Stdout, os.Stderr))
}
