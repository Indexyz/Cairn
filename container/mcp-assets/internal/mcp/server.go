// Package mcp implements the stdio half of the Model Context Protocol: newline
// delimited JSON-RPC 2.0 on stdin/stdout, with tools as the only capability.
package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
)

// JSON-RPC error codes used by this server.
const (
	CodeParseError     = -32700
	CodeInvalidRequest = -32600
	CodeMethodNotFound = -32601
	CodeInvalidParams  = -32602
	CodeInternalError  = -32603
)

// SupportedProtocolVersions are the MCP revisions this server answers to.
var SupportedProtocolVersions = []string{"2025-06-18", "2025-03-26", "2024-11-05"}

// DefaultProtocolVersion is offered when a client asks for something unknown.
const DefaultProtocolVersion = "2025-06-18"

// Request is one incoming JSON-RPC message.
type Request struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

// Response is one outgoing JSON-RPC message.
type Response struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Result  any             `json:"result,omitempty"`
	Error   *Error          `json:"error,omitempty"`
}

// Error is a JSON-RPC error object.
type Error struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// Tool describes one callable tool.
type Tool struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
}

// Content is one result block; this server only emits text.
type Content struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

// ToolCallResult is the payload of a tools/call response.
type ToolCallResult struct {
	Content []Content `json:"content"`
	IsError bool      `json:"isError,omitempty"`
}

// TextResult wraps plain text as a successful tool result.
func TextResult(text string) ToolCallResult {
	return ToolCallResult{Content: []Content{{Type: "text", Text: text}}}
}

// ErrorResult wraps a tool level failure; the model sees it as data, not a crash.
func ErrorResult(text string) ToolCallResult {
	return ToolCallResult{Content: []Content{{Type: "text", Text: text}}, IsError: true}
}

// Handler exposes the tool surface of one server.
type Handler interface {
	Tools() []Tool
	Call(ctx context.Context, name string, arguments json.RawMessage) (ToolCallResult, error)
}

// Server serves MCP over a reader/writer pair.
type Server struct {
	Name         string
	Version      string
	Instructions string
	Handler      Handler
}

type initializeParams struct {
	ProtocolVersion string `json:"protocolVersion"`
}

type toolCallParams struct {
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments"`
}

// Serve reads requests until the input ends. Notifications (messages without an
// id) never get a response.
func (server *Server) Serve(ctx context.Context, in io.Reader, out io.Writer) error {
	decoder := json.NewDecoder(bufio.NewReader(in))
	encoder := json.NewEncoder(out)
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		var request Request
		if err := decoder.Decode(&request); err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			// A malformed frame cannot be attributed to an id; report and stop.
			_ = encoder.Encode(Response{JSONRPC: "2.0", Error: &Error{Code: CodeParseError, Message: "invalid JSON: " + err.Error()}})
			return err
		}
		if len(request.ID) == 0 || string(request.ID) == "null" {
			continue
		}
		response := server.dispatch(ctx, request)
		response.JSONRPC = "2.0"
		response.ID = request.ID
		if err := encoder.Encode(response); err != nil {
			return err
		}
	}
}

func (server *Server) dispatch(ctx context.Context, request Request) Response {
	switch request.Method {
	case "initialize":
		return server.initialize(request.Params)
	case "ping":
		return Response{Result: map[string]any{}}
	case "tools/list":
		return Response{Result: map[string]any{"tools": server.Handler.Tools()}}
	case "tools/call":
		return server.callTool(ctx, request.Params)
	default:
		return Response{Error: &Error{Code: CodeMethodNotFound, Message: "method not found: " + request.Method}}
	}
}

func (server *Server) initialize(raw json.RawMessage) Response {
	params := initializeParams{}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &params); err != nil {
			return Response{Error: &Error{Code: CodeInvalidParams, Message: "invalid initialize params"}}
		}
	}
	version := DefaultProtocolVersion
	for _, supported := range SupportedProtocolVersions {
		if supported == params.ProtocolVersion {
			version = supported
			break
		}
	}
	result := map[string]any{
		"protocolVersion": version,
		"capabilities":    map[string]any{"tools": map[string]any{"listChanged": false}},
		"serverInfo":      map[string]any{"name": server.Name, "version": server.Version},
	}
	if strings.TrimSpace(server.Instructions) != "" {
		result["instructions"] = server.Instructions
	}
	return Response{Result: result}
}

func (server *Server) callTool(ctx context.Context, raw json.RawMessage) Response {
	params := toolCallParams{}
	if err := json.Unmarshal(raw, &params); err != nil {
		return Response{Error: &Error{Code: CodeInvalidParams, Message: "invalid tools/call params"}}
	}
	known := false
	for _, tool := range server.Handler.Tools() {
		if tool.Name == params.Name {
			known = true
			break
		}
	}
	if !known {
		return Response{Error: &Error{Code: CodeInvalidParams, Message: fmt.Sprintf("unknown tool %q", params.Name)}}
	}
	result, err := server.Handler.Call(ctx, params.Name, params.Arguments)
	if err != nil {
		return Response{Error: &Error{Code: CodeInternalError, Message: err.Error()}}
	}
	return Response{Result: result}
}
