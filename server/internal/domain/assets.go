package domain

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/netip"
	"net/url"
	"sort"
	"strconv"
	"strings"
)

// IsAssetKind reports whether a kind is accepted.
func IsAssetKind(kind string) bool { return assetKinds[kind] }

// Asset kinds, ordered from the widest scope to the narrowest.
const (
	AssetRootDomain = "root_domain"
	AssetSubdomain  = "subdomain"
	AssetIP         = "ip"
	AssetService    = "service"
	AssetApp        = "app"
	AssetEndpoint   = "endpoint"
)

// AssetKinds is the accepted kind list in hierarchy order.
var AssetKinds = []string{AssetRootDomain, AssetSubdomain, AssetIP, AssetService, AssetApp, AssetEndpoint}

var assetKinds = func() map[string]bool {
	set := make(map[string]bool, len(AssetKinds))
	for _, kind := range AssetKinds {
		set[kind] = true
	}
	return set
}()

// Coverage states derived from the intents anchored to an asset.
const (
	CoverageUntested   = "untested"
	CoverageInProgress = "in_progress"
	CoverageTested     = "tested"
)

const (
	maxAssetValueLen = 512
	maxAssetAttrs    = 32
	maxAssetAttrKey  = 64
	maxAssetAttrVal  = 1024
)

// Asset is one deduplicated node of the project asset graph.
type Asset struct {
	ID        string            `json:"id"`
	Kind      string            `json:"kind"`
	Value     string            `json:"value"`
	ParentID  *string           `json:"parent_id"`
	Attrs     map[string]string `json:"attrs"`
	Source    string            `json:"source"`
	CreatedAt string            `json:"created_at"`
	UpdatedAt string            `json:"updated_at"`
	IntentIDs []string          `json:"intent_ids"`
	FactIDs   []string          `json:"fact_ids"`
	Coverage  string            `json:"coverage"`
}

// AssetFilter narrows a project asset listing.
type AssetFilter struct {
	Kind     string
	Coverage string
	Query    string
	Limit    int
}

// UpsertAssetRequest creates or refreshes one asset and optionally anchors it.
type UpsertAssetRequest struct {
	Kind      string            `json:"kind"`
	Value     string            `json:"value"`
	ParentID  *string           `json:"parent_id"`
	Attrs     map[string]string `json:"attrs"`
	Source    string            `json:"source"`
	IntentIDs []string          `json:"intent_ids"`
	FactIDs   []string          `json:"fact_ids"`
}

// Validate normalizes the payload and rejects unknown kinds, blank values and
// oversized attributes. The normalized value is written back to the request.
func (request *UpsertAssetRequest) Validate() *ValidationError {
	request.Kind = strings.TrimSpace(request.Kind)
	if !assetKinds[request.Kind] {
		return fieldError("kind", "Input should be one of "+strings.Join(AssetKinds, ", "), request.Kind)
	}
	value, validation := NormalizeAssetValue(request.Kind, request.Value)
	if validation != nil {
		return validation
	}
	request.Value = value
	if request.ParentID != nil {
		parent := strings.TrimSpace(*request.ParentID)
		if parent == "" {
			request.ParentID = nil
		} else {
			request.ParentID = &parent
		}
	}
	request.Source = strings.TrimSpace(request.Source)
	if len(request.Attrs) > maxAssetAttrs {
		return fieldError("attrs", "attrs must not hold more than 32 entries", len(request.Attrs))
	}
	cleaned := map[string]string{}
	for key, value := range request.Attrs {
		trimmedKey := strings.TrimSpace(key)
		if trimmedKey == "" || len(trimmedKey) > maxAssetAttrKey {
			return fieldError("attrs", "attr keys must be 1 to 64 characters", key)
		}
		if len(value) > maxAssetAttrVal {
			return fieldError("attrs", "attr values must not exceed 1024 characters", key)
		}
		cleaned[trimmedKey] = value
	}
	request.Attrs = cleaned
	var validation2 *ValidationError
	if request.IntentIDs, validation2 = normalizeIDList("intent_ids", request.IntentIDs); validation2 != nil {
		return validation2
	}
	if request.FactIDs, validation2 = normalizeIDList("fact_ids", request.FactIDs); validation2 != nil {
		return validation2
	}
	return nil
}

