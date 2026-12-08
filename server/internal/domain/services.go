package domain

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// HTTPError is a status + detail response.
type HTTPError struct {
	Status int
	Detail string
}

func (err *HTTPError) Error() string { return err.Detail }

// NotFound builds a 404.
func NotFound(detail string) *HTTPError { return &HTTPError{Status: 404, Detail: detail} }

// Conflict builds a 409.
func Conflict(detail string) *HTTPError { return &HTTPError{Status: 409, Detail: detail} }

// Forbidden builds a 403.
func Forbidden(detail string) *HTTPError { return &HTTPError{Status: 403, Detail: detail} }

// BadRequest builds a 400.
func BadRequest(detail string) *HTTPError { return &HTTPError{Status: 400, Detail: detail} }

// UtcNow is the lease timestamp format.
func UtcNow() string { return time.Now().UTC().Format("2006-01-02T15:04:05Z") }

// WorkerModelName strips the dispatcher instance suffix.
func WorkerModelName(worker *string) *string {
	if worker == nil {
		return nil
	}
	name := *worker
	for index := 0; index < len(name); index++ {
		if name[index] == '@' {
			trimmed := name[:index]
			return &trimmed
		}
	}
	return &name
}

// BuildLoadSnapshot counts every live lease after expiring stale ones.
func BuildLoadSnapshot(ctx context.Context, conn *sql.Conn) (*LoadSnapshot, error) {
	if err := ExpireWorkers(ctx, conn, nil); err != nil {
		return nil, err
	}
	if err := ExpireReasonLeases(ctx, conn, nil); err != nil {
		return nil, err
	}
	return BuildLoadSnapshotReadOnly(ctx, conn)
}

// BuildLoadSnapshotReadOnly counts every live lease without mutating the database.
// Callers must ensure stale leases have already been checked or expired.
func BuildLoadSnapshotReadOnly(ctx context.Context, conn *sql.Conn) (*LoadSnapshot, error) {
	snapshot := &LoadSnapshot{Projects: map[string]int{}, Workers: map[string]int{}}

	claimed, err := conn.QueryContext(ctx, "SELECT project_id, worker FROM intents WHERE concluded_at IS NULL AND worker IS NOT NULL")
	if err != nil {
		return nil, err
	}
	for claimed.Next() {
		var project string
		var worker sql.NullString
		if err := claimed.Scan(&project, &worker); err != nil {
			claimed.Close()
			return nil, err
		}
		snapshot.Projects[project]++
		if worker.Valid {
			value := worker.String
			if model := WorkerModelName(&value); model != nil {
				snapshot.Workers[*model]++
			}
		}
		snapshot.RunningTasks++
	}
	claimed.Close()

	reasoning, err := conn.QueryContext(ctx, "SELECT id, reason_worker FROM projects WHERE reason_worker IS NOT NULL")
	if err != nil {
		return nil, err
	}
	for reasoning.Next() {
		var project string
		var worker sql.NullString
		if err := reasoning.Scan(&project, &worker); err != nil {
			reasoning.Close()
			return nil, err
		}
		snapshot.Projects[project]++
		if worker.Valid {
			value := worker.String
			if model := WorkerModelName(&value); model != nil {
				snapshot.Workers[*model]++
			}
		}
		snapshot.RunningTasks++
	}
	reasoning.Close()

	snapshot.RunningProjects = len(snapshot.Projects)
	return snapshot, nil
}

// NextProjectID reserves a project id.
func NextProjectID(ctx context.Context, conn *sql.Conn) (string, error) {
	return nextCounter(ctx, conn, "project", "proj_")
}

// NextChannelID reserves a channel id.
func NextChannelID(ctx context.Context, conn *sql.Conn) (string, error) {
	return nextCounter(ctx, conn, "notification_channel", "chan_")
}

// NextScheduleID reserves a schedule id.
func NextScheduleID(ctx context.Context, conn *sql.Conn) (string, error) {
	return nextCounter(ctx, conn, "schedule", "sched_")
}

