package api

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Indexyz/Cairn/server/internal/domain"
)

type exportProject struct {
	Title            string `yaml:"title"`
	Origin           string `yaml:"origin"`
	Goal             string `yaml:"goal"`
	BootstrapEnabled bool   `yaml:"bootstrap_enabled"`
	MaxSteps         *int   `yaml:"max_steps"`
}

type exportHint struct {
	Content   string  `yaml:"content"`
	Creator   string  `yaml:"creator"`
	CreatedAt *string `yaml:"created_at"`
}

type exportFact struct {
	ID          string `yaml:"id"`
	Description string `yaml:"description"`
}

type exportIntent struct {
	From        []string `yaml:"from"`
	To          *string  `yaml:"to"`
	Description string   `yaml:"description"`
	Creator     string   `yaml:"creator"`
	Worker      *string  `yaml:"worker"`
	CreatedAt   *string  `yaml:"created_at"`
	ConcludedAt *string  `yaml:"concluded_at"`
}

type exportDocument struct {
	Project exportProject  `yaml:"project"`
	Hints   []exportHint   `yaml:"hints,omitempty"`
	Facts   []exportFact   `yaml:"facts"`
	Intents []exportIntent `yaml:"intents,omitempty"`
}

func formatExportTimestamp(value *string) *string {
	if value == nil || *value == "" {
		return value
	}
	raw := *value
	parsed, err := time.Parse("2006-01-02T15:04:05Z", raw)
	if err != nil {
		parsed, err = time.Parse(time.RFC3339, raw)
		if err != nil {
			return value
		}
	}
	formatted := parsed.Local().Format("2006-01-02 15:04:05")
	return &formatted
}

type exportData struct {
	project *domain.ProjectRow
	facts   []domain.Fact
	hints   []domain.Hint
	intents []domain.Intent
	assets  []domain.Asset
}

func loadExportReadOnly(ctx context.Context, conn *sql.Conn, projectID string) (*exportData, error) {
	project, err := domain.GetProjectOr404(ctx, conn, projectID)
	if err != nil {
		return nil, err
	}
	data := &exportData{project: project}

	rows, err := conn.QueryContext(ctx, "SELECT id, description FROM facts WHERE project_id = ?", projectID)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var fact domain.Fact
		if err := rows.Scan(&fact.ID, &fact.Description); err != nil {
			rows.Close()
			return nil, err
		}
		data.facts = append(data.facts, fact)
	}
	rows.Close()

	hintRows, err := conn.QueryContext(ctx, "SELECT id, content, creator, created_at FROM hints WHERE project_id = ? ORDER BY created_at", projectID)
	if err != nil {
		return nil, err
	}
	for hintRows.Next() {
		var hint domain.Hint
		if err := hintRows.Scan(&hint.ID, &hint.Content, &hint.Creator, &hint.CreatedAt); err != nil {
			hintRows.Close()
			return nil, err
		}
		data.hints = append(data.hints, hint)
	}
	hintRows.Close()

	intents, err := domain.BuildIntents(ctx, conn, projectID)
	if err != nil {
		return nil, err
	}
	data.intents = intents
	assets, err := domain.BuildAssets(ctx, conn, projectID)
	if err != nil {
		return nil, err
	}
	data.assets = assets
	return data, nil
}

func (app *App) exportProject(w http.ResponseWriter, r *http.Request) error {
	format := r.URL.Query().Get("format")
	if format == "" {
		format = "yaml"
	}
	if format != "yaml" && format != "timeline" {
		return domain.BadRequest("Supported formats: yaml, timeline")
	}
	projectID := r.PathValue("project")
	cacheKey := r.URL.Path + "?format=" + format
	genBefore := app.DB.Generation()
	if entry, ok := app.cacheGet(cacheKey, genBefore); ok {
		w.Header().Set("content-type", entry.contentType)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(entry.body)
		return nil
	}

	var data *exportData
	var nextExpiry time.Time
	err := app.DB.Read(r.Context(), func(conn *sql.Conn) error {
		expired, exp, checkErr := domain.CheckLeaseExpiry(r.Context(), conn, &projectID)
		if checkErr != nil {
			return checkErr
		}
		if expired {
			return errNeedsExpiry
		}
		nextExpiry = exp
		loaded, loadErr := loadExportReadOnly(r.Context(), conn, projectID)
		data = loaded
		return loadErr
	})
	if errors.Is(err, errNeedsExpiry) {
		err = app.DB.WithTx(r.Context(), func(conn *sql.Conn) error {
			if expErr := domain.ExpireWorkers(r.Context(), conn, &projectID); expErr != nil {
				return expErr
			}
			if expErr := domain.ExpireReasonLeases(r.Context(), conn, &projectID); expErr != nil {
				return expErr
			}
			_, exp, checkErr := domain.CheckLeaseExpiry(r.Context(), conn, &projectID)
			if checkErr == nil {
				nextExpiry = exp
			}
			loaded, loadErr := loadExportReadOnly(r.Context(), conn, projectID)
			data = loaded
			return loadErr
		})
		genBefore = app.DB.Generation()
	}
	if err != nil {
		return err
	}
	var text string
	if format == "timeline" {
		text = renderTimeline(data)
	} else {
		text = renderYAML(data)
	}
	body := []byte(text)
	app.cachePut(cacheKey, genBefore, cachedResponse{
		contentType: "text/plain; charset=utf-8",
		body:        body,
		expiresAt:   nextExpiry,
	})
	w.Header().Set("content-type", "text/plain; charset=utf-8")
	_, _ = w.Write(body)
	return nil
}