func normalizeIDList(field string, ids []string) ([]string, *ValidationError) {
	if ids == nil {
		return nil, nil
	}
	seen := map[string]bool{}
	cleaned := make([]string, 0, len(ids))
	for index, id := range ids {
		text := strings.TrimSpace(id)
		if text == "" {
			return nil, fieldError(field+"."+strconv.Itoa(index), "Input should not be blank", id)
		}
		if seen[text] {
			continue
		}
		seen[text] = true
		cleaned = append(cleaned, text)
	}
	return cleaned, nil
}

// NormalizeAssetValue canonicalizes a value so equal observations deduplicate.
func NormalizeAssetValue(kind, raw string) (string, *ValidationError) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", fieldError("value", "must not be empty", raw)
	}
	if len(trimmed) > maxAssetValueLen {
		return "", fieldError("value", "value must not exceed 512 characters", raw)
	}
	if strings.ContainsAny(trimmed, " \t\r\n") {
		return "", fieldError("value", "whitespace is not allowed", raw)
	}
	switch kind {
	case AssetRootDomain, AssetSubdomain:
		if strings.Contains(trimmed, "://") {
			return "", fieldError("value", "do not include a URL scheme", raw)
		}
		if strings.ContainsAny(trimmed, ":/") {
			return "", fieldError("value", "ports and paths are not allowed", raw)
		}
		domain := strings.ToLower(strings.TrimSuffix(trimmed, "."))
		if !isValidDomain(domain, false) {
			return "", fieldError("value", "must be a domain name", raw)
		}
		return domain, nil
	case AssetIP:
		if strings.HasPrefix(trimmed, "[") && strings.HasSuffix(trimmed, "]") {
			trimmed = trimmed[1 : len(trimmed)-1]
		}
		addr, err := netip.ParseAddr(trimmed)
		if err != nil || addr.Zone() != "" {
			return "", fieldError("value", "must be an IPv4 or IPv6 address", raw)
		}
		return addr.String(), nil
	default:
		return trimmed, nil
	}
}

// NextAssetID reserves an asset id.
func NextAssetID(ctx context.Context, conn *sql.Conn, projectID string) (string, error) {
	return nextScopedID(ctx, conn, projectID, "asset", "a")
}

const assetColumns = "id, kind, value, parent_id, attrs, source, created_at, updated_at"

func scanAsset(scanner interface{ Scan(...any) error }) (*Asset, error) {
	asset := &Asset{Attrs: map[string]string{}, IntentIDs: []string{}, FactIDs: []string{}}
	var parent sql.NullString
	var attrs string
	if err := scanner.Scan(&asset.ID, &asset.Kind, &asset.Value, &parent, &attrs, &asset.Source, &asset.CreatedAt, &asset.UpdatedAt); err != nil {
		return nil, err
	}
	if parent.Valid {
		value := parent.String
		asset.ParentID = &value
	}
	if err := json.Unmarshal([]byte(attrs), &asset.Attrs); err != nil || asset.Attrs == nil {
		asset.Attrs = map[string]string{}
	}
	return asset, nil
}

// GetAssetOr404 loads one asset with its anchors and coverage.
func GetAssetOr404(ctx context.Context, conn *sql.Conn, projectID, assetID string) (*Asset, error) {
	asset, err := scanAsset(conn.QueryRowContext(ctx,
		"SELECT "+assetColumns+" FROM assets WHERE id = ? AND project_id = ?", assetID, projectID))
	if err != nil {
		if err == sql.ErrNoRows {
			return nil, NotFound("Asset not found")
		}
		return nil, err
	}
	if err := attachAnchors(ctx, conn, projectID, []*Asset{asset}); err != nil {
		return nil, err
	}
	return asset, nil
}

