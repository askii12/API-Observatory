package main

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"os"
	"time"

	"github.com/askii12/api-observatory/internal/config"
)

const healthcheckTimeout = 3 * time.Second

// healthcheckURL turns the server's listen address into the URL of its
// liveness endpoint on the loopback interface: ":8080" and "0.0.0.0:8080"
// listen on every interface, but the check must dial a concrete address.
func healthcheckURL(listenAddr string) (string, error) {
	host, port, err := net.SplitHostPort(listenAddr)
	if err != nil {
		return "", fmt.Errorf("parse listen address %q: %w", listenAddr, err)
	}

	switch host {
	case "", "0.0.0.0":
		host = "127.0.0.1"
	case "::":
		host = "::1"
	}

	return "http://" + net.JoinHostPort(host, port) + "/healthz", nil
}

// checkHealth requests url and fails unless the server answers 200.
//
// It backs the "api healthcheck" subcommand, which the Docker image uses as
// its HEALTHCHECK: the distroless image has no shell or curl to run one.
func checkHealth(ctx context.Context, url string) error {
	ctx, cancel := context.WithTimeout(ctx, healthcheckTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return fmt.Errorf("build health request: %w", err)
	}

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return fmt.Errorf("request %s: %w", url, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s returned status %d", url, resp.StatusCode)
	}

	return nil
}

// runHealthcheck checks the API configured by the environment. It reads the
// same configuration as the server, so it dials whatever HTTP_ADDR it uses.
func runHealthcheck() error {
	cfg, err := config.LoadAPI(os.Getenv)
	if err != nil {
		return err
	}

	url, err := healthcheckURL(cfg.HTTP.Addr)
	if err != nil {
		return err
	}

	return checkHealth(context.Background(), url)
}
