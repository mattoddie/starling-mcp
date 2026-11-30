// Command starling-mcp is a Model Context Protocol server for Starling Bank.
//
//	starling-mcp              serve MCP (stdio, or Streamable HTTP with MCP_TRANSPORT=http)
//	starling-mcp healthcheck  check the HTTP server is up (for Docker HEALTHCHECK)
//	starling-mcp version      print the version
package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/mattoddie/starling-mcp/internal/config"
	"github.com/mattoddie/starling-mcp/internal/httpserver"
	"github.com/mattoddie/starling-mcp/internal/tools"
)

func main() {
	// Logs go to stderr: stdout is the MCP channel in stdio mode.
	log.SetFlags(0)
	log.SetOutput(os.Stderr)
	cmd := "serve"
	if len(os.Args) > 1 {
		cmd = os.Args[1]
	}
	var err error
	switch cmd {
	case "serve":
		err = serve()
	case "healthcheck":
		err = healthcheck()
	case "version", "--version", "-v":
		fmt.Println(tools.Version)
	case "help", "--help", "-h":
		fmt.Print(usage)
	default:
		err = fmt.Errorf("unknown command %q\n\n%s", cmd, usage)
	}
	if err != nil {
		log.Printf("starling-mcp: %v", err)
		os.Exit(1)
	}
}

const usage = `Usage: starling-mcp [command]

Commands:
  serve        Serve MCP (default). stdio, or Streamable HTTP with MCP_TRANSPORT=http
  healthcheck  Exit 0 if the HTTP server answers /health (for Docker HEALTHCHECK)
  version      Print the version

Configuration is by environment variable; see https://starling-mcp.mattoddie.dev/docs/configuration/
`

func serve() error {
	cfg, err := config.Load(config.OSEnv())
	if err != nil {
		return err
	}
	log.Printf("starling-mcp %s: %s, read-only, toolsets %d, transport %s", tools.Version, cfg.Starling.APIURL, len(cfg.Tools.Toolsets), cfg.Transport)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	holders := tools.NewHolders(cfg.Starling)
	// A token that can do more than read is worth a warning, never a failure,
	// and the check never delays the server starting.
	go func() {
		checkCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		for _, w := range holders.CheckScopes(checkCtx) {
			log.Print("starling-mcp: WARNING: ", holders.Redact(w))
		}
	}()
	server := tools.NewServer(holders, cfg.Tools, nil)
	if cfg.Transport == "stdio" {
		err := server.Run(ctx, &mcp.StdioTransport{})
		if errors.Is(err, context.Canceled) {
			return nil
		}
		return err
	}
	// No WriteTimeout: a tool call that pages through months of transactions can take a while.
	srv := &http.Server{
		Addr:              httpserver.Addr(cfg.HTTP),
		Handler:           httpserver.Handler(cfg.HTTP, server),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       60 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
	go func() {
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdown)
	}()
	return httpserver.Serve(srv, cfg.HTTP)
}

func healthcheck() error {
	url, err := config.HealthcheckURL(config.OSEnv())
	if err != nil || url == "" {
		return err
	}
	c := &http.Client{Timeout: 3 * time.Second}
	resp, err := c.Get(url)
	if err != nil {
		return err
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("health check returned %s", resp.Status)
	}
	return nil
}
