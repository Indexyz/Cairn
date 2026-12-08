// Package api is the HTTP layer.
package api

import (
	"bytes"
	"compress/gzip"
	"context"
	"database/sql"
	"embed"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/Indexyz/Cairn/server/internal/domain"
	"github.com/Indexyz/Cairn/server/internal/modelhealth"
	"github.com/Indexyz/Cairn/server/internal/notify"
	"github.com/Indexyz/Cairn/server/internal/store"
)

//go:embed all:static
var staticFS embed.FS

var (
	indexHTMLOnce sync.Once
	indexHTMLBody []byte
	indexHTMLErr  error

	errNeedsExpiry = errors.New("expired leases require write tx")

	jsonBufPool = sync.Pool{
		New: func() any { return bytes.NewBuffer(make([]byte, 0, 4096)) },
	}
	gzipWriterPool = sync.Pool{
		New: func() any {
			w, _ := gzip.NewWriterLevel(io.Discard, gzip.BestSpeed)
			return w
		},
	}
)

// Version is reported by the server banner.
const Version = "0.2.1"

// App wires the database, sender and HTTP client into a handler.
type App struct {
	DB         *store.DB
	Deliverer  *notify.Deliverer
	HTTPClient *http.Client
	AccessLog  bool
	// PublicURL is the externally reachable base URL used in notification links.
	PublicURL string
	Logger    func(format string, args ...any)

	cacheMu sync.RWMutex
	cache   responseCache
}

type cachedResponse struct {
	contentType string
	body        []byte
	expiresAt   time.Time
}

type responseCache struct {
	gen     uint64
	entries map[string]cachedResponse
}

const maxCacheEntries = 256

func (app *App) cacheGet(key string, gen uint64) (cachedResponse, bool) {
	if gen%2 != 0 {
		return cachedResponse{}, false
	}
	app.cacheMu.RLock()
	if app.cache.gen != gen || app.cache.entries == nil {
		app.cacheMu.RUnlock()
		return cachedResponse{}, false
	}
	entry, ok := app.cache.entries[key]
	app.cacheMu.RUnlock()
	if !ok {
		return cachedResponse{}, false
	}
	if !entry.expiresAt.IsZero() && !time.Now().UTC().Before(entry.expiresAt) {
		return cachedResponse{}, false
	}
	return entry, true
}

func (app *App) cachePut(key string, gen uint64, entry cachedResponse) {
	if gen%2 != 0 || app.DB.Generation() != gen {
		return
	}
	if !entry.expiresAt.IsZero() && !time.Now().UTC().Before(entry.expiresAt) {
		return
	}
	app.cacheMu.Lock()
	if app.cache.gen != gen || app.cache.entries == nil {
		app.cache.gen = gen
		app.cache.entries = make(map[string]cachedResponse, 16)
	} else if len(app.cache.entries) >= maxCacheEntries {
		// Evict entire map rather than growing unbounded; entries are cheap to rebuild.
		app.cache.entries = make(map[string]cachedResponse, 16)
	}
	app.cache.entries[key] = entry
	app.cacheMu.Unlock()
}