func nextCounter(ctx context.Context, conn *sql.Conn, name, prefix string) (string, error) {
	var value int
	if err := conn.QueryRowContext(ctx, "UPDATE counters SET value = value + 1 WHERE name = ? RETURNING value", name).Scan(&value); err != nil {
		return "", err
	}
	return fmt.Sprintf("%s%03d", prefix, value), nil
}

func nextScopedID(ctx context.Context, conn *sql.Conn, projectID, kind, prefix string) (string, error) {
	var value int
	if err := conn.QueryRowContext(ctx,
		`INSERT INTO scoped_counters (project_id, kind, value) VALUES (?, ?, 1)
		 ON CONFLICT(project_id, kind) DO UPDATE SET value = value + 1
		 RETURNING value`,
		projectID, kind).Scan(&value); err != nil {
		return "", err
	}
	return fmt.Sprintf("%s%03d", prefix, value), nil
}

// NextFactID reserves a fact id.
func NextFactID(ctx context.Context, conn *sql.Conn, projectID string) (string, error) {
	return nextScopedID(ctx, conn, projectID, "fact", "f")
}

// NextIntentID reserves an intent id.
func NextIntentID(ctx context.Context, conn *sql.Conn, projectID string) (string, error) {
	return nextScopedID(ctx, conn, projectID, "intent", "i")
}

// NextHintID reserves a hint id.
func NextHintID(ctx context.Context, conn *sql.Conn, projectID string) (string, error) {
	return nextScopedID(ctx, conn, projectID, "hint", "h")
}

// ProjectRow is a projects table row.
type ProjectRow struct {
	ID                      string
	Title                   string
	Status                  string
	BootstrapEnabled        bool
	MaxSteps                *int
	NetworkAllowlistEnabled bool
	NetworkAllowlist        []string
	ScheduleID              *string
	CreatedAt               string
	ReasonWorker            *string
	ReasonTrigger           *string
	ReasonStartedAt         *string
	ReasonLastHeartbeat     *string
}

const projectColumns = "id, title, status, bootstrap_enabled, max_steps, network_allowlist_enabled, network_allowlist, schedule_id, created_at, reason_worker, reason_trigger, reason_started_at, reason_last_heartbeat_at"

// DecodeNetworkAllowlist parses the JSON allowlist column into a non-nil slice.
func DecodeNetworkAllowlist(raw string) []string {
	var list []string
	if err := json.Unmarshal([]byte(raw), &list); err != nil || list == nil {
		return []string{}
	}
	return list
}

// EncodeNetworkAllowlist serializes an allowlist slice to JSON.
func EncodeNetworkAllowlist(list []string) string {
	if len(list) == 0 {
		return "[]"
	}
	encoded, err := json.Marshal(list)
	if err != nil {
		return "[]"
	}
	return string(encoded)
}

func scanProject(scanner interface{ Scan(...any) error }) (*ProjectRow, error) {
	row := &ProjectRow{}
	var bootstrap, allowlistEnabled int
	var allowlistRaw string
	var maxSteps sql.NullInt64
	var scheduleID sql.NullString
	var reasonWorker, reasonTrigger, reasonStarted, reasonHeartbeat sql.NullString
	if err := scanner.Scan(
		&row.ID, &row.Title, &row.Status, &bootstrap, &maxSteps, &allowlistEnabled, &allowlistRaw, &scheduleID, &row.CreatedAt,
		&reasonWorker, &reasonTrigger, &reasonStarted, &reasonHeartbeat,
	); err != nil {
		return nil, err
	}
	if scheduleID.Valid {
		value := scheduleID.String
		row.ScheduleID = &value
	}
	row.BootstrapEnabled = bootstrap != 0
	row.NetworkAllowlistEnabled = allowlistEnabled != 0
	row.NetworkAllowlist = DecodeNetworkAllowlist(allowlistRaw)
	if maxSteps.Valid {
		value := int(maxSteps.Int64)
		row.MaxSteps = &value
	}
	if reasonWorker.Valid {
		value := reasonWorker.String
		row.ReasonWorker = &value
	}
	if reasonTrigger.Valid {
		value := reasonTrigger.String
		row.ReasonTrigger = &value
	}
	if reasonStarted.Valid {
		value := reasonStarted.String
		row.ReasonStartedAt = &value
	}
	if reasonHeartbeat.Valid {
		value := reasonHeartbeat.String
		row.ReasonLastHeartbeat = &value
	}
	return row, nil
}