// BuildAssets renders every asset of a project with anchors and coverage.
func BuildAssets(ctx context.Context, conn *sql.Conn, projectID string) ([]Asset, error) {
	rows, err := conn.QueryContext(ctx, "SELECT "+assetColumns+" FROM assets WHERE project_id = ? ORDER BY kind, value, id", projectID)
	if err != nil {
		return nil, err
	}
	assets := []Asset{}
	pointers := []*Asset{}
	for rows.Next() {
		asset, err := scanAsset(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		assets = append(assets, *asset)
	}
	rows.Close()
	for index := range assets {
		pointers = append(pointers, &assets[index])
	}
	if err := attachAnchors(ctx, conn, projectID, pointers); err != nil {
		return nil, err
	}
	return assets, nil
}

// FilterAssets applies a filter in memory; the project asset set stays small.
func FilterAssets(assets []Asset, filter AssetFilter) []Asset {
	kind := strings.TrimSpace(filter.Kind)
	coverage := strings.TrimSpace(filter.Coverage)
	query := strings.ToLower(strings.TrimSpace(filter.Query))
	filtered := make([]Asset, 0, len(assets))
	for _, asset := range assets {
		if kind != "" && asset.Kind != kind {
			continue
		}
		if coverage != "" && coverage != "all" && asset.Coverage != coverage {
			continue
		}
		if query != "" && !strings.Contains(strings.ToLower(asset.Value), query) && !strings.Contains(strings.ToLower(asset.Kind), query) {
			continue
		}
		filtered = append(filtered, asset)
	}
	if filter.Limit > 0 && len(filtered) > filter.Limit {
		filtered = filtered[:filter.Limit]
	}
	return filtered
}

func attachAnchors(ctx context.Context, conn *sql.Conn, projectID string, assets []*Asset) error {
	if len(assets) == 0 {
		return nil
	}
	byID := make(map[string]*Asset, len(assets))
	for _, asset := range assets {
		asset.Coverage = CoverageUntested
		byID[asset.ID] = asset
	}
	intentRows, err := conn.QueryContext(ctx, `
		SELECT ia.asset_id, ia.intent_id, i.to_fact_id IS NOT NULL
		FROM intent_assets ia
		JOIN intents i ON i.id = ia.intent_id AND i.project_id = ia.project_id
		WHERE ia.project_id = ?
		ORDER BY ia.rowid`, projectID)
	if err != nil {
		return err
	}
	for intentRows.Next() {
		var assetID, intentID string
		var concluded int
		if err := intentRows.Scan(&assetID, &intentID, &concluded); err != nil {
			intentRows.Close()
			return err
		}
		asset, ok := byID[assetID]
		if !ok {
			continue
		}
		asset.IntentIDs = append(asset.IntentIDs, intentID)
		if concluded != 0 {
			asset.Coverage = CoverageTested
		} else if asset.Coverage == CoverageUntested {
			asset.Coverage = CoverageInProgress
		}
	}
	intentRows.Close()

	factRows, err := conn.QueryContext(ctx,
		"SELECT asset_id, fact_id FROM fact_assets WHERE project_id = ? ORDER BY rowid", projectID)
	if err != nil {
		return err
	}
	for factRows.Next() {
		var assetID, factID string
		if err := factRows.Scan(&assetID, &factID); err != nil {
			factRows.Close()
			return err
		}
		if asset, ok := byID[assetID]; ok {
			asset.FactIDs = append(asset.FactIDs, factID)
		}
	}
	factRows.Close()
	return nil
}

// AssetCoverage summarizes the coverage states of a project asset set.
type AssetCoverage struct {
	Total      int `json:"total"`
	Tested     int `json:"tested"`
	InProgress int `json:"in_progress"`
	Untested   int `json:"untested"`
}

// SummarizeAssetCoverage counts each coverage state.
func SummarizeAssetCoverage(assets []Asset) AssetCoverage {
	summary := AssetCoverage{Total: len(assets)}
	for _, asset := range assets {
		switch asset.Coverage {
		case CoverageTested:
			summary.Tested++
		case CoverageInProgress:
			summary.InProgress++
		default:
			summary.Untested++
		}
	}
	return summary
}

// ValidateAssetsExist checks each asset id belongs to the project.
func ValidateAssetsExist(ctx context.Context, conn *sql.Conn, projectID string, assetIDs []string) error {
	if len(assetIDs) == 0 {
		return nil
	}
	placeholders := strings.Repeat("?,", len(assetIDs))
	placeholders = placeholders[:len(placeholders)-1]
	args := make([]any, 0, len(assetIDs)+1)
	args = append(args, projectID)
	for _, assetID := range assetIDs {
		args = append(args, assetID)
	}
	rows, err := conn.QueryContext(ctx, "SELECT id FROM assets WHERE project_id = ? AND id IN ("+placeholders+")", args...)
	if err != nil {
		return err
	}
	found := make(map[string]struct{}, len(assetIDs))
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		found[id] = struct{}{}
	}
	rows.Close()
	for _, assetID := range assetIDs {
		if _, ok := found[assetID]; !ok {
			return NotFound("Asset " + assetID + " not found")
		}
	}
	return nil
}

