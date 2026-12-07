package graph

import (
	"context"
	"errors"
)

// StorageCounts reports learned rows by source. The main store has its own source
// data and SQLite's on-disk pages belong to the whole Graph database.
func (g *Graph) StorageCounts(ctx context.Context) (map[string]int64, error) {
	counts := make(map[string]int64)
	db, err := g.conn(false)
	if errors.Is(err, ErrOff) {
		return counts, nil
	}
	if err != nil {
		return nil, err
	}

	for _, src := range Sources {
		if !src.Stored || src.ID == SourceGitHub || src.ID == SourceNearby {
			continue
		}
		var count int64
		if src.ID == SourceGeocode {
			err = db.QueryRowContext(ctx, "SELECT count(*) FROM g_geocode").Scan(&count)
		} else {
			err = db.QueryRowContext(ctx, "SELECT count(*) FROM g_observation WHERE source = ?", src.ID).Scan(&count)
		}
		if err != nil {
			return nil, err
		}
		counts[src.ID] = count
	}
	return counts, nil
}