// GetProjectOr404 loads one project.
func GetProjectOr404(ctx context.Context, conn *sql.Conn, projectID string) (*ProjectRow, error) {
	row, err := scanProject(conn.QueryRowContext(ctx, "SELECT "+projectColumns+" FROM projects WHERE id = ?", projectID))
	if err != nil {
		if err == sql.ErrNoRows {
			return nil, NotFound("Project not found")
		}
		return nil, err
	}
	return row, nil
}

// CheckProjectRunnable allows active and blocked projects.
func CheckProjectRunnable(ctx context.Context, conn *sql.Conn, projectID string) (*ProjectRow, error) {
	row, err := GetProjectOr404(ctx, conn, projectID)
	if err != nil {
		return nil, err
	}
	if row.Status != "active" && row.Status != "blocked" {
		return nil, Forbidden("Project is " + row.Status)
	}
	return row, nil
}

// CheckProjectHintWritable allows every status.
func CheckProjectHintWritable(ctx context.Context, conn *sql.Conn, projectID string) (*ProjectRow, error) {
	return GetProjectOr404(ctx, conn, projectID)
}

// CheckProjectCompleted requires the completed status.
func CheckProjectCompleted(ctx context.Context, conn *sql.Conn, projectID string) (*ProjectRow, error) {
	row, err := GetProjectOr404(ctx, conn, projectID)
	if err != nil {
		return nil, err
	}
	if row.Status != "completed" {
		return nil, Forbidden("Project is " + row.Status)
	}
	return row, nil
}

// ValidateFactsExist checks each fact id.
func ValidateFactsExist(ctx context.Context, conn *sql.Conn, projectID string, factIDs []string) error {
	if len(factIDs) == 0 {
		return nil
	}
	if len(factIDs) == 1 {
		var one int
		if err := conn.QueryRowContext(ctx, "SELECT 1 FROM facts WHERE id = ? AND project_id = ?", factIDs[0], projectID).Scan(&one); err != nil {
			if err == sql.ErrNoRows {
				return NotFound("Fact " + factIDs[0] + " not found")
			}
			return err
		}
		return nil
	}
	placeholders := strings.Repeat("?,", len(factIDs))
	placeholders = placeholders[:len(placeholders)-1]
	args := make([]any, 0, len(factIDs)+1)
	args = append(args, projectID)
	for _, factID := range factIDs {
		args = append(args, factID)
	}
	rows, err := conn.QueryContext(ctx, "SELECT id FROM facts WHERE project_id = ? AND id IN ("+placeholders+")", args...)
	if err != nil {
		return err
	}
	found := make(map[string]struct{}, len(factIDs))
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		found[id] = struct{}{}
	}
	rows.Close()
	for _, factID := range factIDs {
		if _, ok := found[factID]; !ok {
			return NotFound("Fact " + factID + " not found")
		}
	}
	return nil
}

// ValidateGoalNotInSources rejects `goal` as a source.
func ValidateGoalNotInSources(factIDs []string) error {
	for _, factID := range factIDs {
		if factID == "goal" {
			return BadRequest("goal cannot be used in from")
		}
	}
	return nil
}

// ValidateIntentCreatorWorker keeps creator and worker aligned.
func ValidateIntentCreatorWorker(creator string, worker *string) error {
	if worker != nil && *worker != creator {
		return BadRequest("worker must be null or equal to creator")
	}
	return nil
}

// IntentRow is an intents table row.
type IntentRow struct {
	ID              string
	ToFactID        *string
	Description     string
	Creator         string
	Worker          *string
	LastHeartbeatAt *string
	CreatedAt       string
	ConcludedAt     *string
}

const intentColumns = "id, to_fact_id, description, creator, worker, last_heartbeat_at, created_at, concluded_at"