// ValidateIntentsExist checks each intent id belongs to the project.
func ValidateIntentsExist(ctx context.Context, conn *sql.Conn, projectID string, intentIDs []string) error {
	if len(intentIDs) == 0 {
		return nil
	}
	placeholders := strings.Repeat("?,", len(intentIDs))
	placeholders = placeholders[:len(placeholders)-1]
	args := make([]any, 0, len(intentIDs)+1)
	args = append(args, projectID)
	for _, intentID := range intentIDs {
		args = append(args, intentID)
	}
	rows, err := conn.QueryContext(ctx, "SELECT id FROM intents WHERE project_id = ? AND id IN ("+placeholders+")", args...)
	if err != nil {
		return err
	}
	found := make(map[string]struct{}, len(intentIDs))
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		found[id] = struct{}{}
	}
	rows.Close()
	for _, intentID := range intentIDs {
		if _, ok := found[intentID]; !ok {
			return NotFound("Intent " + intentID + " not found")
		}
	}
	return nil
}

// LinkIntentAssets anchors an intent to assets, ignoring existing pairs.
func LinkIntentAssets(ctx context.Context, conn *sql.Conn, projectID, intentID string, assetIDs []string) error {
	for _, assetID := range assetIDs {
		if _, err := conn.ExecContext(ctx,
			"INSERT OR IGNORE INTO intent_assets (intent_id, project_id, asset_id) VALUES (?, ?, ?)",
			intentID, projectID, assetID); err != nil {
			return err
		}
	}
	return nil
}

// LinkFactAssets anchors a fact to assets, ignoring existing pairs.
func LinkFactAssets(ctx context.Context, conn *sql.Conn, projectID, factID string, assetIDs []string) error {
	for _, assetID := range assetIDs {
		if _, err := conn.ExecContext(ctx,
			"INSERT OR IGNORE INTO fact_assets (fact_id, project_id, asset_id) VALUES (?, ?, ?)",
			factID, projectID, assetID); err != nil {
			return err
		}
	}
	return nil
}

