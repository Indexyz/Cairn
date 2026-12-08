package tools

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Indexyz/Cairn/container/mcp-assets/internal/cairn"
	"github.com/Indexyz/Cairn/container/mcp-assets/internal/mcp"
)

type recordedRequest struct {
	method string
	path   string
	query  string
	auth   string
	body   map[string]any
}

func newTestAssets(t *testing.T, handler func(http.ResponseWriter, *http.Request)) (*Assets, *[]recordedRequest) {
	t.Helper()
	recorded := &[]recordedRequest{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		record := recordedRequest{method: r.Method, path: r.URL.Path, query: r.URL.RawQuery, auth: r.Header.Get("Authorization")}
		if r.Body != nil {
			_ = json.NewDecoder(r.Body).Decode(&record.body)
		}
		*recorded = append(*recorded, record)
		handler(w, r)
	}))
	t.Cleanup(server.Close)
	return &Assets{Client: cairn.New(server.URL, "proj_001", "tok", "explorer", "i001")}, recorded
}

func callText(t *testing.T, result mcp.ToolCallResult) string {
	t.Helper()
	if len(result.Content) != 1 {
		t.Fatalf("content = %v", result.Content)
	}
	return result.Content[0].Text
}

func TestUpsertSendsObservationAndBearerToken(t *testing.T) {
	assets, recorded := newTestAssets(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"id":"a001","kind":"subdomain","value":"a.example.com","coverage":"untested"}`))
	})
	result, err := assets.Call(context.Background(), "asset_upsert",
		json.RawMessage(`{"kind":"subdomain","value":"a.example.com","attrs":{"banner":"nginx"}}`))
	if err != nil {
		t.Fatalf("call: %v", err)
	}
	if result.IsError {
		t.Fatalf("unexpected tool error: %v", result)
	}
	if !strings.Contains(callText(t, result), `"id": "a001"`) {
		t.Fatalf("result text = %q", callText(t, result))
	}
	if len(*recorded) != 1 {
		t.Fatalf("requests = %v", *recorded)
	}
	request := (*recorded)[0]
	if request.method != http.MethodPost || request.path != "/api/projects/proj_001/assets" {
		t.Fatalf("request = %+v", request)
	}
	if request.auth != "Bearer tok" {
		t.Fatalf("auth = %q", request.auth)
	}
	if request.body["kind"] != "subdomain" || request.body["value"] != "a.example.com" {
		t.Fatalf("body = %v", request.body)
	}
}

func TestListPassesFilters(t *testing.T) {
	assets, recorded := newTestAssets(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"assets":[],"coverage":{"total":0}}`))
	})
	if _, err := assets.Call(context.Background(), "asset_list",
		json.RawMessage(`{"coverage":"untested","limit":20}`)); err != nil {
		t.Fatalf("call: %v", err)
	}
	request := (*recorded)[0]
	if request.method != http.MethodGet || !strings.Contains(request.query, "coverage=untested") || !strings.Contains(request.query, "limit=20") {
		t.Fatalf("request = %+v", request)
	}
}

func TestInvalidArgumentsBecomeToolErrors(t *testing.T) {
	assets, recorded := newTestAssets(t, func(w http.ResponseWriter, r *http.Request) {
		t.Fatal("server must not be called")
	})
	cases := []struct {
		name string
		args string
	}{
		{"asset_upsert", `{"kind":"server","value":"x"}`},
		{"asset_upsert", `{"kind":"ip"}`},
		{"asset_upsert", `{"kind":"ip","value":"1.1.1.1","bogus":true}`},
		{"asset_list", `{"coverage":"maybe"}`},
		{"asset_get", `{}`},
	}
	for _, testCase := range cases {
		result, err := assets.Call(context.Background(), testCase.name, json.RawMessage(testCase.args))
		if err != nil {
			t.Fatalf("%s %s: %v", testCase.name, testCase.args, err)
		}
		if !result.IsError {
			t.Fatalf("%s %s should be a tool error: %v", testCase.name, testCase.args, result)
		}
	}
	if len(*recorded) != 0 {
		t.Fatalf("invalid arguments reached the server: %v", *recorded)
	}
}

func TestAPIFailureBecomesToolError(t *testing.T) {
	assets, _ := newTestAssets(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"detail":"Asset not found"}`))
	})
	result, err := assets.Call(context.Background(), "asset_get", json.RawMessage(`{"asset_id":"a404"}`))
	if err != nil {
		t.Fatalf("call: %v", err)
	}
	if !result.IsError || !strings.Contains(callText(t, result), "Asset not found") {
		t.Fatalf("result = %v", result)
	}
}

func TestToolCatalogueIsStable(t *testing.T) {
	assets := &Assets{}
	names := []string{}
	for _, tool := range assets.Tools() {
		names = append(names, tool.Name)
		if tool.InputSchema["type"] != "object" {
			t.Fatalf("tool %s schema = %v", tool.Name, tool.InputSchema)
		}
	}
	if strings.Join(names, ",") != "asset_upsert,asset_list,asset_get" {
		t.Fatalf("tools = %v", names)
	}
}