func scanIntent(scanner interface{ Scan(...any) error }) (*IntentRow, error) {
	row := &IntentRow{}
	var toFact, worker, heartbeat, concluded sql.NullString
	if err := scanner.Scan(&row.ID, &toFact, &row.Description, &row.Creator, &worker, &heartbeat, &row.CreatedAt, &concluded); err != nil {
		return nil, err
	}
	if toFact.Valid {
		value := toFact.String
		row.ToFactID = &value
	}
	if worker.Valid {
		value := worker.String
		row.Worker = &value
	}
	if heartbeat.Valid {
		value := heartbeat.String
		row.LastHeartbeatAt = &value
	}
	if concluded.Valid {
		value := concluded.String
		row.ConcludedAt = &value
	}
	return row, nil
}

// GetIntentOr404 loads an intent.
func GetIntentOr404(ctx context.Context, conn *sql.Conn, projectID, intentID string) (*IntentRow, error) {
	row, err := scanIntent(conn.QueryRowContext(ctx, "SELECT "+intentColumns+" FROM intents WHERE id = ? AND project_id = ?", intentID, projectID))
	if err != nil {
		if err == sql.ErrNoRows {
			return nil, NotFound("Intent not found")
		}
		return nil, err
	}
	return row, nil
}

// GetClaimableOpenIntentOr404 loads an intent the worker may claim or conclude.
func GetClaimableOpenIntentOr404(ctx context.Context, conn *sql.Conn, projectID, intentID, worker string) (*IntentRow, error) {
	if err := ExpireWorkers(ctx, conn, &projectID); err != nil {
		return nil, err
	}
	row, err := GetIntentOr404(ctx, conn, projectID, intentID)
	if err != nil {
		return nil, err
	}
	if row.ToFactID != nil {
		return nil, Conflict("Intent already concluded")
	}
	if row.Worker != nil && *row.Worker != worker {
		return nil, Conflict("Intent is currently claimed by " + *row.Worker)
	}
	return row, nil
}

// GetReleasableOpenIntentOr404 loads an intent the worker may release.
func GetReleasableOpenIntentOr404(ctx context.Context, conn *sql.Conn, projectID, intentID, worker string) (*IntentRow, error) {
	if err := ExpireWorkers(ctx, conn, &projectID); err != nil {
		return nil, err
	}
	row, err := GetIntentOr404(ctx, conn, projectID, intentID)
	if err != nil {
		return nil, err
	}
	if row.ToFactID != nil {
		return nil, Conflict("Intent already concluded")
	}
	if row.Worker == nil {
		return row, nil
	}
	if *row.Worker != worker {
		return nil, Conflict("Intent is currently claimed by " + *row.Worker)
	}
	return row, nil
}