// New builds the handler.
func (app *App) Handler() http.Handler {
	if app.Deliverer == nil {
		app.Deliverer = &notify.Deliverer{Client: app.HTTPClient}
	}
	if app.Logger == nil {
		app.Logger = func(string, ...any) {}
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/settings", app.handle(app.getSettings))
	mux.HandleFunc("PUT /api/settings", app.handle(app.updateSettings))

	mux.HandleFunc("GET /api/models", app.handle(app.listModels))
	mux.HandleFunc("POST /api/models", app.handle(app.createModel))
	mux.HandleFunc("PUT /api/models", app.handle(app.replaceModels))
	mux.HandleFunc("GET /api/load", app.handle(app.getLoad))
	mux.HandleFunc("PUT /api/models/{name}", app.handle(app.updateModel))
	mux.HandleFunc("DELETE /api/models/{name}", app.handle(app.deleteModel))
	mux.HandleFunc("POST /api/models/{name}/test", app.handle(app.testModel))

	mux.HandleFunc("GET /api/mcp", app.handle(app.listMCP))
	mux.HandleFunc("POST /api/mcp", app.handle(app.createMCP))
	mux.HandleFunc("PUT /api/mcp", app.handle(app.replaceMCP))
	mux.HandleFunc("PUT /api/mcp/{name}", app.handle(app.updateMCP))
	mux.HandleFunc("DELETE /api/mcp/{name}", app.handle(app.deleteMCP))

	mux.HandleFunc("GET /api/notifications", app.handle(app.listChannels))
	mux.HandleFunc("POST /api/notifications", app.handle(app.createChannel))
	mux.HandleFunc("PUT /api/notifications/{channel}", app.handle(app.updateChannel))
	mux.HandleFunc("DELETE /api/notifications/{channel}", app.handle(app.deleteChannel))
	mux.HandleFunc("POST /api/notifications/{channel}/test", app.handle(app.testChannel))

	mux.HandleFunc("GET /api/schedules", app.handle(app.listSchedules))
	mux.HandleFunc("POST /api/schedules", app.handle(app.createSchedule))
	mux.HandleFunc("PUT /api/schedules/{schedule}", app.handle(app.updateSchedule))
	mux.HandleFunc("DELETE /api/schedules/{schedule}", app.handle(app.deleteSchedule))
	mux.HandleFunc("POST /api/schedules/{schedule}/run", app.handle(app.runSchedule))

	mux.HandleFunc("GET /api/projects", app.handle(app.listProjects))
	mux.HandleFunc("POST /api/projects", app.handle(app.createProject))
	mux.HandleFunc("POST /api/projects/{project}/fork", app.handle(app.forkProject))
	mux.HandleFunc("GET /api/projects/{project}", app.handle(app.getProject))
	mux.HandleFunc("DELETE /api/projects/{project}", app.handle(app.deleteProject))
	mux.HandleFunc("PUT /api/projects/{project}/title", app.handle(app.updateProjectTitle))
	mux.HandleFunc("PUT /api/projects/{project}/max_steps", app.handle(app.updateProjectMaxSteps))
	mux.HandleFunc("PUT /api/projects/{project}/network_allowlist", app.handle(app.updateProjectNetworkAllowlist))
	mux.HandleFunc("PUT /api/projects/{project}/status", app.handle(app.updateProjectStatus))
	mux.HandleFunc("POST /api/projects/{project}/reason/claim", app.handle(app.claimReason))
	mux.HandleFunc("POST /api/projects/{project}/reason/heartbeat", app.handle(app.heartbeatReason))
	mux.HandleFunc("POST /api/projects/{project}/reason/release", app.handle(app.releaseReason))
	mux.HandleFunc("POST /api/projects/{project}/complete", app.handle(app.completeProject))
	mux.HandleFunc("POST /api/projects/{project}/reopen", app.handle(app.reopenProject))
	mux.HandleFunc("GET /api/projects/{project}/export", app.handle(app.exportProject))
	mux.HandleFunc("POST /api/projects/{project}/hints", app.handle(app.createHint))
	mux.HandleFunc("GET /api/projects/{project}/assets", app.handle(app.listAssets))
	mux.HandleFunc("POST /api/projects/{project}/assets", app.handle(app.upsertAsset))
	mux.HandleFunc("GET /api/projects/{project}/assets/{asset}", app.handle(app.getAsset))
	mux.HandleFunc("DELETE /api/projects/{project}/assets/{asset}", app.handle(app.deleteAsset))
	mux.HandleFunc("POST /api/projects/{project}/intents/{intent}/agent_token", app.handle(app.mintIntentAgentToken))
	mux.HandleFunc("POST /api/projects/{project}/reason/agent_token", app.handle(app.mintReasonAgentToken))
	mux.HandleFunc("POST /api/projects/{project}/intents", app.handle(app.createIntent))
	mux.HandleFunc("POST /api/projects/{project}/intents/{intent}/heartbeat", app.handle(app.heartbeatIntent))
	mux.HandleFunc("POST /api/projects/{project}/intents/{intent}/release", app.handle(app.releaseIntent))
	mux.HandleFunc("POST /api/projects/{project}/intents/{intent}/conclude", app.handle(app.concludeIntent))

	mux.HandleFunc("GET /api/openapi.json", app.serveOpenAPI)
	mux.HandleFunc("GET /api/docs", app.serveDocs)
	mux.HandleFunc("GET /", app.serveIndex)
	assets, _ := fs.Sub(staticFS, "static")
	fileServer := http.StripPrefix("/static/", http.FileServer(http.FS(assets)))
	mux.Handle("GET /static/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/static/assets/") {
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		}
		fileServer.ServeHTTP(w, r)
	}))
	return app.accessLog(gzipMiddleware(mux))
}

