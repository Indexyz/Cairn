package api

import (
	"context"
	"database/sql"
	"net/http"
	"strconv"
	"strings"

	"github.com/Indexyz/Cairn/server/internal/domain"
)

type assetListResponse struct {
	Assets   []domain.Asset       `json:"assets"`
	Coverage domain.AssetCoverage `json:"coverage"`
	Kinds    []string             `json:"kinds"`
	Filter   map[string]string    `json:"filter,omitempty"`
}

type agentTokenResponse struct {
	Token     string  `json:"token"`
	ProjectID string  `json:"project_id"`
	IntentID  *string `json:"intent_id"`
	Worker    string  `json:"worker"`
	ExpiresAt string  `json:"expires_at"`
}

// bearerToken extracts an `Authorization: Bearer <token>` value.
func bearerToken(r *http.Request) string {
	header := strings.TrimSpace(r.Header.Get("Authorization"))
	if len(header) > 7 && strings.EqualFold(header[:7], "Bearer ") {
		return strings.TrimSpace(header[7:])
	}
	return ""
}

// resolveAgentToken validates an optional bearer token and scopes it to the
// project. A request without a token stays on the trusted UI/dispatcher path.
func resolveAgentToken(ctx context.Context, conn *sql.Conn, r *http.Request, projectID string) (*domain.AgentToken, error) {
	raw := bearerToken(r)
	if raw == "" {
		return nil, nil
	}
	token, err := domain.ResolveAgentToken(ctx, conn, raw)
	if err != nil {
		return nil, err
	}
	if token.ProjectID != projectID {
		return nil, domain.Forbidden("Agent token is scoped to another project")
	}
	return token, nil
}

func (app *App) listAssets(w http.ResponseWriter, r *http.Request) error {
	projectID := r.PathValue("project")
	query := r.URL.Query()
	limit := 0
	if raw := strings.TrimSpace(query.Get("limit")); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 0 {
			return domain.BadRequest("limit must be a non-negative integer")
		}
		limit = parsed
	}
	filter := domain.AssetFilter{
		Kind:     query.Get("kind"),
		Coverage: query.Get("coverage"),
		Query:    query.Get("q"),
		Limit:    limit,
	}
	if filter.Kind != "" && !domain.IsAssetKind(filter.Kind) {
		return domain.BadRequest("kind must be one of " + strings.Join(domain.AssetKinds, ", "))
	}
	if filter.Coverage != "" && filter.Coverage != "all" &&
		filter.Coverage != domain.CoverageUntested && filter.Coverage != domain.CoverageInProgress && filter.Coverage != domain.CoverageTested {
		return domain.BadRequest("coverage must be all, untested, in_progress or tested")
	}
	return app.readOnly(w, r, func(ctx context.Context, conn *sql.Conn) (int, any, error) {
		if _, err := domain.GetProjectOr404(ctx, conn, projectID); err != nil {
			return 0, nil, err
		}
		if _, err := resolveAgentToken(ctx, conn, r, projectID); err != nil {
			return 0, nil, err
		}
		assets, err := domain.BuildAssets(ctx, conn, projectID)
		if err != nil {
			return 0, nil, err
		}
		return http.StatusOK, assetListResponse{
			Assets:   domain.FilterAssets(assets, filter),
			Coverage: domain.SummarizeAssetCoverage(assets),
			Kinds:    domain.AssetKinds,
		}, nil
	})
}

func (app *App) getAsset(w http.ResponseWriter, r *http.Request) error {
	projectID := r.PathValue("project")
	assetID := r.PathValue("asset")
	return app.readOnly(w, r, func(ctx context.Context, conn *sql.Conn) (int, any, error) {
		if _, err := domain.GetProjectOr404(ctx, conn, projectID); err != nil {
			return 0, nil, err
		}
		if _, err := resolveAgentToken(ctx, conn, r, projectID); err != nil {
			return 0, nil, err
		}
		asset, err := domain.GetAssetOr404(ctx, conn, projectID, assetID)
		if err != nil {
			return 0, nil, err
		}
		return http.StatusOK, asset, nil
	})
}