// GetCompletionIntentOr409 loads the goal edge.
func GetCompletionIntentOr409(ctx context.Context, conn *sql.Conn, projectID string) (*IntentRow, error) {
	rows, err := conn.QueryContext(ctx, "SELECT "+intentColumns+" FROM intents WHERE project_id = ? AND to_fact_id = 'goal'", projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var found []*IntentRow
	for rows.Next() {
		row, err := scanIntent(rows)
		if err != nil {
			return nil, err
		}
		found = append(found, row)
	}
	if len(found) == 0 {
		return nil, Conflict("Completed project is missing its completion intent")
	}
	if len(found) > 1 {
		return nil, Conflict("Completed project has multiple completion intents")
	}
	return found[0], nil
}

// IntentToModel renders an intent with its sources.
func IntentToModel(ctx context.Context, conn *sql.Conn, row *IntentRow, projectID string) (*Intent, error) {
	sources, err := conn.QueryContext(ctx, "SELECT fact_id FROM intent_sources WHERE intent_id = ? AND project_id = ? ORDER BY rowid", row.ID, projectID)
	if err != nil {
		return nil, err
	}
	defer sources.Close()
	from := []string{}
	for sources.Next() {
		var factID string
		if err := sources.Scan(&factID); err != nil {
			return nil, err
		}
		from = append(from, factID)
	}
	sources.Close()
	assetIDs, err := IntentAssetIDs(ctx, conn, projectID, row.ID)
	if err != nil {
		return nil, err
	}
	return &Intent{
		ID: row.ID, From: from, To: row.ToFactID, Description: row.Description, Creator: row.Creator,
		Worker: row.Worker, LastHeartbeatAt: row.LastHeartbeatAt, CreatedAt: row.CreatedAt, ConcludedAt: row.ConcludedAt,
		AssetIDs: assetIDs,
	}, nil
}

// BuildIntents renders every intent of a project in two indexed queries instead of N+1.
func BuildIntents(ctx context.Context, conn *sql.Conn, projectID string) ([]Intent, error) {
	rows, err := conn.QueryContext(ctx, "SELECT "+intentColumns+" FROM intents WHERE project_id = ? ORDER BY created_at", projectID)
	if err != nil {
		return nil, err
	}
	intents := []Intent{}
	for rows.Next() {
		row, err := scanIntent(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		intents = append(intents, Intent{
			ID: row.ID, From: []string{}, To: row.ToFactID, Description: row.Description, Creator: row.Creator,
			Worker: row.Worker, LastHeartbeatAt: row.LastHeartbeatAt, CreatedAt: row.CreatedAt, ConcludedAt: row.ConcludedAt,
			AssetIDs: []string{},
		})
	}
	rows.Close()
	if len(intents) == 0 {
		return intents, nil
	}

	sourceRows, err := conn.QueryContext(ctx, "SELECT intent_id, fact_id FROM intent_sources WHERE project_id = ? ORDER BY rowid", projectID)
	if err != nil {
		return nil, err
	}
	defer sourceRows.Close()

	byID := make(map[string]int, len(intents))
	for i := range intents {
		byID[intents[i].ID] = i
	}
	for sourceRows.Next() {
		var intentID, factID string
		if err := sourceRows.Scan(&intentID, &factID); err != nil {
			return nil, err
		}
		if idx, ok := byID[intentID]; ok {
			intents[idx].From = append(intents[idx].From, factID)
		}
	}
	sourceRows.Close()

	assetRows, err := conn.QueryContext(ctx, "SELECT intent_id, asset_id FROM intent_assets WHERE project_id = ? ORDER BY rowid", projectID)
	if err != nil {
		return nil, err
	}
	defer assetRows.Close()
	for assetRows.Next() {
		var intentID, assetID string
		if err := assetRows.Scan(&intentID, &assetID); err != nil {
			return nil, err
		}
		if idx, ok := byID[intentID]; ok {
			intents[idx].AssetIDs = append(intents[idx].AssetIDs, assetID)
		}
	}
	return intents, nil
}

func getTimeout(ctx context.Context, conn *sql.Conn, column string) (int, error) {
	var value int
	err := conn.QueryRowContext(ctx, "SELECT "+column+" FROM settings WHERE rowid = 1").Scan(&value)
	return value, err
}

func getTimeouts(ctx context.Context, conn *sql.Conn) (intentTimeout, reasonTimeout int, err error) {
	err = conn.QueryRowContext(ctx, "SELECT intent_timeout, reason_timeout FROM settings WHERE rowid = 1").Scan(&intentTimeout, &reasonTimeout)
	return intentTimeout, reasonTimeout, err
}

func cutoffTimestamp(now time.Time, timeoutSeconds int) string {
	return now.UTC().Add(-time.Duration(timeoutSeconds) * time.Second).Format("2006-01-02T15:04:05Z")
}

// CheckLeaseExpiry checks via partial indexes whether any intent or reason lease
// is already expired, and returns the earliest future instant at which an active
// lease could expire (zero when no active leases exist).
func CheckLeaseExpiry(ctx context.Context, conn *sql.Conn, projectID *string) (expired bool, nextExpiry time.Time, err error) {
	intentTimeout, reasonTimeout, err := getTimeouts(ctx, conn)
	if err != nil {
		return false, time.Time{}, err
	}
	now := time.Now().UTC()
	intentCutoff := cutoffTimestamp(now, intentTimeout)
	reasonCutoff := cutoffTimestamp(now, reasonTimeout)

	var minIntent, minReason sql.NullString
	if projectID == nil {
		err = conn.QueryRowContext(ctx, `
			SELECT
				(SELECT MIN(last_heartbeat_at) FROM intents WHERE to_fact_id IS NULL AND worker IS NOT NULL AND last_heartbeat_at IS NOT NULL),
				(SELECT MIN(reason_last_heartbeat_at) FROM projects WHERE reason_worker IS NOT NULL AND reason_last_heartbeat_at IS NOT NULL)`).
			Scan(&minIntent, &minReason)
	} else {
		err = conn.QueryRowContext(ctx, `
			SELECT
				(SELECT MIN(last_heartbeat_at) FROM intents WHERE project_id = ? AND to_fact_id IS NULL AND worker IS NOT NULL AND last_heartbeat_at IS NOT NULL),
				(SELECT reason_last_heartbeat_at FROM projects WHERE id = ? AND reason_worker IS NOT NULL AND reason_last_heartbeat_at IS NOT NULL)`,
			*projectID, *projectID).
			Scan(&minIntent, &minReason)
	}
	if err != nil {
		return false, time.Time{}, err
	}
	if minIntent.Valid {
		if minIntent.String < intentCutoff {
			return true, time.Time{}, nil
		}
		if ts, parseErr := time.Parse("2006-01-02T15:04:05Z", minIntent.String); parseErr == nil {
			exp := ts.Add(time.Duration(intentTimeout) * time.Second)
			if nextExpiry.IsZero() || exp.Before(nextExpiry) {
				nextExpiry = exp
			}
		} else {
			nextExpiry = now
		}
	}
	if minReason.Valid {
		if minReason.String < reasonCutoff {
			return true, time.Time{}, nil
		}
		if ts, parseErr := time.Parse("2006-01-02T15:04:05Z", minReason.String); parseErr == nil {
			exp := ts.Add(time.Duration(reasonTimeout) * time.Second)
			if nextExpiry.IsZero() || exp.Before(nextExpiry) {
				nextExpiry = exp
			}
		} else {
			nextExpiry = now
		}
	}
	return false, nextExpiry, nil
}

// HasExpiredLeases checks via partial indexes whether any intent or reason lease is stale.
func HasExpiredLeases(ctx context.Context, conn *sql.Conn, projectID *string) (bool, error) {
	expired, _, err := CheckLeaseExpiry(ctx, conn, projectID)
	return expired, err
}

// ExpireWorkers releases stale intent claims.
func ExpireWorkers(ctx context.Context, conn *sql.Conn, projectID *string) error {
	timeout, err := getTimeout(ctx, conn, "intent_timeout")
	if err != nil {
		return err
	}
	cutoff := cutoffTimestamp(time.Now(), timeout)
	if projectID != nil {
		_, err = conn.ExecContext(ctx, `UPDATE intents SET worker = NULL
			WHERE project_id = ? AND to_fact_id IS NULL AND worker IS NOT NULL AND last_heartbeat_at IS NOT NULL
			  AND last_heartbeat_at < ?`, *projectID, cutoff)
		return err
	}
	_, err = conn.ExecContext(ctx, `UPDATE intents SET worker = NULL
		WHERE to_fact_id IS NULL AND worker IS NOT NULL AND last_heartbeat_at IS NOT NULL
		  AND last_heartbeat_at < ?`, cutoff)
	return err
}

// ExpireReasonLeases releases stale reason leases.
func ExpireReasonLeases(ctx context.Context, conn *sql.Conn, projectID *string) error {
	timeout, err := getTimeout(ctx, conn, "reason_timeout")
	if err != nil {
		return err
	}
	cutoff := cutoffTimestamp(time.Now(), timeout)
	if projectID != nil {
		_, err = conn.ExecContext(ctx, `UPDATE projects
			SET reason_worker = NULL, reason_trigger = NULL, reason_started_at = NULL, reason_last_heartbeat_at = NULL
			WHERE id = ? AND reason_worker IS NOT NULL AND reason_last_heartbeat_at IS NOT NULL
			  AND reason_last_heartbeat_at < ?`, *projectID, cutoff)
		return err
	}
	_, err = conn.ExecContext(ctx, `UPDATE projects
		SET reason_worker = NULL, reason_trigger = NULL, reason_started_at = NULL, reason_last_heartbeat_at = NULL
		WHERE reason_worker IS NOT NULL AND reason_last_heartbeat_at IS NOT NULL
		  AND reason_last_heartbeat_at < ?`, cutoff)
	return err
}

// ProjectReasonFromRow renders the reason lease.
func ProjectReasonFromRow(row *ProjectRow) *ProjectReason {
	if row.ReasonWorker == nil {
		return nil
	}
	return &ProjectReason{
		Worker: *row.ReasonWorker, Trigger: row.ReasonTrigger,
		StartedAt: row.ReasonStartedAt, LastHeartbeatAt: row.ReasonLastHeartbeat,
	}
}

// ProjectMetaFromRow renders the project header.
func ProjectMetaFromRow(row *ProjectRow) ProjectMeta {
	allowlist := row.NetworkAllowlist
	if allowlist == nil {
		allowlist = []string{}
	}
	return ProjectMeta{
		ID: row.ID, Title: row.Title, Status: row.Status, BootstrapEnabled: row.BootstrapEnabled,
		MaxSteps: row.MaxSteps, NetworkAllowlistEnabled: row.NetworkAllowlistEnabled, NetworkAllowlist: allowlist,
		ScheduleID: row.ScheduleID, CreatedAt: row.CreatedAt, Reason: ProjectReasonFromRow(row),
	}
}

// ClearProjectReason drops the reason lease.
func ClearProjectReason(ctx context.Context, conn *sql.Conn, projectID string) error {
	_, err := conn.ExecContext(ctx, `UPDATE projects
		SET reason_worker = NULL, reason_trigger = NULL, reason_started_at = NULL, reason_last_heartbeat_at = NULL
		WHERE id = ?`, projectID)
	return err
}

func countIntents(ctx context.Context, conn *sql.Conn, projectID string) (declared, open int, err error) {
	err = conn.QueryRowContext(ctx, `SELECT COUNT(*), COALESCE(SUM(CASE WHEN to_fact_id IS NULL THEN 1 ELSE 0 END), 0)
		FROM intents WHERE project_id = ?`, projectID).Scan(&declared, &open)
	return declared, open, err
}

// StepBudgetExhausted reports a spent intent budget.
func StepBudgetExhausted(ctx context.Context, conn *sql.Conn, projectID string) (bool, error) {
	var maxSteps sql.NullInt64
	if err := conn.QueryRowContext(ctx, "SELECT max_steps FROM projects WHERE id = ?", projectID).Scan(&maxSteps); err != nil {
		if err == sql.ErrNoRows {
			return false, nil
		}
		return false, err
	}
	if !maxSteps.Valid {
		return false, nil
	}
	declared, _, err := countIntents(ctx, conn, projectID)
	if err != nil {
		return false, err
	}
	return declared >= int(maxSteps.Int64), nil
}

// EnforceStepLimit blocks a drained project whose budget is spent.
func EnforceStepLimit(ctx context.Context, conn *sql.Conn, projectID string) (bool, error) {
	var status string
	var maxSteps sql.NullInt64
	if err := conn.QueryRowContext(ctx, "SELECT status, max_steps FROM projects WHERE id = ?", projectID).Scan(&status, &maxSteps); err != nil {
		if err == sql.ErrNoRows {
			return false, nil
		}
		return false, err
	}
	if status != "active" || !maxSteps.Valid {
		return false, nil
	}
	declared, open, err := countIntents(ctx, conn, projectID)
	if err != nil {
		return false, err
	}
	if declared < int(maxSteps.Int64) || open > 0 {
		return false, nil
	}
	if _, err := conn.ExecContext(ctx, "UPDATE projects SET status = 'blocked' WHERE id = ?", projectID); err != nil {
		return false, err
	}
	if err := ClearProjectReason(ctx, conn, projectID); err != nil {
		return false, err
	}
	return true, nil
}