type handlerFunc func(w http.ResponseWriter, r *http.Request) error

func (app *App) handle(fn handlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if err := fn(w, r); err != nil {
			writeError(w, err)
		}
	}
}

func (app *App) serveIndex(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.URL.Path, "/api/") || r.URL.Path == "/api" {
		writeError(w, domain.NotFound("Not Found"))
		return
	}
	// History routing: every non-API path is a client route served by the SPA.
	indexHTMLOnce.Do(func() {
		indexHTMLBody, indexHTMLErr = staticFS.ReadFile("static/index.html")
	})
	if indexHTMLErr != nil {
		writeError(w, indexHTMLErr)
		return
	}
	w.Header().Set("content-type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	_, _ = w.Write(indexHTMLBody)
}

type gzipResponseWriter struct {
	http.ResponseWriter
	gz          *gzip.Writer
	wroteHeader bool
	bypass      bool
}

func (g *gzipResponseWriter) WriteHeader(status int) {
	if g.wroteHeader {
		return
	}
	g.wroteHeader = true
	if status == http.StatusNoContent || status == http.StatusNotModified || g.Header().Get("Content-Encoding") != "" {
		g.bypass = true
		g.ResponseWriter.WriteHeader(status)
		return
	}
	g.Header().Del("Content-Length")
	g.Header().Set("Content-Encoding", "gzip")
	g.Header().Add("Vary", "Accept-Encoding")
	g.ResponseWriter.WriteHeader(status)
}

func (g *gzipResponseWriter) Write(p []byte) (int, error) {
	if !g.wroteHeader {
		if g.Header().Get("Content-Type") == "" {
			g.Header().Set("Content-Type", http.DetectContentType(p))
		}
		g.WriteHeader(http.StatusOK)
	}
	if g.bypass {
		return g.ResponseWriter.Write(p)
	}
	if g.gz == nil {
		gz := gzipWriterPool.Get().(*gzip.Writer)
		gz.Reset(g.ResponseWriter)
		g.gz = gz
	}
	return g.gz.Write(p)
}

func (g *gzipResponseWriter) Close() {
	if g.gz != nil {
		_ = g.gz.Close()
		gzipWriterPool.Put(g.gz)
		g.gz = nil
	}
}

func gzipMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodHead || !strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
			next.ServeHTTP(w, r)
			return
		}
		gzw := &gzipResponseWriter{ResponseWriter: w}
		defer gzw.Close()
		next.ServeHTTP(gzw, r)
	})
}

func (app *App) accessLog(next http.Handler) http.Handler {
	if !app.AccessLog {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		started := time.Now()
		next.ServeHTTP(w, r)
		app.Logger("%s %s %s", r.Method, r.URL.Path, time.Since(started))
	})
}

// tx writes directly; handlers embed the writer through request context to keep
// signatures small.
func (app *App) tx(w http.ResponseWriter, r *http.Request, fn func(ctx context.Context, conn *sql.Conn) (int, any, error)) error {
	var status int
	var body any
	err := app.DB.WithTx(r.Context(), func(conn *sql.Conn) error {
		var inner error
		status, body, inner = fn(r.Context(), conn)
		return inner
	})
	if err != nil {
		return err
	}
	if status == http.StatusNoContent {
		writeNoContent(w)
		return nil
	}
	writeJSON(w, status, body)
	return nil
}