func renderYAML(data *exportData) string {
	origin, goal := "", ""
	for _, fact := range data.facts {
		switch fact.ID {
		case "origin":
			origin = fact.Description
		case "goal":
			goal = fact.Description
		}
	}

	var b strings.Builder
	b.Grow(256 + len(data.facts)*80 + len(data.intents)*180 + len(data.hints)*80)

	b.WriteString("project:\n")
	b.WriteString("  title: ")
	writeYAMLScalar(&b, data.project.Title)
	b.WriteByte('\n')
	b.WriteString("  origin: ")
	writeYAMLScalar(&b, origin)
	b.WriteByte('\n')
	b.WriteString("  goal: ")
	writeYAMLScalar(&b, goal)
	b.WriteByte('\n')
	b.WriteString("  bootstrap_enabled: ")
	if data.project.BootstrapEnabled {
		b.WriteString("true\n")
	} else {
		b.WriteString("false\n")
	}
	b.WriteString("  max_steps: ")
	if data.project.MaxSteps == nil {
		b.WriteString("null\n")
	} else {
		b.WriteString(strconv.Itoa(*data.project.MaxSteps))
		b.WriteByte('\n')
	}

	if len(data.hints) > 0 {
		b.WriteString("hints:\n")
		for _, hint := range data.hints {
			created := hint.CreatedAt
			b.WriteString("  - content: ")
			writeYAMLScalar(&b, hint.Content)
			b.WriteByte('\n')
			b.WriteString("    creator: ")
			writeYAMLScalar(&b, hint.Creator)
			b.WriteByte('\n')
			b.WriteString("    created_at: ")
			writeYAMLOptionalString(&b, formatExportTimestamp(&created))
			b.WriteByte('\n')
		}
	}

	if len(data.facts) == 0 {
		b.WriteString("facts: []\n")
	} else {
		b.WriteString("facts:\n")
		for _, fact := range data.facts {
			b.WriteString("  - id: ")
			writeYAMLScalar(&b, fact.ID)
			b.WriteByte('\n')
			b.WriteString("    description: ")
			writeYAMLScalar(&b, fact.Description)
			b.WriteByte('\n')
		}
	}

	if len(data.assets) > 0 {
		coverage := domain.SummarizeAssetCoverage(data.assets)
		b.WriteString("assets:\n")
		fmt.Fprintf(&b, "  coverage: {total: %d, tested: %d, in_progress: %d, untested: %d}\n",
			coverage.Total, coverage.Tested, coverage.InProgress, coverage.Untested)
		for _, asset := range data.assets {
			b.WriteString("  - id: ")
			writeYAMLScalar(&b, asset.ID)
			b.WriteByte('\n')
			b.WriteString("    kind: ")
			writeYAMLScalar(&b, asset.Kind)
			b.WriteByte('\n')
			b.WriteString("    value: ")
			writeYAMLScalar(&b, asset.Value)
			b.WriteByte('\n')
			b.WriteString("    parent: ")
			writeYAMLOptionalString(&b, asset.ParentID)
			b.WriteByte('\n')
			b.WriteString("    coverage: ")
			writeYAMLScalar(&b, asset.Coverage)
			b.WriteByte('\n')
			b.WriteString("    intents: ")
			writeYAMLStringList(&b, asset.IntentIDs)
			b.WriteString("    facts: ")
			writeYAMLStringList(&b, asset.FactIDs)
		}
	}

	if len(data.intents) > 0 {
		b.WriteString("intents:\n")
		for _, intent := range data.intents {
			created := intent.CreatedAt
			if len(intent.From) == 0 {
				b.WriteString("  - from: []\n")
			} else {
				b.WriteString("  - from:\n")
				for _, src := range intent.From {
					b.WriteString("      - ")
					writeYAMLScalar(&b, src)
					b.WriteByte('\n')
				}
			}
			b.WriteString("    to: ")
			writeYAMLOptionalString(&b, intent.To)
			b.WriteByte('\n')
			b.WriteString("    description: ")
			writeYAMLScalar(&b, intent.Description)
			b.WriteByte('\n')
			b.WriteString("    creator: ")
			writeYAMLScalar(&b, intent.Creator)
			b.WriteByte('\n')
			b.WriteString("    worker: ")
			writeYAMLOptionalString(&b, intent.Worker)
			b.WriteByte('\n')
			b.WriteString("    created_at: ")
			writeYAMLOptionalString(&b, formatExportTimestamp(&created))
			b.WriteByte('\n')
			b.WriteString("    concluded_at: ")
			writeYAMLOptionalString(&b, formatExportTimestamp(intent.ConcludedAt))
			b.WriteByte('\n')
			if len(intent.AssetIDs) > 0 {
				b.WriteString("    assets: ")
				writeYAMLStringList(&b, intent.AssetIDs)
			}
		}
	}

	return b.String()
}

