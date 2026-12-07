package api

import (
	"encoding/base64"
	"encoding/json"
	"slices"
	"testing"

	"most/core/store"
)

func photoFixture(native string, ms *int64) macPhotoAsset {
	size := 400
	return macPhotoAsset{ID: macPhotoIDPrefix + base64.RawURLEncoding.EncodeToString([]byte(native)),
		MediaType: "image", CreationMS: ms, Width: &size, Height: &size}
}

func photoRows(t *testing.T, c *Core, req macPhotoPageRequest) macPhotoPage {
	t.Helper()
	var got macPhotoPage
	if err := json.Unmarshal(call(t, c, "macphotos.list", req), &got); err != nil {
		t.Fatal(err)
	}
	return got
}

func rejectedMacPhotoCall(t *testing.T, c *Core, method string, params any) {
	t.Helper()
	raw, err := json.Marshal(map[string]any{"method": method, "params": params})
	if err != nil {
		t.Fatal(err)
	}
	var response Response
	if err := json.Unmarshal(c.Call(raw), &response); err != nil {
		t.Fatal(err)
	}
	if response.OK || response.Error == "" {
		t.Fatalf("%s accepted an unavailable or invalid request", method)
	}
}

func TestMacPhotosPagesScopeAndRemoval(t *testing.T) {
	c, _ := newBareCore(t)
	c.cfg.MacHost = true
	ctx := c.ctx
	ts := int64(1_700_000_000_000)
	newest, earlier := photoFixture("local-photo/B", &ts), photoFixture("local-photo/A", &ts)
	undated := photoFixture("local-photo/C", nil)
	call(t, c, "macphotos.ingest", map[string]any{"assets": []macPhotoAsset{undated, newest, earlier}})

	account, err := c.Store.GetAccount(ctx, macPhotosAccount)
	if err != nil || account == nil || account.Kind != "photos" || account.Network != macPhotosNetwork ||
		account.RemoteName != "Apple Photos" || !c.accountView(ctx, account).CanRemove {
		t.Fatalf("unexpected source account: %+v, %v", account, err)
	}

	sorted := []string{earlier.ID, newest.ID}
	slices.Sort(sorted)
	sorted = append(sorted, undated.ID)
	var got []string
	req := macPhotoPageRequest{Limit: 1, ProfileID: store.GlobalProfile}
	for range 3 {
		page := photoRows(t, c, req)
		if len(page.Assets) != 1 {
			t.Fatalf("unexpected page size %d", len(page.Assets))
		}
		got = append(got, page.Assets[0].ID)
		req.After = page.NextCursor
	}
	if !slices.Equal(got, sorted) || req.After != "" {
		t.Fatalf("unexpected cursor order %v or remaining cursor", got)
	}
	firstPage := photoRows(t, c, macPhotoPageRequest{Limit: 1})

	work, err := c.Store.CreateProfile(ctx, "Work", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Store.SetAccountMember(ctx, work.ID, macPhotosAccount, true); err != nil {
		t.Fatal(err)
	}
	if got := photoRows(t, c, macPhotoPageRequest{}); len(got.Assets) != 0 {
		t.Fatal("Global included an account claimed by Work")
	}
	if err := c.Store.SetPref(ctx, "", "profile.active", work.ID); err != nil {
		t.Fatal(err)
	}
	rejectedMacPhotoCall(t, c, "macphotos.list", map[string]any{"profile_id": store.EverythingProfile})
	rejectedMacPhotoCall(t, c, "macphotos.list", map[string]any{"after": firstPage.NextCursor})
	if got := photoRows(t, c, macPhotoPageRequest{ProfileID: work.ID}); len(got.Assets) != 3 {
		t.Fatal("Work did not include its Apple Photos account")
	}

	const otherAccount = "gphotos:fixture"
	if err := c.Store.SetSourceState(ctx, otherAccount, macPhotoAssetPrefix+newest.ID, "other source"); err != nil {
		t.Fatal(err)
	}
	c.cfg.MacHost = false
	rejectedMacPhotoCall(t, c, "macphotos.list", nil)
	rejectedMacPhotoCall(t, c, "macphotos.ingest", map[string]any{"assets": []macPhotoAsset{newest}})
	rejectedMacPhotoCall(t, c, "account.remove", map[string]any{"account_id": macPhotosAccount})
	var accounts []AccountView
	if err := json.Unmarshal(call(t, c, "accounts.list", nil), &accounts); err != nil {
		t.Fatal(err)
	}
	for _, account := range accounts {
		if account.ID == macPhotosAccount {
			t.Fatal("Apple Photos surfaced on a non-Mac host")
		}
	}
	c.cfg.MacHost = true
	call(t, c, "account.remove", map[string]any{"account_id": macPhotosAccount})
	if page := photoRows(t, c, macPhotoPageRequest{}); len(page.Assets) != 0 || page.NextCursor != "" {
		t.Fatal("Apple Photos index remained after removal")
	}
	if raw, err := c.Store.SourceState(ctx, otherAccount, macPhotoAssetPrefix+newest.ID); err != nil || raw != "other source" {
		t.Fatalf("removal modified another source: %q, %v", raw, err)
	}
}

func TestMacPhotosAtomicPagesAndPartialUpdates(t *testing.T) {
	c, _ := newBareCore(t)
	c.cfg.MacHost = true
	ctx := c.ctx
	earlier, later := int64(-1000), int64(5000)
	first, second := photoFixture("first", &earlier), photoFixture("second", nil)
	first.ModificationMS = &later
	ingest := func(assets ...macPhotoAsset) {
		t.Helper()
		var result map[string]int
		if err := json.Unmarshal(call(t, c, "macphotos.ingest", map[string]any{"assets": assets}), &result); err != nil || result["count"] != len(assets) {
			t.Fatalf("unexpected ingest result: %+v, %v", result, err)
		}
	}
	reject := func(assets ...macPhotoAsset) {
		t.Helper()
		rejectedMacPhotoCall(t, c, "macphotos.ingest", map[string]any{"assets": assets})
	}
	reject(first, first)
	foreign := second
	foreign.ID = "gphotos:c2Vjb25k"
	reject(first, foreign)
	foreign.ID = second.ID
	foreign.Width = nil
	reject(first, foreign)

	// Simulate a storage failure after the first write of a valid page.
	if _, err := c.Store.DB.ExecContext(ctx, `CREATE TRIGGER abort_macphotos_page BEFORE INSERT ON most_source_state
		WHEN NEW.key = 'asset/macphotos:c2Vjb25k' BEGIN SELECT RAISE(ABORT, 'test interruption'); END`); err != nil {
		t.Fatal(err)
	}
	reject(first, second)
	if a, err := c.Store.GetAccount(ctx, macPhotosAccount); err != nil || a != nil {
		t.Fatalf("failed transaction created its account: %v, %v", a, err)
	}
	if _, err := c.Store.DB.ExecContext(ctx, "DROP TRIGGER abort_macphotos_page"); err != nil {
		t.Fatal(err)
	}
	ingest(first, second)
	ingest(first)
	partial := first
	partial.CreationMS = nil
	partial.ModificationMS = nil
	newSize := 500
	partial.Width = &newSize
	ingest(partial)
	stale := first
	stale.ModificationMS = &earlier
	ingest(stale)

	got := photoRows(t, c, macPhotoPageRequest{})
	if len(got.Assets) != 2 || got.Assets[0].ID != first.ID || *got.Assets[0].Width != newSize ||
		*got.Assets[0].CreationMS != earlier || *got.Assets[0].ModificationMS != later {
		t.Fatalf("duplicate, partial or stale update affected the saved index: %+v", got)
	}
	rejectedMacPhotoCall(t, c, "macphotos.list", map[string]any{"after": "bad!"})
	rejectedMacPhotoCall(t, c, "macphotos.list", map[string]any{"limit": macPhotoBatchLimit + 1})
}

func TestMacPhotosRetiresOnlyCompletedFullScan(t *testing.T) {
	c, _ := newBareCore(t)
	c.cfg.MacHost = true
	ctx := c.ctx
	const (
		firstScan   = "b4571e5e-b265-446d-b2be-64230d437d53"
		revisedScan = "823e2bd9-8b96-465f-9f29-5d101ae885fd"
		failedScan  = "5168afbe-6f7d-462c-bdf1-9838c630e819"
		finalScan   = "8aefbf5e-7bc3-4f2b-a6f7-851aef217b98"
	)
	revision := int64(1200)
	newer := photoFixture("newer", nil)
	newer.ModificationMS = &revision
	older := newer
	earlier := int64(800)
	older.ModificationMS = &earlier
	kept, obsolete := photoFixture("kept", nil), photoFixture("obsolete", nil)
	unrelated := photoFixture("elsewhere", nil)
	extra := photoFixture("extra", nil)
	if err := c.Store.SetSourceState(ctx, "androidphotos:fixture", macPhotoAssetPrefix+unrelated.ID, "unchanged"); err != nil {
		t.Fatal(err)
	}
	unsequenced := func(assets ...macPhotoAsset) {
		call(t, c, "macphotos.ingest", macPhotoIngestRequest{Assets: assets})
	}
	page := func(id string, offset int, coverage string, assets ...macPhotoAsset) macPhotoIngestRequest {
		return macPhotoIngestRequest{ScanID: id, Offset: &offset, Coverage: coverage, Assets: append([]macPhotoAsset{}, assets...)}
	}
	apply := func(req macPhotoIngestRequest) { call(t, c, "macphotos.ingest", req) }
	reject := func(req macPhotoIngestRequest) { rejectedMacPhotoCall(t, c, "macphotos.ingest", req) }
	requireAssets := func(assets ...macPhotoAsset) {
		t.Helper()
		got := photoRows(t, c, macPhotoPageRequest{}).Assets
		if len(got) != len(assets) {
			t.Fatalf("listed %d assets, expected %d", len(got), len(assets))
		}
		for _, asset := range assets {
			if !slices.ContainsFunc(got, func(v macPhotoAsset) bool { return v.ID == asset.ID }) {
				t.Fatal("expected asset missing")
			}
		}
	}

	unsequenced(newer, kept, obsolete)
	apply(page(firstScan, 0, "limited", older))
	reject(page(firstScan, 2, "full", kept))
	reject(page(firstScan, 1, "full", extra, older))
	requireAssets(newer, kept, obsolete)

	// A full-access generation interrupted by an additive page loses its pruning authority.
	unsequenced(extra)
	reject(page(firstScan, 1, "full", kept))
	reject(page(firstScan, 0, "full", kept))
	requireAssets(newer, kept, obsolete, extra)

	// Starting a newer scan supersedes another incomplete generation.
	apply(page(failedScan, 0, "limited", extra))
	apply(page(revisedScan, 0, "limited", older))
	reject(page(failedScan, 1, "full", kept))
	reject(page(failedScan, 0, "limited", extra))
	requireAssets(newer, kept, obsolete, extra)

	// A database failure after validating the exact terminal offset preserves its progress.
	if _, err := c.Store.DB.ExecContext(ctx, `CREATE TRIGGER deny_photo_retirement BEFORE DELETE ON most_source_state
		WHEN OLD.key LIKE 'asset/%' BEGIN SELECT RAISE(ABORT, 'test interruption'); END`); err != nil {
		t.Fatal(err)
	}
	reject(page(revisedScan, 1, "full", kept))
	requireAssets(newer, kept, obsolete, extra)
	if _, err := c.Store.DB.ExecContext(ctx, "DROP TRIGGER deny_photo_retirement"); err != nil {
		t.Fatal(err)
	}

	apply(page(revisedScan, 1, "full", kept))
	requireAssets(newer, kept)
	for _, got := range photoRows(t, c, macPhotoPageRequest{}).Assets {
		if got.ID == newer.ID && (got.ModificationMS == nil || *got.ModificationMS != revision) {
			t.Fatal("marking an older observed revision replaced the saved metadata")
		}
	}
	reject(page(revisedScan, 1, "full", kept))
	apply(page(finalScan, 0, "full"))
	requireAssets()
	if other, err := c.Store.SourceState(ctx, "androidphotos:fixture", macPhotoAssetPrefix+unrelated.ID); err != nil || other != "unchanged" {
		t.Fatalf("authoritative retirement modified another source: %q, %v", other, err)
	}
}