// readOnly executes a pure read handler on the concurrent WAL read pool,
// serving cached encoded JSON when the DB generation has not changed.
func (app *App) readOnly(w http.ResponseWriter, r *http.Request, fn func(ctx context.Context, conn *sql.Conn) (int, any, error)) error {
	cacheKey := r.URL.Path
	if r.URL.RawQuery != "" {
		cacheKey += "?" + r.URL.RawQuery
	}
	genBefore := app.DB.Generation()
	if entry, ok := app.cacheGet(cacheKey, genBefore); ok {
		w.Header().Set("content-type", entry.contentType)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(entry.body)
		return nil
	}

	var status int
	var body any
	err := app.DB.Read(r.Context(), func(conn *sql.Conn) error {
		var inner error
		status, body, inner = fn(r.Context(), conn)
		return inner
	})
	if err != nil {
		return err
	}
	if status == http.StatusNoContent {
		writeNoContent(w)
		return nil
	}
	encoded := writeJSONCached(w, status, body)
	if status == http.StatusOK && encoded != nil {
		app.cachePut(cacheKey, genBefore, cachedResponse{
			contentType: "application/json",
			body:        encoded,
		})
	}
	return nil
}

// readWithExpiry runs on the lock-free read pool unless an expired lease actually
// exists, in which case it upgrades to a write transaction to expire stale leases first.
// Successful 200 responses are cached by DB generation and bounded by the earliest
// active lease expiry time.
func (app *App) readWithExpiry(w http.ResponseWriter, r *http.Request, projectID *string, fn func(ctx context.Context, conn *sql.Conn) (int, any, error)) error {
	cacheKey := r.URL.Path
	genBefore := app.DB.Generation()
	if entry, ok := app.cacheGet(cacheKey, genBefore); ok {
		w.Header().Set("content-type", entry.contentType)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(entry.body)
		return nil
	}

	var status int
	var body any
	var nextExpiry time.Time
	err := app.DB.Read(r.Context(), func(conn *sql.Conn) error {
		expired, exp, checkErr := domain.CheckLeaseExpiry(r.Context(), conn, projectID)
		if checkErr != nil {
			return checkErr
		}
		if expired {
			return errNeedsExpiry
		}
		nextExpiry = exp
		var inner error
		status, body, inner = fn(r.Context(), conn)
		return inner
	})
	if errors.Is(err, errNeedsExpiry) {
		err = app.DB.WithTx(r.Context(), func(conn *sql.Conn) error {
			if expErr := domain.ExpireWorkers(r.Context(), conn, projectID); expErr != nil {
				return expErr
			}
			if expErr := domain.ExpireReasonLeases(r.Context(), conn, projectID); expErr != nil {
				return expErr
			}
			_, exp, checkErr := domain.CheckLeaseExpiry(r.Context(), conn, projectID)
			if checkErr == nil {
				nextExpiry = exp
			}
			var inner error
			status, body, inner = fn(r.Context(), conn)
			return inner
		})
		genBefore = app.DB.Generation()
	}
	if err != nil {
		return err
	}
	if status == http.StatusNoContent {
		writeNoContent(w)
		return nil
	}
	encoded := writeJSONCached(w, status, body)
	if status == http.StatusOK && encoded != nil {
		app.cachePut(cacheKey, genBefore, cachedResponse{
			contentType: "application/json",
			body:        encoded,
			expiresAt:   nextExpiry,
		})
	}
	return nil
}

func writeJSONCached(w http.ResponseWriter, status int, body any) []byte {
	w.Header().Set("content-type", "application/json")
	if body == nil {
		w.WriteHeader(status)
		return nil
	}
	buf := jsonBufPool.Get().(*bytes.Buffer)
	buf.Reset()
	err := json.NewEncoder(buf).Encode(body)
	var copyBytes []byte
	if err == nil {
		if status == http.StatusOK {
			copyBytes = make([]byte, buf.Len())
			copy(copyBytes, buf.Bytes())
		}
		w.WriteHeader(status)
		_, _ = w.Write(buf.Bytes())
	} else {
		w.WriteHeader(status)
	}
	if buf.Cap() <= 1<<20 {
		jsonBufPool.Put(buf)
	}
	return copyBytes
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("content-type", "application/json")
	if body == nil {
		w.WriteHeader(status)
		return
	}
	buf := jsonBufPool.Get().(*bytes.Buffer)
	buf.Reset()
	err := json.NewEncoder(buf).Encode(body)
	if err == nil {
		w.WriteHeader(status)
		_, _ = w.Write(buf.Bytes())
	} else {
		w.WriteHeader(status)
	}
	if buf.Cap() <= 1<<20 {
		jsonBufPool.Put(buf)
	}
}

func writeNoContent(w http.ResponseWriter) {
	w.WriteHeader(http.StatusNoContent)
}

