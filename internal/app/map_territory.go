package app

import (
	"cmp"
	"context"
	"fmt"
	"net/http"
	"slices"
	"time"

	json "github.com/goccy/go-json"

	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
	"evesynapse/internal/logging"
)

// The tracker joins these two independently versioned files by system ID.
// The static columns use differences between consecutive rows. For gates
// the two endpoints form separate columns in the flattened array.
func territoryDeltas[T int | int64](values []T, stride int) []T {
	d := slices.Clone(values)
	for i := stride; i < len(d); i++ {
		d[i] -= values[i-stride]
	}
	return d
}

type territoryGeometry struct {
	ID    []int64  `json:"id"`
	X     []int    `json:"x"`
	Y     []int    `json:"y"`
	Gates []int    `json:"g"`
	Names []string `json:"n"`
}

func (app *Application) storeTerritoryGeometry(ctx context.Context, source string, m universeMapPayload) error {
	return app.storeTerritory(ctx, "geometry", source, territoryGeometry{
		ID: territoryDeltas(m.Sys.ID, 1), X: territoryDeltas(m.Sys.PX, 1), Y: territoryDeltas(m.Sys.PY, 1),
		Gates: territoryDeltas(m.Gates, 2), Names: m.Sys.Name,
	})
}

type territoryHolders struct {
	ID       []int64 `json:"id"`
	Alliance []int64 `json:"a"`
}

// Only the sovereignty source matters here. A new kill or jump layer
// should never cause another decode, compression or cache miss.
func (app *Application) refreshTerritoryHolders(ctx context.Context, snap db.GlobalSnapshot) {
	source := snap.Etag
	if source == "" {
		source = snap.FetchedAt.UTC().Format(time.RFC3339Nano)
	}
	if meta, err := app.queries.GetTerritoryMeta(ctx, "holders"); err == nil && meta.Source == source {
		return
	}
	var systems esi.SovMap
	if err := json.Unmarshal([]byte(snap.Payload), &systems); err != nil {
		logging.Errorf("territory: decode sovereignty: %v", err)
		return
	}
	slices.SortFunc(systems, func(a, b esi.SovSystem) int { return cmp.Compare(a.SystemID, b.SystemID) })
	var holders territoryHolders
	for _, sys := range systems {
		if sys.AllianceID > 0 {
			holders.ID = append(holders.ID, sys.SystemID)
			holders.Alliance = append(holders.Alliance, sys.AllianceID)
		}
	}
	holders.ID = territoryDeltas(holders.ID, 1)
	if err := app.storeTerritory(ctx, "holders", source, holders); err != nil {
		logging.Errorf("territory: store holders: %v", err)
	}
}

func (app *Application) storeTerritory(ctx context.Context, kind, source string, value any) error {
	gz, etag, err := packMapJSON(value)
	if err != nil {
		return err
	}
	return app.queries.UpsertTerritoryPayload(ctx, db.UpsertTerritoryPayloadParams{
		Kind: kind, Source: source, Etag: etag, Payload: gz,
	})
}

func (app *Application) territoryURL(ctx context.Context, kind string) string {
	meta, err := app.queries.GetTerritoryMeta(ctx, kind)
	if err != nil {
		return ""
	}
	return fmt.Sprintf("/map/territory/%s.json?v=%s", kind, meta.Etag)
}

func (app *Application) territoryHandler(kind string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		row, err := app.queries.GetTerritoryPayload(r.Context(), kind)
		if err != nil {
			http.Error(w, "territory unavailable", http.StatusServiceUnavailable)
			return
		}
		serveMapJSON(w, r, row.Etag, row.Payload, 60)
	}
}
