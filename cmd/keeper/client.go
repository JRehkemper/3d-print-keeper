package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/jrehkemper/3d-print-keeper/internal/client"
)

// clientCmd implements "keeper client [--port PORT] [--dir DIR]"
// (issue 40): the localhost download helper. It runs the client's HTTP
// server — bound to 127.0.0.1 by construction, never 0.0.0.0 — which
// fetches URLs the operator's browser or curl hands it (typically the
// server's /api/v1/files/{id}/download endpoint) and saves them under
// DIR, so files land directly in, say, a slicer's inbox instead of the
// browser's download folder. No database is involved; the only
// filesystem touch is the save directory.
func clientCmd(ctx context.Context, args []string) error {
	port, dir, err := parseClientArgs(args)
	if err != nil {
		return fmt.Errorf("keeper client: %w", err)
	}

	c, err := client.New(dir)
	if err != nil {
		return fmt.Errorf("keeper client: %w", err)
	}

	return c.ListenAndServe(ctx, port)
}

// parseClientArgs parses "keeper client" arguments: optional --port N
// and --dir DIR, in any order (issue 40). Flags win over the
// KEEPER_CLIENT_PORT / KEEPER_CLIENT_DIR environment, which win over
// the defaults — port 7788, directory $HOME/Downloads (the fixed port
// is the discovery mechanism: a plain form in the web UI can point at
// it with no JavaScript). The port must be 1-65535; the directory must
// be non-empty (the client creates it and validates it is usable).
func parseClientArgs(args []string) (int, string, error) {
	const defaultPort = 7788

	port := defaultPort
	if env := os.Getenv("KEEPER_CLIENT_PORT"); env != "" {
		n, err := strconv.Atoi(env)
		if err != nil {
			return 0, "", fmt.Errorf("KEEPER_CLIENT_PORT: invalid port %q: %w", env, err)
		}
		if n < 1 || n > 65535 {
			return 0, "", fmt.Errorf("KEEPER_CLIENT_PORT: port must be between 1 and 65535, got %d", n)
		}
		port = n
	}

	dir := os.Getenv("KEEPER_CLIENT_DIR")

	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--port":
			if i+1 >= len(args) {
				return 0, "", errors.New("--port needs a port number")
			}
			n, err := strconv.Atoi(args[i+1])
			if err != nil {
				return 0, "", fmt.Errorf("--port: invalid port %q: %w", args[i+1], err)
			}
			if n < 1 || n > 65535 {
				return 0, "", fmt.Errorf("--port: port must be between 1 and 65535, got %d", n)
			}
			port = n
			i++
		case "--dir":
			if i+1 >= len(args) {
				return 0, "", errors.New("--dir needs a directory")
			}
			if strings.TrimSpace(args[i+1]) == "" {
				return 0, "", errors.New("--dir: directory must not be empty")
			}
			dir = args[i+1]
			i++
		default:
			return 0, "", fmt.Errorf("unexpected argument %q (usage: keeper client [--port N] [--dir DIR])", args[i])
		}
	}

	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return 0, "", fmt.Errorf("determine save directory: %w", err)
		}
		dir = filepath.Join(home, "Downloads")
	}
	return port, dir, nil
}
