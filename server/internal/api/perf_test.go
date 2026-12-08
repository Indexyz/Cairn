package api

import (
	"compress/gzip"
	"io"
	"net/http"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestRenderYAMLRoundTripsTrickyStrings(t *testing.T) {
	harness := newTestApp(t)
	trickyTitle := `Project: "alpha" #1 [test]`
	trickyOrigin := "line1\nline2: with colon & \"quotes\" and \\backslash\\"
	trickyGoal := "true"
	trickyHint := "  leading and trailing spaces: 123  "

	status, created := harness.json(t, http.MethodPost, "/projects", map[string]any{
		"title":  trickyTitle,
		"origin": trickyOrigin,
		"goal":   trickyGoal,
		"hints":  []map[string]string{{"content": trickyHint, "creator": "null"}},
	})
	if status != http.StatusCreated {
		t.Fatalf("create status=%d payload=%v", status, created)
	}
	projectID := created["project"].(map[string]any)["id"].(string)

	status, intentPayload := harness.json(t, http.MethodPost, "/projects/"+projectID+"/intents", map[string]any{
		"from":        []string{"origin"},
		"description": "12345 - check: #hash & 'single' and \ttab",
		"creator":     "yes",
		"worker":      nil,
	})
	if status != http.StatusCreated {
		t.Fatalf("intent status=%d payload=%v", status, intentPayload)
	}

	status, rawYAML := harness.request(t, http.MethodGet, "/projects/"+projectID+"/export?format=yaml", nil)
	if status != http.StatusOK {
		t.Fatalf("export status=%d body=%s", status, rawYAML)
	}

	var doc exportDocument
	if err := yaml.Unmarshal(rawYAML, &doc); err != nil {
		t.Fatalf("unmarshal yaml: %v\n%s", err, rawYAML)
	}
	if doc.Project.Title != trickyTitle {
		t.Fatalf("title = %q, want %q", doc.Project.Title, trickyTitle)
	}
	if doc.Project.Origin != trickyOrigin {
		t.Fatalf("origin = %q, want %q", doc.Project.Origin, trickyOrigin)
	}
	if doc.Project.Goal != trickyGoal {
		t.Fatalf("goal = %q, want %q", doc.Project.Goal, trickyGoal)
	}
	if len(doc.Hints) != 1 || doc.Hints[0].Content != "leading and trailing spaces: 123" || doc.Hints[0].Creator != "null" {
		t.Fatalf("hints = %+v", doc.Hints)
	}
	if len(doc.Intents) != 1 || doc.Intents[0].Description != "12345 - check: #hash & 'single' and \ttab" || doc.Intents[0].Creator != "yes" {
		t.Fatalf("intents = %+v", doc.Intents)
	}
}

func TestResponseCacheInvalidatesOnWriteAndLeaseExpiry(t *testing.T) {
	harness := newTestApp(t)
	projectID := harness.createProject(t)

	// Warm caches for listProjects, getProject, getLoad.
	status, _ := harness.request(t, http.MethodGet, "/projects", nil)
	if status != http.StatusOK {
		t.Fatalf("list status=%d", status)
	}
	status, detail1 := harness.json(t, http.MethodGet, "/projects/"+projectID, nil)
	if status != http.StatusOK || detail1["project"].(map[string]any)["title"] != "test" {
		t.Fatalf("get1 status=%d detail=%v", status, detail1)
	}

	// Mutate title and ensure cache invalidates immediately.
	status, _ = harness.json(t, http.MethodPut, "/projects/"+projectID+"/title", map[string]any{"title": "renamed"})
	if status != http.StatusOK {
		t.Fatalf("rename status=%d", status)
	}
	status, detail2 := harness.json(t, http.MethodGet, "/projects/"+projectID, nil)
	if status != http.StatusOK || detail2["project"].(map[string]any)["title"] != "renamed" {
		t.Fatalf("get2 status=%d detail=%v", status, detail2)
	}

	// Claim an intent, warm cache, expire its heartbeat via SQL, and verify expiry is observed.
	status, intent := harness.json(t, http.MethodPost, "/projects/"+projectID+"/intents", map[string]any{
		"from": []string{"origin"}, "description": "step", "creator": "w", "worker": "w",
	})
	if status != http.StatusCreated {
		t.Fatalf("create intent status=%d", status)
	}
	intentID := intent["id"].(string)
	_, load1 := harness.json(t, http.MethodGet, "/load", nil)
	if load1["running_tasks"] != float64(1) {
		t.Fatalf("load1 = %v", load1)
	}
	harness.sqlExec(t, "UPDATE intents SET last_heartbeat_at = '2000-01-01T00:00:00Z' WHERE id = ? AND project_id = ?", intentID, projectID)
	_, load2 := harness.json(t, http.MethodGet, "/load", nil)
	if load2["running_tasks"] != float64(0) {
		t.Fatalf("load2 after expiry = %v", load2)
	}
}

func TestGzipMiddlewareCompressesJSON(t *testing.T) {
	harness := newTestApp(t)
	harness.createProject(t)

	req, err := http.NewRequest(http.MethodGet, harness.server.URL+"/api/projects", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Accept-Encoding", "gzip")
	client := &http.Client{Transport: &http.Transport{DisableCompression: true}}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	if resp.Header.Get("Content-Encoding") != "gzip" {
		t.Fatalf("Content-Encoding = %q, want gzip", resp.Header.Get("Content-Encoding"))
	}
	gz, err := gzip.NewReader(resp.Body)
	if err != nil {
		t.Fatalf("gzip reader: %v", err)
	}
	defer gz.Close()
	body, err := io.ReadAll(gz)
	if err != nil {
		t.Fatalf("read gzip: %v", err)
	}
	if len(body) == 0 || body[0] != '[' {
		t.Fatalf("unexpected decoded body: %s", body)
	}
}
