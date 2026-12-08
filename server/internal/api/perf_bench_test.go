package api

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Indexyz/Cairn/server/internal/store"
)

func seedBenchmarkDB(b *testing.B, numProjects, intentsPerProject int) (*App, string) {
	b.Helper()
	db, err := store.Open(b.TempDir() + "/bench.db")
	if err != nil {
		b.Fatalf("open db: %v", err)
	}
	b.Cleanup(func() { db.Close() })

	var targetProjectID string
	err = db.WithTx(context.Background(), func(conn *sql.Conn) error {
		for p := 1; p <= numProjects; p++ {
			projID := fmt.Sprintf("proj_%03d", p)
			if p == 1 {
				targetProjectID = projID
			}
			status := "completed"
			if p <= 10 {
				status = "active"
			}
			if _, err := conn.ExecContext(context.Background(),
				`INSERT INTO projects (id, title, status, bootstrap_enabled, created_at) VALUES (?, ?, ?, 1, ?)`,
				projID, fmt.Sprintf("Project %d", p), status, fmt.Sprintf("2026-01-01T00:%02d:00Z", p%60)); err != nil {
				return err
			}
			if _, err := conn.ExecContext(context.Background(),
				`INSERT INTO facts (id, project_id, description) VALUES ('origin', ?, 'start'), ('goal', ?, 'end')`,
				projID, projID); err != nil {
				return err
			}
			for h := 1; h <= 5; h++ {
				if _, err := conn.ExecContext(context.Background(),
					`INSERT INTO hints (id, project_id, content, creator, created_at) VALUES (?, ?, 'hint text', 'human', '2026-01-01T00:00:01Z')`,
					fmt.Sprintf("h%03d", h), projID); err != nil {
					return err
				}
			}
			prevFact := "origin"
			for i := 1; i <= intentsPerProject; i++ {
				intentID := fmt.Sprintf("i%03d", i)
				factID := fmt.Sprintf("f%03d", i)
				if _, err := conn.ExecContext(context.Background(),
					`INSERT INTO facts (id, project_id, description) VALUES (?, ?, ?)`,
					factID, projID, fmt.Sprintf("discovered fact %d in %s", i, projID)); err != nil {
					return err
				}
				ts := fmt.Sprintf("2026-01-01T%02d:%02d:%02dZ", (i/3600)%24, (i/60)%60, i%60)
				if _, err := conn.ExecContext(context.Background(),
					`INSERT INTO intents (id, project_id, to_fact_id, description, creator, worker, last_heartbeat_at, created_at, concluded_at) VALUES (?, ?, ?, ?, 'reasoner', 'worker@node1', ?, ?, ?)`,
					intentID, projID, factID, fmt.Sprintf("explore step %d", i), ts, ts, ts); err != nil {
					return err
				}
				if _, err := conn.ExecContext(context.Background(),
					`INSERT INTO intent_sources (intent_id, project_id, fact_id) VALUES (?, ?, ?)`,
					intentID, projID, prevFact); err != nil {
					return err
				}
				prevFact = factID
			}
		}
		return nil
	})
	if err != nil {
		b.Fatalf("seed db: %v", err)
	}
	return &App{DB: db}, targetProjectID
}

func BenchmarkListProjects(b *testing.B) {
	app, _ := seedBenchmarkDB(b, 100, 100)
	handler := app.Handler()
	req := httptest.NewRequest(http.MethodGet, "/api/projects", nil)

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			b.Fatalf("status = %d", rec.Code)
		}
	}
}

func BenchmarkGetProjectLarge(b *testing.B) {
	app, target := seedBenchmarkDB(b, 50, 400)
	handler := app.Handler()
	req := httptest.NewRequest(http.MethodGet, "/api/projects/"+target, nil)

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			b.Fatalf("status = %d", rec.Code)
		}
	}
}

func BenchmarkGetLoad(b *testing.B) {
	app, _ := seedBenchmarkDB(b, 100, 100)
	handler := app.Handler()
	req := httptest.NewRequest(http.MethodGet, "/api/load", nil)

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			b.Fatalf("status = %d", rec.Code)
		}
	}
}

func BenchmarkExportProjectLarge(b *testing.B) {
	app, target := seedBenchmarkDB(b, 50, 400)
	handler := app.Handler()
	req := httptest.NewRequest(http.MethodGet, "/api/projects/"+target+"/export?format=yaml", nil)

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			b.Fatalf("status = %d", rec.Code)
		}
	}
}

func BenchmarkGetProjectParallel(b *testing.B) {
	app, target := seedBenchmarkDB(b, 50, 200)
	handler := app.Handler()

	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		req := httptest.NewRequest(http.MethodGet, "/api/projects/"+target, nil)
		for pb.Next() {
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				b.Fatalf("status = %d", rec.Code)
			}
		}
	})
}
