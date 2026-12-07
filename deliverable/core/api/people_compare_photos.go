package api

import (
	"context"
	"slices"

	"most/core/sources/gphotos"
)

type comparePhotosParams struct {
	comparePeopleParams
	Preview bool     `json:"preview"`
	Cursor  string   `json:"cursor"`
	Limit   int      `json:"limit"`
	Cells   []string `json:"cells"`
	Zoom    *int     `json:"zoom"`
	South   float64  `json:"south"`
	West    float64  `json:"west"`
	North   float64  `json:"north"`
	East    float64  `json:"east"`
}

type comparePhotosResult struct {
	Enabled    bool                  `json:"enabled"`
	Photos     []gphotos.PersonPhoto `json:"photos"`
	Total      int                   `json:"total"`
	NextCursor string                `json:"next_cursor,omitempty"`
	Cells      []gphotos.MapCell     `json:"cells,omitempty"`
}

func (c *Core) comparePhotos(ctx context.Context, p comparePhotosParams) (*comparePhotosResult, error) {
	if err := c.checkCompareProfile(ctx, p.ProfileID); err != nil {
		return nil, err
	}
	if _, err := compareSelection(p.PersonIDs); err != nil {
		return nil, err
	}
	scope, err := c.newCompareScope(ctx, p.ProfileID)
	if err != nil {
		return nil, err
	}
	enabled, err := c.comparePhotoAccount(ctx, scope)
	if err != nil {
		return nil, err
	}
	out := &comparePhotosResult{Enabled: enabled, Photos: []gphotos.PersonPhoto{}}
	if !enabled {
		return out, c.checkCompareScope(ctx, p.ProfileID, scope)
	}

	var identities []gphotos.SharedPhotoIdentity
	var selected []gphotos.PhotoPerson
	for ids := range slices.Chunk(p.PersonIDs, 256) {
		summaries, err := c.peopleReads.Summaries(ctx, ids)
		if err != nil {
			return nil, err
		}
		for _, id := range ids {
			summary := summaries[id]
			visible := scope.identities(summary)
			if len(visible) == 0 {
				return nil, errComparePerson
			}
			safe := scope.safeIdentities(visible)
			name := c.compareSavedName(summary, safe)
			for _, identity := range safe {
				identities = append(identities, gphotos.SharedPhotoIdentity{PersonID: id, Network: identity.Network, NativeID: identity.NativeID})
				if name == "" {
					name = identity.DisplayName
				}
			}
			if name == "" {
				name = "Unnamed contact"
			}
			if p.Zoom == nil {
				header := c.compareHeader(scope, summary, visible, safe, name)
				selected = append(selected, gphotos.PhotoPerson{ID: id, Name: header.Name, Avatar: header.Photo})
			}
		}
	}
	q := gphotos.SharedPhotoQuery{Preview: p.Preview, Cursor: p.Cursor, Limit: p.Limit, Cells: p.Cells}
	if p.Zoom != nil {
		q.Map = &gphotos.MapQuery{Zoom: *p.Zoom, South: p.South, West: p.West, North: p.North, East: p.East}
	}
	page, err := gphotos.SharedPhotosForSelection(ctx, c.reads, identities, len(p.PersonIDs), q)
	if err != nil {
		return nil, err
	}
	out.Photos, out.Total, out.NextCursor, out.Cells = page.Photos, page.Total, page.NextCursor, page.Cells
	for i := range out.Photos {
		out.Photos[i].People = selected
	}
	if err = c.checkCompareScope(ctx, p.ProfileID, scope); err != nil {
		return nil, err
	}
	if enabled, err = c.comparePhotoAccount(ctx, scope); err != nil {
		return nil, err
	}
	if !enabled {
		return &comparePhotosResult{Photos: []gphotos.PersonPhoto{}}, nil
	}
	return out, nil
}

func (c *Core) comparePhotoAccount(ctx context.Context, scope compareScope) (bool, error) {
	if !scope.account(gphotos.AccountID) {
		return false, nil
	}
	account, err := c.reads.GetAccount(ctx, gphotos.AccountID)
	return account != nil && account.Network == gphotos.Network && account.State != "LOGGED_OUT", err
}
