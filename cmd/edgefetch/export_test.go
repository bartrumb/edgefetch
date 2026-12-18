package main

import (
	"context"
	"io"
	"os"
)

func parseRuntimeModes(args []string, envMode, haOptionsPath string) (runtimeModes, error) {
	modes, _, err := parseRuntimeModesWithAddon(args, envMode, haOptionsPath)
	return modes, err
}

func resolveRuntimeModes(args []string, envMode, haOptionsPath string) runtimeModes {
	m, err := parseRuntimeModes(args, envMode, haOptionsPath)
	if err != nil {
		return runtimeModes{}
	}
	return m
}

func shouldRunAgent(args []string, envMode, haOptionsPath string) bool {
	m := resolveRuntimeModes(args, envMode, haOptionsPath)
	return m.agent && !m.hub && !m.server && !m.mcp
}

func runInstallMCP(args []string, stdout, stderr io.Writer) int {
	return runInstallMCPWithDeps(args, nil, stdout, stderr, cliDeps{getenv: os.Getenv})
}

// runServeMode starts a local loopback Firecrawl-compatible + EdgeFetch HTTP server (`edgefetch serve [--port=3002]`).
// Unlike `firecrawl-local` (which disables private-network SSRF protection by default in local MCP mode), EdgeFetch
// enforces public-only dial-time SSRF protection by default unless `--allow-private` is explicitly passed.
func runServeMode(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	return runServeModeWithDeps(ctx, args, stdout, stderr, cliDeps{getenv: os.Getenv})
}