func writeError(w http.ResponseWriter, err error) {
	var validation *domain.ValidationError
	if errors.As(err, &validation) {
		writeJSON(w, http.StatusUnprocessableEntity, map[string]any{"detail": validation.Errors})
		return
	}
	var httpError *domain.HTTPError
	if errors.As(err, &httpError) {
		writeJSON(w, httpError.Status, map[string]any{"detail": httpError.Detail})
		return
	}
	writeJSON(w, http.StatusInternalServerError, map[string]any{"detail": err.Error()})
}

func decodeBody(r *http.Request, target any) error {
	decoder := json.NewDecoder(io.LimitReader(r.Body, 8<<20))
	if err := decoder.Decode(target); err != nil {
		return &domain.ValidationError{Errors: []domain.FieldError{{
			Type: "value_error", Loc: []any{"body"}, Msg: "Input should be a valid object",
		}}}
	}
	return nil
}

// decodeOptional decodes an empty body as nil.
func decodeOptional(r *http.Request, target any) error {
	raw, err := io.ReadAll(io.LimitReader(r.Body, 8<<20))
	if err != nil {
		return err
	}
	if strings.TrimSpace(string(raw)) == "" {
		return nil
	}
	if err := json.Unmarshal(raw, target); err != nil {
		return &domain.ValidationError{Errors: []domain.FieldError{{
			Type: "value_error", Loc: []any{"body"}, Msg: "Input should be a valid object",
		}}}
	}
	return nil
}

func (app *App) checkModel(ctx context.Context, model *domain.WorkerModel, timeout time.Duration) (domain.ModelTestResult, error) {
	started := time.Now()
	result, err := modelhealth.Check(app.HTTPClient, model, timeout)
	duration := int(time.Since(started).Milliseconds())
	if err != nil {
		var missing modelhealth.MissingEnvError
		if errors.As(err, &missing) {
			return domain.ModelTestResult{}, &domain.HTTPError{Status: http.StatusUnprocessableEntity, Detail: "model " + model.Name + " is missing env key " + missing.Key}
		}
		return domain.ModelTestResult{}, &domain.HTTPError{Status: http.StatusUnprocessableEntity, Detail: err.Error()}
	}
	return domain.ModelTestResult{
		OK: result.OK, Status: result.Status, Detail: result.Detail,
		Endpoint: modelhealth.Describe(model), DurationMs: duration,
	}, nil
}

// projectLink builds the browser URL for a project.
func (app *App) projectLink(projectID string) string {
	base := strings.TrimRight(app.PublicURL, "/")
	if base == "" {
		return "/projects/" + projectID
	}
	return base + "/projects/" + projectID
}

// NotifyProjectCreated pushes the project_created event from inside a write tx.
func (app *App) NotifyProjectCreated(ctx context.Context, conn *sql.Conn, projectID, title string) {
	app.pendingNotify(ctx, conn, "project_created", projectID, title, "")
}

// pendingNotify collects matching channels inside the transaction.
func (app *App) pendingNotify(ctx context.Context, conn *sql.Conn, event, projectID, title, detail string) {
	rows, err := conn.QueryContext(ctx,
		"SELECT id, name, kind, events, config FROM notification_channels WHERE enabled = 1 ORDER BY created_at, id")
	if err != nil {
		return
	}
	defer rows.Close()
	var targets []notify.Channel
	for rows.Next() {
		channel := notify.Channel{}
		var events, config string
		if err := rows.Scan(&channel.ID, &channel.Name, &channel.Kind, &events, &config); err != nil {
			return
		}
		if err := json.Unmarshal([]byte(events), &channel.Events); err != nil {
			continue
		}
		if err := json.Unmarshal([]byte(config), &channel.Config); err != nil {
			continue
		}
		if !contains(channel.Events, event) {
			continue
		}
		targets = append(targets, channel)
	}
	if len(targets) == 0 {
		return
	}
	link := app.projectLink(projectID)
	text := notify.RenderMessage(event, projectID, title, detail, link)
	if app.Deliverer == nil {
		return
	}
	app.Deliverer.Notify(targets, event, projectID, title, text, link)
}

func contains(values []string, needle string) bool {
	for _, value := range values {
		if value == needle {
			return true
		}
	}
	return false
}
