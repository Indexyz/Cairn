// Package cairn is the HTTP client the asset tools use to reach the Cairn server.
package cairn

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// APIError is a non-2xx answer from the server.
type APIError struct {
	Status int
	Detail string
}

func (err *APIError) Error() string {
	if err.Detail == "" {
		return fmt.Sprintf("cairn server returned %d", err.Status)
	}
	return fmt.Sprintf("cairn server returned %d: %s", err.Status, err.Detail)
}

// Client talks to one project's asset endpoints.
type Client struct {
	BaseURL   string
	ProjectID string
	Token     string
	Worker    string
	IntentID  string
	HTTP      *http.Client
}

// New builds a client with a bounded timeout.
func New(baseURL, projectID, token, worker, intentID string) *Client {
	return &Client{
		BaseURL:   strings.TrimRight(baseURL, "/"),
		ProjectID: projectID,
		Token:     token,
		Worker:    worker,
		IntentID:  intentID,
		HTTP:      &http.Client{Timeout: 20 * time.Second},
	}
}

// UpsertRequest is one asset observation submitted by an agent.
type UpsertRequest struct {
	Kind     string            `json:"kind"`
	Value    string            `json:"value"`
	ParentID *string           `json:"parent_id,omitempty"`
	Attrs    map[string]string `json:"attrs,omitempty"`
}

// ListFilter narrows an asset listing.
type ListFilter struct {
	Kind     string
	Coverage string
	Query    string
	Limit    int
}

// Upsert creates or refreshes one asset and returns the stored row.
func (client *Client) Upsert(ctx context.Context, request UpsertRequest) (json.RawMessage, error) {
	return client.do(ctx, http.MethodPost, "/api/projects/"+url.PathEscape(client.ProjectID)+"/assets", request)
}

// List returns the project assets with coverage counters.
func (client *Client) List(ctx context.Context, filter ListFilter) (json.RawMessage, error) {
	query := url.Values{}
	if filter.Kind != "" {
		query.Set("kind", filter.Kind)
	}
	if filter.Coverage != "" {
		query.Set("coverage", filter.Coverage)
	}
	if filter.Query != "" {
		query.Set("q", filter.Query)
	}
	if filter.Limit > 0 {
		query.Set("limit", fmt.Sprintf("%d", filter.Limit))
	}
	path := "/api/projects/" + url.PathEscape(client.ProjectID) + "/assets"
	if encoded := query.Encode(); encoded != "" {
		path += "?" + encoded
	}
	return client.do(ctx, http.MethodGet, path, nil)
}

// Get returns one asset with its anchors.
func (client *Client) Get(ctx context.Context, assetID string) (json.RawMessage, error) {
	return client.do(ctx, http.MethodGet,
		"/api/projects/"+url.PathEscape(client.ProjectID)+"/assets/"+url.PathEscape(assetID), nil)
}

func (client *Client) do(ctx context.Context, method, path string, body any) (json.RawMessage, error) {
	var reader io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		reader = bytes.NewReader(encoded)
	}
	request, err := http.NewRequestWithContext(ctx, method, client.BaseURL+path, reader)
	if err != nil {
		return nil, err
	}
	if body != nil {
		request.Header.Set("content-type", "application/json")
	}
	if client.Token != "" {
		request.Header.Set("Authorization", "Bearer "+client.Token)
	}
	response, err := client.HTTP.Do(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(response.Body, 4<<20))
	if err != nil {
		return nil, err
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return nil, &APIError{Status: response.StatusCode, Detail: detailOf(raw)}
	}
	return json.RawMessage(raw), nil
}

func detailOf(raw []byte) string {
	var payload struct {
		Detail json.RawMessage `json:"detail"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil || len(payload.Detail) == 0 {
		return strings.TrimSpace(string(raw))
	}
	var text string
	if err := json.Unmarshal(payload.Detail, &text); err == nil {
		return text
	}
	return string(payload.Detail)
}
