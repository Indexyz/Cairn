package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"
)

type stubHandler struct {
	tools    []Tool
	lastCall string
	lastArgs string
	result   ToolCallResult
	err      error
}

func (stub *stubHandler) Tools() []Tool { return stub.tools }

func (stub *stubHandler) Call(_ context.Context, name string, arguments json.RawMessage) (ToolCallResult, error) {
	stub.lastCall = name
	stub.lastArgs = string(arguments)
	return stub.result, stub.err
}

func serve(t *testing.T, handler Handler, requests ...string) []map[string]any {
	t.Helper()
	server := &Server{Name: "cairn-assets", Version: "test", Instructions: "use it", Handler: handler}
	input := strings.Join(requests, "\n") + "\n"
	output := &bytes.Buffer{}
	if err := server.Serve(context.Background(), strings.NewReader(input), output); err != nil {
		t.Fatalf("serve: %v", err)
	}
	responses := []map[string]any{}
	for _, line := range strings.Split(strings.TrimSpace(output.String()), "\n") {
		if line == "" {
			continue
		}
		response := map[string]any{}
		if err := json.Unmarshal([]byte(line), &response); err != nil {
			t.Fatalf("decode %q: %v", line, err)
		}
		responses = append(responses, response)
	}
	return responses
}

func TestServeInitializeListAndCall(t *testing.T) {
	handler := &stubHandler{
		tools:  []Tool{{Name: "asset_list", Description: "list", InputSchema: map[string]any{"type": "object"}}},
		result: TextResult(`{"assets":[]}`),
	}
	responses := serve(t, handler,
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05"}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"asset_list","arguments":{"kind":"ip"}}}`,
	)
	if len(responses) != 3 {
		t.Fatalf("expected 3 responses (notification is silent), got %d: %v", len(responses), responses)
	}
	result := responses[0]["result"].(map[string]any)
	if result["protocolVersion"] != "2024-11-05" {
		t.Fatalf("protocol version not echoed: %v", result)
	}
	if result["serverInfo"].(map[string]any)["name"] != "cairn-assets" {
		t.Fatalf("serverInfo = %v", result["serverInfo"])
	}
	tools := responses[1]["result"].(map[string]any)["tools"].([]any)
	if len(tools) != 1 || tools[0].(map[string]any)["name"] != "asset_list" {
		t.Fatalf("tools = %v", tools)
	}
	content := responses[2]["result"].(map[string]any)["content"].([]any)
	if content[0].(map[string]any)["text"] != `{"assets":[]}` {
		t.Fatalf("content = %v", content)
	}
	if handler.lastCall != "asset_list" || handler.lastArgs != `{"kind":"ip"}` {
		t.Fatalf("handler saw %q %q", handler.lastCall, handler.lastArgs)
	}
}

func TestServeUnknownProtocolFallsBackAndUnknownMethodErrors(t *testing.T) {
	handler := &stubHandler{tools: []Tool{}}
	responses := serve(t, handler,
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"1999-01-01"}}`,
		`{"jsonrpc":"2.0","id":2,"method":"resources/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"nope","arguments":{}}}`,
	)
	if got := responses[0]["result"].(map[string]any)["protocolVersion"]; got != DefaultProtocolVersion {
		t.Fatalf("fallback version = %v", got)
	}
	for _, index := range []int{1, 2} {
		errorObject, ok := responses[index]["error"].(map[string]any)
		if !ok {
			t.Fatalf("response %d = %v", index, responses[index])
		}
		if index == 1 && errorObject["code"] != float64(CodeMethodNotFound) {
			t.Fatalf("unknown method code = %v", errorObject)
		}
		if index == 2 && errorObject["code"] != float64(CodeInvalidParams) {
			t.Fatalf("unknown tool code = %v", errorObject)
		}
	}
}

func TestServeReportsMalformedFrame(t *testing.T) {
	server := &Server{Name: "cairn-assets", Version: "test", Handler: &stubHandler{}}
	output := &bytes.Buffer{}
	if err := server.Serve(context.Background(), strings.NewReader("{not json\n"), output); err == nil {
		t.Fatal("expected a decode error")
	}
	if !strings.Contains(output.String(), "invalid JSON") {
		t.Fatalf("output = %q", output.String())
	}
}
