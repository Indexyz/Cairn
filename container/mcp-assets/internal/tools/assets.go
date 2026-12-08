// Package tools exposes the project asset graph as MCP tools.
package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/Indexyz/Cairn/container/mcp-assets/internal/cairn"
	"github.com/Indexyz/Cairn/container/mcp-assets/internal/mcp"
)

// Kinds is the accepted asset kind list, widest scope first.
var Kinds = []string{"root_domain", "subdomain", "ip", "service", "app", "endpoint"}

// Assets implements the asset tool surface on top of the Cairn API client.
type Assets struct {
	Client *cairn.Client
}

type upsertArgs struct {
	Kind     *string           `json:"kind"`
	Value    *string           `json:"value"`
	ParentID *string           `json:"parent_id"`
	Attrs    map[string]string `json:"attrs"`
}

type listArgs struct {
	Kind     string `json:"kind"`
	Coverage string `json:"coverage"`
	Query    string `json:"query"`
	Limit    int    `json:"limit"`
}

type getArgs struct {
	AssetID *string `json:"asset_id"`
}

// Tools returns the tool catalogue handed to the agent.
func (assets *Assets) Tools() []mcp.Tool {
	return []mcp.Tool{
		{
			Name: "asset_upsert",
			Description: "Register or refresh one asset you observed in the target environment (a domain, host, IP, " +
				"service, application or endpoint). The server deduplicates by kind and value, infers the parent " +
				"asset and anchors the asset to the intent you are executing. Call it as soon as an observation is " +
				"confirmed, not only in your final answer.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"kind": map[string]any{
						"type":        "string",
						"enum":        Kinds,
						"description": "Asset kind: root_domain, subdomain, ip, service (host:port), app or endpoint (URL or path).",
					},
					"value": map[string]any{
						"type":        "string",
						"description": "The observed value, e.g. example.com, 10.0.0.5, 10.0.0.5:443 or https://example.com/login.",
					},
					"parent_id": map[string]any{
						"type":        "string",
						"description": "Optional id of the containing asset. Omit it and the server infers the parent.",
					},
					"attrs": map[string]any{
						"type":                 "object",
						"additionalProperties": map[string]any{"type": "string"},
						"description":          "Optional short facts, e.g. {\"banner\": \"nginx/1.25\", \"port\": \"443\"}.",
					},
				},
				"required":             []string{"kind", "value"},
				"additionalProperties": false,
			},
		},
		{
			Name: "asset_list",
			Description: "List the assets of this project with their coverage state. Use coverage=\"untested\" to find " +
				"assets no intent has touched yet, and coverage=\"tested\" for assets with concluded intents.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"kind":     map[string]any{"type": "string", "enum": Kinds, "description": "Restrict to one kind."},
					"coverage": map[string]any{"type": "string", "enum": []string{"all", "untested", "in_progress", "tested"}, "description": "Restrict to one coverage state."},
					"query":    map[string]any{"type": "string", "description": "Case-insensitive substring of the value or kind."},
					"limit":    map[string]any{"type": "integer", "minimum": 1, "maximum": 200, "description": "Maximum rows to return."},
				},
				"additionalProperties": false,
			},
		},
		{
			Name:        "asset_get",
			Description: "Read one asset with the intents and facts anchored to it.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"asset_id": map[string]any{"type": "string", "description": "Asset id such as a001."},
				},
				"required":             []string{"asset_id"},
				"additionalProperties": false,
			},
		},
	}
}

// Call runs one tool. Argument problems and API failures come back as tool
// errors so the agent can correct itself instead of losing the session.
func (assets *Assets) Call(ctx context.Context, name string, arguments json.RawMessage) (mcp.ToolCallResult, error) {
	switch name {
	case "asset_upsert":
		return assets.upsert(ctx, arguments)
	case "asset_list":
		return assets.list(ctx, arguments)
	case "asset_get":
		return assets.get(ctx, arguments)
	default:
		return mcp.ToolCallResult{}, fmt.Errorf("unknown tool %q", name)
	}
}

func (assets *Assets) upsert(ctx context.Context, arguments json.RawMessage) (mcp.ToolCallResult, error) {
	args := upsertArgs{}
	if err := decode(arguments, &args); err != nil {
		return mcp.ErrorResult("invalid arguments: " + err.Error()), nil
	}
	if args.Kind == nil || args.Value == nil {
		return mcp.ErrorResult("kind and value are required"), nil
	}
	if !validKind(*args.Kind) {
		return mcp.ErrorResult("kind must be one of " + strings.Join(Kinds, ", ")), nil
	}
	if strings.TrimSpace(*args.Value) == "" {
		return mcp.ErrorResult("value must not be empty"), nil
	}
	raw, err := assets.Client.Upsert(ctx, cairn.UpsertRequest{
		Kind: *args.Kind, Value: *args.Value, ParentID: args.ParentID, Attrs: args.Attrs,
	})
	if err != nil {
		return mcp.ErrorResult(err.Error()), nil
	}
	return mcp.TextResult(pretty(raw)), nil
}

func (assets *Assets) list(ctx context.Context, arguments json.RawMessage) (mcp.ToolCallResult, error) {
	args := listArgs{}
	if err := decode(arguments, &args); err != nil {
		return mcp.ErrorResult("invalid arguments: " + err.Error()), nil
	}
	if args.Kind != "" && !validKind(args.Kind) {
		return mcp.ErrorResult("kind must be one of " + strings.Join(Kinds, ", ")), nil
	}
	switch args.Coverage {
	case "", "all", "untested", "in_progress", "tested":
	default:
		return mcp.ErrorResult("coverage must be all, untested, in_progress or tested"), nil
	}
	if args.Limit < 0 || args.Limit > 200 {
		return mcp.ErrorResult("limit must be between 1 and 200"), nil
	}
	raw, err := assets.Client.List(ctx, cairn.ListFilter{
		Kind: args.Kind, Coverage: args.Coverage, Query: args.Query, Limit: args.Limit,
	})
	if err != nil {
		return mcp.ErrorResult(err.Error()), nil
	}
	return mcp.TextResult(pretty(raw)), nil
}

func (assets *Assets) get(ctx context.Context, arguments json.RawMessage) (mcp.ToolCallResult, error) {
	args := getArgs{}
	if err := decode(arguments, &args); err != nil {
		return mcp.ErrorResult("invalid arguments: " + err.Error()), nil
	}
	if args.AssetID == nil || strings.TrimSpace(*args.AssetID) == "" {
		return mcp.ErrorResult("asset_id is required"), nil
	}
	raw, err := assets.Client.Get(ctx, strings.TrimSpace(*args.AssetID))
	if err != nil {
		return mcp.ErrorResult(err.Error()), nil
	}
	return mcp.TextResult(pretty(raw)), nil
}

func decode(arguments json.RawMessage, target any) error {
	if len(bytes.TrimSpace(arguments)) == 0 {
		return nil
	}
	decoder := json.NewDecoder(bytes.NewReader(arguments))
	decoder.DisallowUnknownFields()
	return decoder.Decode(target)
}

func validKind(kind string) bool {
	for _, known := range Kinds {
		if known == kind {
			return true
		}
	}
	return false
}

func pretty(raw json.RawMessage) string {
	var buffer bytes.Buffer
	if err := json.Indent(&buffer, raw, "", "  "); err != nil {
		return string(raw)
	}
	return buffer.String()
}
