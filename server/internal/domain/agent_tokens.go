package domain

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"time"
)

// AgentTokenTTL bounds how long one task's asset token stays usable. Every task
// mints a fresh token, so the window only has to outlive a single worker run.
const AgentTokenTTL = 6 * time.Hour

// AgentToken scopes the asset tools of one agent run to a project lease.
type AgentToken struct {
	Token     string
	ProjectID string
	IntentID  *string
	Worker    string
	CreatedAt string
	ExpiresAt string
}

// Unauthorized builds a 401.
func Unauthorized(detail string) *HTTPError { return &HTTPError{Status: 401, Detail: detail} }

// MintAgentToken issues a token for a worker that currently holds a lease.
func MintAgentToken(ctx context.Context, conn *sql.Conn, projectID string, intentID *string, worker string) (*AgentToken, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	token := &AgentToken{
		Token:     hex.EncodeToString(raw),
		ProjectID: projectID,
		IntentID:  intentID,
		Worker:    worker,
		CreatedAt: now.Format("2006-01-02T15:04:05Z"),
		ExpiresAt: now.Add(AgentTokenTTL).Format("2006-01-02T15:04:05Z"),
	}
	if _, err := conn.ExecContext(ctx, "DELETE FROM agent_tokens WHERE expires_at < ?", token.CreatedAt); err != nil {
		return nil, err
	}
	if _, err := conn.ExecContext(ctx,
		"INSERT INTO agent_tokens (token, project_id, intent_id, worker, created_at, expires_at) VALUES (?, ?, ?, ?, ?, ?)",
		token.Token, token.ProjectID, token.IntentID, token.Worker, token.CreatedAt, token.ExpiresAt); err != nil {
		return nil, err
	}
	return token, nil
}

// ResolveAgentToken loads a live token, rejecting unknown and expired values.
func ResolveAgentToken(ctx context.Context, conn *sql.Conn, raw string) (*AgentToken, error) {
	token := &AgentToken{}
	var intentID sql.NullString
	err := conn.QueryRowContext(ctx,
		"SELECT token, project_id, intent_id, worker, created_at, expires_at FROM agent_tokens WHERE token = ?", raw).
		Scan(&token.Token, &token.ProjectID, &intentID, &token.Worker, &token.CreatedAt, &token.ExpiresAt)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, Unauthorized("Invalid agent token")
		}
		return nil, err
	}
	if intentID.Valid {
		value := intentID.String
		token.IntentID = &value
	}
	if token.ExpiresAt < UtcNow() {
		return nil, Unauthorized("Agent token expired")
	}
	return token, nil
}
