package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"syscall"
)

func main() {
	checkConfig := flag.Bool("check-config", false, "validate gateway configuration and exit")
	flag.Parse()

	logger := log.New(os.Stderr, "", log.LstdFlags)

	cfg, err := LoadConfig(os.Getenv)
	if err != nil {
		fmt.Fprintf(os.Stderr, "wechat-auth-gateway: configuration error:\n%v\n", err)
		os.Exit(1)
	}

	if *checkConfig {
		logger.Printf("wechat-auth-gateway: config check passed (%s)", cfg.SafeSummary())
		return
	}

	srv, err := NewServer(cfg, &ServerOptions{Logger: logger})
	if err != nil {
		fmt.Fprintf(os.Stderr, "wechat-auth-gateway: initialization error: %v\n", err)
		os.Exit(1)
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	logger.Printf("wechat-auth-gateway: starting (%s)", cfg.SafeSummary())
	if err := srv.ListenAndServe(ctx); err != nil {
		fmt.Fprintf(os.Stderr, "wechat-auth-gateway: fatal error: %v\n", err)
		os.Exit(1)
	}
}
