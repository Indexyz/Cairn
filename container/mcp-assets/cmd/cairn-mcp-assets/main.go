// Command cairn-mcp-assets exposes the Cairn project asset graph to an agent
// over MCP stdio. The dispatcher starts it inside the worker container with the
// per-task environment; it never writes anything but JSON-RPC to stdout.
package main

import (
	"context"
	"fmt"
	"os"
	"strings"

	"github.com/Indexyz/Cairn/container/mcp-assets/internal/cairn"
	"github.com/Indexyz/Cairn/container/mcp-assets/internal/mcp"
	"github.com/Indexyz/Cairn/container/mcp-assets/internal/tools"
)

const version = "0.1.0"

const instructions = `Asset tools for the Cairn project graph.

Register every target you confirm with asset_upsert while you work, so the planner
can see which assets exist and which ones no intent has covered yet. Use
asset_list with coverage="untested" to find uncovered assets before you pick a
direction, and asset_get to read what is already known about one asset.`

func main() {
	baseURL := strings.TrimSpace(os.Getenv("CAIRN_SERVER_URL"))
	projectID := strings.TrimSpace(os.Getenv("CAIRN_PROJECT_ID"))
	token := strings.TrimSpace(os.Getenv("CAIRN_TOKEN"))
	if baseURL == "" || projectID == "" || token == "" {
		fmt.Fprintln(os.Stderr, "cairn-mcp-assets: CAIRN_SERVER_URL, CAIRN_PROJECT_ID and CAIRN_TOKEN are required")
		os.Exit(1)
	}
	client := cairn.New(baseURL, projectID, token,
		strings.TrimSpace(os.Getenv("CAIRN_WORKER")), strings.TrimSpace(os.Getenv("CAIRN_INTENT_ID")))
	server := &mcp.Server{
		Name:         "cairn-assets",
		Version:      version,
		Instructions: instructions,
		Handler:      &tools.Assets{Client: client},
	}
	if err := server.Serve(context.Background(), os.Stdin, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "cairn-mcp-assets:", err)
		os.Exit(1)
	}
}