// writeYAMLStringList renders an inline YAML flow sequence.
func writeYAMLStringList(b *strings.Builder, values []string) {
	b.WriteByte('[')
	for index, value := range values {
		if index > 0 {
			b.WriteString(", ")
		}
		writeYAMLScalar(b, value)
	}
	b.WriteString("]\n")
}

func writeYAMLOptionalString(b *strings.Builder, value *string) {
	if value == nil {
		b.WriteString("null")
		return
	}
	writeYAMLScalar(b, *value)
}

func writeYAMLScalar(b *strings.Builder, s string) {
	if isPlainYAMLSafe(s) {
		b.WriteString(s)
		return
	}
	b.WriteByte('"')
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch c {
		case '"':
			b.WriteString(`\"`)
		case '\\':
			b.WriteString(`\\`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		default:
			if c < 0x20 || c == 0x7f {
				b.WriteString(`\x`)
				const hex = "0123456789abcdef"
				b.WriteByte(hex[c>>4])
				b.WriteByte(hex[c&0xf])
			} else {
				b.WriteByte(c)
			}
		}
	}
	b.WriteByte('"')
}

func isPlainYAMLSafe(s string) bool {
	n := len(s)
	if n == 0 {
		return false
	}
	first := s[0]
	last := s[n-1]
	if first == ' ' || last == ' ' || last == ':' {
		return false
	}
	// Indicators or digit/sign/dot prefixes that YAML parsers may interpret as non-string.
	if (first >= '0' && first <= '9') || first == '-' || first == '+' || first == '.' {
		return false
	}
	switch first {
	case '?', ':', ',', '[', ']', '{', '}', '#', '&', '*', '!', '|', '>', '\'', '"', '%', '@', '`', '~':
		return false
	}
	switch strings.ToLower(s) {
	case "null", "true", "false", "yes", "no", "on", "off", "y", "n":
		return false
	}
	for i := 0; i < n; i++ {
		c := s[i]
		if c < 0x20 || c == 0x7f {
			return false
		}
		if c == ':' && i+1 < n && s[i+1] == ' ' {
			return false
		}
		if c == '#' && i > 0 && s[i-1] == ' ' {
			return false
		}
	}
	return true
}

type timelineEvent struct {
	timestamp string
	order     int
	text      string
}

func renderTimeline(data *exportData) string {
	facts := map[string]string{}
	for _, fact := range data.facts {
		facts[fact.ID] = fact.Description
	}
	events := []timelineEvent{}
	order := 0
	created := data.project.CreatedAt
	events = append(events, timelineEvent{created, order, fmt.Sprintf("[%s] PROJECT CREATED\n  origin: %s\n  goal: %s",
		derefString(formatExportTimestamp(&created)), facts["origin"], facts["goal"])})
	order++

	for _, hint := range data.hints {
		stamp := hint.CreatedAt
		events = append(events, timelineEvent{hint.CreatedAt, order, fmt.Sprintf("[%s] HINT by %s\n  %s",
			derefString(formatExportTimestamp(&stamp)), hint.Creator, hint.Content)})
		order++
	}

	for _, intent := range data.intents {
		from := strings.Join(intent.From, ", ")
		stamp := intent.CreatedAt
		meta := "  from: " + from
		if intent.Worker != nil && intent.ConcludedAt == nil {
			meta += "\n  worker: " + *intent.Worker + " (in progress)"
		}
		events = append(events, timelineEvent{intent.CreatedAt, order, fmt.Sprintf("[%s] INTENT DECLARED %s by %s\n%s\n  %s",
			derefString(formatExportTimestamp(&stamp)), intent.ID, intent.Creator, meta, intent.Description)})
		order++

		if intent.ConcludedAt == nil || intent.To == nil {
			continue
		}
		concluded := intent.ConcludedAt
		actor := intent.Creator
		if intent.Worker != nil {
			actor = *intent.Worker
		}
		var block string
		if *intent.To == "goal" {
			block = fmt.Sprintf("[%s] PROJECT COMPLETED by %s\n  via: %s from %s",
				derefString(formatExportTimestamp(concluded)), actor, intent.ID, from)
		} else {
			block = fmt.Sprintf("[%s] INTENT CONCLUDED %s by %s\n  from: %s\n  produced: %s\n  %s",
				derefString(formatExportTimestamp(concluded)), intent.ID, actor, from, *intent.To, facts[*intent.To])
		}
		events = append(events, timelineEvent{*intent.ConcludedAt, order, block})
		order++
	}

	sort.SliceStable(events, func(left, right int) bool {
		if events[left].timestamp != events[right].timestamp {
			return events[left].timestamp < events[right].timestamp
		}
		return events[left].order < events[right].order
	})
	blocks := make([]string, 0, len(events))
	for _, event := range events {
		blocks = append(blocks, event.text)
	}
	return strings.Join(blocks, "\n\n") + "\n"
}

func derefString(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}