// IntentAssetIDs lists the assets anchored to one intent.
func IntentAssetIDs(ctx context.Context, conn *sql.Conn, projectID, intentID string) ([]string, error) {
	rows, err := conn.QueryContext(ctx,
		"SELECT asset_id FROM intent_assets WHERE intent_id = ? AND project_id = ? ORDER BY rowid", intentID, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	ids := []string{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, nil
}

// InheritIntentAssetsToFact copies the intent anchors onto the fact it produced.
func InheritIntentAssetsToFact(ctx context.Context, conn *sql.Conn, projectID, intentID, factID string) error {
	assetIDs, err := IntentAssetIDs(ctx, conn, projectID, intentID)
	if err != nil {
		return err
	}
	return LinkFactAssets(ctx, conn, projectID, factID, assetIDs)
}

// UpsertAsset deduplicates one observation, merges attributes and anchors it.
// The returned asset is the stored row with anchors and coverage; created
// reports whether the row was inserted rather than refreshed.
func UpsertAsset(ctx context.Context, conn *sql.Conn, projectID string, request *UpsertAssetRequest, source string) (*Asset, bool, error) {
	if request.ParentID != nil {
		if err := ValidateAssetsExist(ctx, conn, projectID, []string{*request.ParentID}); err != nil {
			return nil, false, err
		}
	}
	if err := ValidateIntentsExist(ctx, conn, projectID, request.IntentIDs); err != nil {
		return nil, false, err
	}
	if err := ValidateFactsExist(ctx, conn, projectID, request.FactIDs); err != nil {
		return nil, false, err
	}
	now := UtcNow()
	existing, err := scanAsset(conn.QueryRowContext(ctx,
		"SELECT "+assetColumns+" FROM assets WHERE project_id = ? AND kind = ? AND value = ?",
		projectID, request.Kind, request.Value))
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, false, err
	}

	var assetID string
	created := false
	if err == nil {
		assetID = existing.ID
		merged := existing.Attrs
		for key, value := range request.Attrs {
			merged[key] = value
		}
		encoded, marshalErr := json.Marshal(merged)
		if marshalErr != nil {
			return nil, false, marshalErr
		}
		parent := existing.ParentID
		if request.ParentID != nil {
			parent = request.ParentID
		}
		if source == "" {
			source = existing.Source
		}
		if _, err := conn.ExecContext(ctx,
			"UPDATE assets SET parent_id = ?, attrs = ?, source = ?, updated_at = ? WHERE id = ? AND project_id = ?",
			parent, string(encoded), source, now, assetID, projectID); err != nil {
			return nil, false, err
		}
	} else {
		assetID, err = NextAssetID(ctx, conn, projectID)
		if err != nil {
			return nil, false, err
		}
		created = true
		encoded, marshalErr := json.Marshal(request.Attrs)
		if marshalErr != nil {
			return nil, false, marshalErr
		}
		parent := request.ParentID
		if parent == nil {
			inferred, inferErr := inferAssetParent(ctx, conn, projectID, request.Kind, request.Value)
			if inferErr != nil {
				return nil, false, inferErr
			}
			parent = inferred
		}
		if _, err := conn.ExecContext(ctx,
			"INSERT INTO assets (id, project_id, kind, value, parent_id, attrs, source, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)",
			assetID, projectID, request.Kind, request.Value, parent, string(encoded), source, now, now); err != nil {
			return nil, false, err
		}
	}

	if err := linkAssetsToIntents(ctx, conn, projectID, assetID, request.IntentIDs); err != nil {
		return nil, false, err
	}
	if err := linkAssetsToFacts(ctx, conn, projectID, assetID, request.FactIDs); err != nil {
		return nil, false, err
	}
	asset, err := GetAssetOr404(ctx, conn, projectID, assetID)
	if err != nil {
		return nil, false, err
	}
	return asset, created, nil
}

func linkAssetsToIntents(ctx context.Context, conn *sql.Conn, projectID, assetID string, intentIDs []string) error {
	for _, intentID := range intentIDs {
		if _, err := conn.ExecContext(ctx,
			"INSERT OR IGNORE INTO intent_assets (intent_id, project_id, asset_id) VALUES (?, ?, ?)",
			intentID, projectID, assetID); err != nil {
			return err
		}
	}
	return nil
}

func linkAssetsToFacts(ctx context.Context, conn *sql.Conn, projectID, assetID string, factIDs []string) error {
	for _, factID := range factIDs {
		if _, err := conn.ExecContext(ctx,
			"INSERT OR IGNORE INTO fact_assets (fact_id, project_id, asset_id) VALUES (?, ?, ?)",
			factID, projectID, assetID); err != nil {
			return err
		}
	}
	return nil
}

// DeleteAsset removes an asset and its anchors.
func DeleteAsset(ctx context.Context, conn *sql.Conn, projectID, assetID string) error {
	if _, err := GetAssetOr404(ctx, conn, projectID, assetID); err != nil {
		return err
	}
	if _, err := conn.ExecContext(ctx, "UPDATE assets SET parent_id = NULL WHERE parent_id = ? AND project_id = ?", assetID, projectID); err != nil {
		return err
	}
	_, err := conn.ExecContext(ctx, "DELETE FROM assets WHERE id = ? AND project_id = ?", assetID, projectID)
	return err
}

// inferAssetParent links a new asset under the widest known asset that contains
// it, so the graph stays a tree without asking agents to track parents.
func inferAssetParent(ctx context.Context, conn *sql.Conn, projectID, kind, value string) (*string, error) {
	var host string
	switch kind {
	case AssetSubdomain:
		host = value
	case AssetService:
		host = hostFromService(value)
	case AssetEndpoint:
		host = hostFromEndpoint(value)
	default:
		return nil, nil
	}
	if host == "" {
		return nil, nil
	}
	rows, err := conn.QueryContext(ctx,
		"SELECT id, kind, value FROM assets WHERE project_id = ? AND kind IN (?, ?, ?)",
		projectID, AssetRootDomain, AssetSubdomain, AssetIP)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var bestID, bestValue string
	for rows.Next() {
		var id, candidateKind, candidateValue string
		if err := rows.Scan(&id, &candidateKind, &candidateValue); err != nil {
			return nil, err
		}
		if candidateKind == AssetIP {
			if candidateValue != host {
				continue
			}
		} else if !domainCovers(candidateValue, host) {
			continue
		}
		if len(candidateValue) > len(bestValue) {
			bestID, bestValue = id, candidateValue
		}
	}
	if bestID == "" {
		return nil, nil
	}
	return &bestID, nil
}

func domainCovers(parent, host string) bool {
	if parent == host {
		return true
	}
	return strings.HasSuffix(host, "."+parent)
}

func hostFromService(value string) string {
	host := value
	if index := strings.LastIndex(host, ":"); index > 0 {
		host = host[:index]
	}
	host = strings.TrimPrefix(strings.TrimSuffix(host, "]"), "[")
	if strings.Contains(host, "://") {
		return ""
	}
	return strings.ToLower(strings.TrimSuffix(host, "."))
}

func hostFromEndpoint(value string) string {
	if strings.Contains(value, "://") {
		parsed, err := url.Parse(value)
		if err != nil {
			return ""
		}
		return strings.ToLower(strings.TrimSuffix(parsed.Hostname(), "."))
	}
	host := value
	if index := strings.IndexAny(host, "/?#"); index >= 0 {
		host = host[:index]
	}
	if index := strings.LastIndex(host, ":"); index > 0 {
		host = host[:index]
	}
	return strings.ToLower(strings.TrimSuffix(host, "."))
}

// AssetIDsByFact maps every fact of a project to its anchored assets.
func AssetIDsByFact(ctx context.Context, conn *sql.Conn, projectID string) (map[string][]string, error) {
	rows, err := conn.QueryContext(ctx, "SELECT fact_id, asset_id FROM fact_assets WHERE project_id = ? ORDER BY rowid", projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	byFact := map[string][]string{}
	for rows.Next() {
		var factID, assetID string
		if err := rows.Scan(&factID, &assetID); err != nil {
			return nil, err
		}
		byFact[factID] = append(byFact[factID], assetID)
	}
	return byFact, nil
}

// SortAssetsForDisplay orders assets by kind hierarchy, then value.
func SortAssetsForDisplay(assets []Asset) {
	order := make(map[string]int, len(AssetKinds))
	for index, kind := range AssetKinds {
		order[kind] = index
	}
	sort.SliceStable(assets, func(left, right int) bool {
		if order[assets[left].Kind] != order[assets[right].Kind] {
			return order[assets[left].Kind] < order[assets[right].Kind]
		}
		return assets[left].Value < assets[right].Value
	})
}