func (app *App) upsertAsset(w http.ResponseWriter, r *http.Request) error {
	var body domain.UpsertAssetRequest
	if err := decodeBody(r, &body); err != nil {
		return err
	}
	if validation := body.Validate(); validation != nil {
		return validation
	}
	projectID := r.PathValue("project")
	return app.tx(w, r, func(ctx context.Context, conn *sql.Conn) (int, any, error) {
		token, err := resolveAgentToken(ctx, conn, r, projectID)
		if err != nil {
			return 0, nil, err
		}
		if token != nil {
			if _, err := domain.CheckProjectRunnable(ctx, conn, projectID); err != nil {
				return 0, nil, err
			}
			// An agent may only anchor to the intent of its own lease.
			body.Source = token.Worker
			body.FactIDs = nil
			if token.IntentID != nil {
				body.IntentIDs = []string{*token.IntentID}
			} else {
				body.IntentIDs = nil
			}
		} else if _, err := domain.GetProjectOr404(ctx, conn, projectID); err != nil {
			return 0, nil, err
		}
		source := body.Source
		if source == "" {
			source = "ui"
		}
		asset, created, err := domain.UpsertAsset(ctx, conn, projectID, &body, source)
		if err != nil {
			return 0, nil, err
		}
		status := http.StatusOK
		if created {
			status = http.StatusCreated
		}
		return status, asset, nil
	})
}

func (app *App) deleteAsset(w http.ResponseWriter, r *http.Request) error {
	projectID := r.PathValue("project")
	assetID := r.PathValue("asset")
	return app.tx(w, r, func(ctx context.Context, conn *sql.Conn) (int, any, error) {
		if _, err := domain.GetProjectOr404(ctx, conn, projectID); err != nil {
			return 0, nil, err
		}
		token, err := resolveAgentToken(ctx, conn, r, projectID)
		if err != nil {
			return 0, nil, err
		}
		if token != nil {
			return 0, nil, domain.Forbidden("Agents cannot delete assets")
		}
		if err := domain.DeleteAsset(ctx, conn, projectID, assetID); err != nil {
			return 0, nil, err
		}
		return http.StatusNoContent, nil, nil
	})
}

func (app *App) mintIntentAgentToken(w http.ResponseWriter, r *http.Request) error {
	var body domain.HeartbeatRequest
	if err := decodeBody(r, &body); err != nil {
		return err
	}
	if validation := body.Validate(); validation != nil {
		return validation
	}
	return app.tx(w, r, func(ctx context.Context, conn *sql.Conn) (int, any, error) {
		projectID := r.PathValue("project")
		intentID := r.PathValue("intent")
		if _, err := domain.CheckProjectRunnable(ctx, conn, projectID); err != nil {
			return 0, nil, err
		}
		if _, err := domain.GetClaimableOpenIntentOr404(ctx, conn, projectID, intentID, body.Worker); err != nil {
			return 0, nil, err
		}
		token, err := domain.MintAgentToken(ctx, conn, projectID, &intentID, body.Worker)
		if err != nil {
			return 0, nil, err
		}
		return http.StatusCreated, agentTokenResponse{
			Token: token.Token, ProjectID: token.ProjectID, IntentID: token.IntentID,
			Worker: token.Worker, ExpiresAt: token.ExpiresAt,
		}, nil
	})
}

func (app *App) mintReasonAgentToken(w http.ResponseWriter, r *http.Request) error {
	var body domain.HeartbeatRequest
	if err := decodeBody(r, &body); err != nil {
		return err
	}
	if validation := body.Validate(); validation != nil {
		return validation
	}
	return app.tx(w, r, func(ctx context.Context, conn *sql.Conn) (int, any, error) {
		projectID := r.PathValue("project")
		if _, err := domain.CheckProjectRunnable(ctx, conn, projectID); err != nil {
			return 0, nil, err
		}
		if err := domain.ExpireReasonLeases(ctx, conn, &projectID); err != nil {
			return 0, nil, err
		}
		row, err := domain.GetProjectOr404(ctx, conn, projectID)
		if err != nil {
			return 0, nil, err
		}
		if row.ReasonWorker == nil || *row.ReasonWorker != body.Worker {
			return 0, nil, domain.Conflict("Project reason is not claimed by " + body.Worker)
		}
		token, err := domain.MintAgentToken(ctx, conn, projectID, nil, body.Worker)
		if err != nil {
			return 0, nil, err
		}
		return http.StatusCreated, agentTokenResponse{
			Token: token.Token, ProjectID: token.ProjectID, IntentID: nil,
			Worker: token.Worker, ExpiresAt: token.ExpiresAt,
		}, nil
	})
}
