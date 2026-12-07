package people

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"math"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/image/draw"

	"most/core/store"
)

// Synthetic textured scene, with distinct colours and details at several scales.
func avatarScene(side int, seed float64) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, side, side))
	channel := func(n float64) uint8 { return uint8(max(0, min(255, n))) }
	for y := range side {
		for x := range side {
			u, v := float64(x)/float64(side), float64(y)/float64(side)
			r := 127 + 73*math.Sin(9*u+5*v+seed) + 42*math.Cos(29*u-18*v+seed)
			g := 117 + 71*math.Cos(10*v-5*u+seed) + 32*math.Sin(40*u+19*v+seed)
			b := 137 + 66*math.Sin(18*(u+v)-seed) + 38*math.Cos(31*u-21*v+seed)
			img.SetNRGBA(x, y, color.NRGBA{R: channel(r), G: channel(g), B: channel(b), A: 255})
		}
	}
	return img
}

func encodeAvatar(t *testing.T, img image.Image, quality int) []byte {
	t.Helper()
	var out bytes.Buffer
	var err error
	if quality == 0 {
		err = png.Encode(&out, img)
	} else {
		err = jpeg.Encode(&out, img, &jpeg.Options{Quality: quality})
	}
	if err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func transformedAvatar(t *testing.T, img image.Image, size, quality int) []byte {
	t.Helper()
	remote := image.NewNRGBA(image.Rect(0, 0, size, size))
	draw.CatmullRom.Scale(remote, remote.Bounds(), img, img.Bounds(), draw.Src, nil)
	return encodeAvatar(t, remote, quality)
}

func TestAvatarFingerprintRealResizeAndJPEGReencode(t *testing.T) {
	img := avatarScene(186, 0)
	a, okA := fingerprintAvatar(encodeAvatar(t, img, 0))
	b, okB := fingerprintAvatar(transformedAvatar(t, img, 113, 73))
	c, okC := fingerprintAvatar(transformedAvatar(t, img, 77, 61))
	other, okOther := fingerprintAvatar(encodeAvatar(t, avatarScene(186, 3.5), 85))
	if !okA || !okB || !okC || !okOther {
		t.Fatalf("textured fixture was rejected: %t %t %t %t", okA, okB, okC, okOther)
	}
	if !closeAvatar(a, b) || !closeAvatar(a, c) {
		t.Fatal("resizing and re-encoding the same picture lost the match")
	}
	if closeAvatar(a, other) {
		t.Fatal("unrelated picture matched")
	}
}

func TestAvatarDistanceLimits(t *testing.T) {
	for _, tc := range []struct {
		name      string
		gradient  uint64
		luminance uint64
		color     uint8
		match     bool
	}{
		{"at all limits", 1<<20 - 1, 1<<16 - 1, 20, true},
		{"gradient exceeds limit", 1<<21 - 1, 1<<16 - 1, 20, false},
		{"luminance exceeds limit", 1<<20 - 1, 1<<17 - 1, 20, false},
		{"color exceeds limit", 1<<20 - 1, 1<<16 - 1, 21, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := avatarFingerprint{}
			b := avatarFingerprint{gradient: tc.gradient, luminance: tc.luminance}
			for i := range b.color {
				b.color[i] = tc.color
			}
			if got := closeAvatar(a, b); got != tc.match {
				t.Fatalf("closeAvatar = %t, want %t", got, tc.match)
			}
		})
	}
}

func TestAvatarRejectsMeasuredColorGap(t *testing.T) {
	// Synthetic fingerprints with the three rounded distances of the rejected pair.
	a := avatarFingerprint{}
	b := avatarFingerprint{gradient: 1<<17 - 1, luminance: 1<<11 - 1}
	var squares int
	for i := range b.color {
		b.color[i] = 20
		if i < 21 {
			b.color[i] = 21
		}
		delta := int(b.color[i])
		squares += delta * delta
	}
	rms := math.Sqrt(float64(squares) / float64(len(b.color)))
	if math.Round(rms*100) != 2044 {
		t.Fatalf("synthetic color gap = %.4f, want 20.44 at two decimals", rms)
	}
	if closeAvatar(a, b) {
		t.Fatal("17 gradient / 11 luminance / 20.44 RGB RMS passed")
	}
}

func TestAvatarFingerprintRejectsLowInformationAndUnboundedInputs(t *testing.T) {
	solid := image.NewNRGBA(image.Rect(0, 0, 128, 128))
	draw.Draw(solid, solid.Bounds(), &image.Uniform{C: color.NRGBA{R: 241, G: 212, B: 83, A: 255}}, image.Point{}, draw.Src)
	silhouette := image.NewNRGBA(solid.Bounds())
	draw.Draw(silhouette, silhouette.Bounds(), &image.Uniform{C: color.NRGBA{R: 146, G: 167, B: 195, A: 255}}, image.Point{}, draw.Src)
	for y := range 128 {
		for x := range 128 {
			if (x-64)*(x-64)+(y-44)*(y-44) < 23*23 || (x-64)*(x-64)+(y-117)*(y-117) < 44*44 {
				silhouette.SetNRGBA(x, y, color.NRGBA{R: 71, G: 90, B: 119, A: 255})
			}
		}
	}
	grey := image.NewGray(solid.Bounds())
	draw.Draw(grey, grey.Bounds(), avatarScene(128, 0), image.Point{}, draw.Src)
	transparent := avatarScene(128, 0)
	for y := 0; y < 90; y++ {
		for x := range 128 {
			i := transparent.PixOffset(x, y)
			transparent.Pix[i+3] = 80
		}
	}
	for name, raw := range map[string][]byte{
		"blank":        encodeAvatar(t, solid, 0),
		"silhouette":   encodeAvatar(t, silhouette, 72),
		"monochrome":   encodeAvatar(t, grey, 85),
		"transparent":  encodeAvatar(t, transparent, 0),
		"tiny":         encodeAvatar(t, avatarScene(12, 0), 0),
		"large canvas": encodeAvatar(t, image.NewGray(image.Rect(0, 0, 900, 800)), 0),
		"large file":   make([]byte, MaxSuggestionAvatarBytes+1),
		"invalid":      []byte("no image"),
	} {
		t.Run(name, func(t *testing.T) {
			if _, ok := fingerprintAvatar(raw); ok {
				t.Fatal("invalid or low-information picture supplied evidence")
			}
		})
	}
}

func avatarTestHash(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func TestAvatarIndexSuppressesRecompressedReuseAcrossPeople(t *testing.T) {
	img := avatarScene(186, 0)
	original := encodeAvatar(t, img, 0)
	copyA := transformedAvatar(t, img, 113, 73)
	copyB := transformedAvatar(t, img, 77, 61)
	data := map[string][]byte{
		avatarTestHash(original): original,
		avatarTestHash(copyA):    copyA,
		avatarTestHash(copyB):    copyB,
	}
	var reads int
	index := NewAvatarIndex(func(_ context.Context, hash string, limit int64) ([]byte, error) {
		reads++
		if limit != MaxSuggestionAvatarBytes {
			t.Fatalf("reader did not receive the intended cap: %d", limit)
		}
		return data[hash], nil
	})
	owners := sortedAvatarOwners([]avatarOwner{
		{avatarTestHash(original), 1}, {avatarTestHash(copyA), 1},
		{avatarTestHash(copyB), 2},
	})
	if got := index.observe(owners); len(got) != 0 || reads != 0 {
		t.Fatal("foreground lookup opened a local image")
	}
	if changed, pending := index.Work(context.Background(), 1, time.Second); changed || !pending || reads != 1 {
		t.Fatalf("bounded partial index emitted a proposal: %t %t, %d reads", changed, pending, reads)
	}
	if changed, pending := index.Work(context.Background(), 4, time.Second); !changed || pending {
		t.Fatal("two current people did not get photo evidence")
	}
	if got := index.observe(owners); !slices.Equal(got, [][2]int64{{1, 2}}) || reads != 3 {
		t.Fatalf("several linked identities were counted as extra people: %v", got)
	}
	reinterpreted := sortedAvatarOwners(append(slices.Clone(owners), avatarOwner{avatarTestHash(copyA), 3}))
	if got := index.observe(reinterpreted); len(got) != 0 {
		t.Fatal("stale pair was exposed while a third owner was being reconciled")
	}
	if changed, pending := index.Work(context.Background(), 4, time.Second); changed || pending {
		t.Fatal("shared near-copy family supplied a suggestion")
	}
	if got := index.observe(reinterpreted); len(got) != 0 || reads != 3 {
		t.Fatalf("reused family remained visible or known content was reread: %v, %d reads", got, reads)
	}
}

func TestAvatarSuggestionsStayManualAndRespectSettingsAndDecisions(t *testing.T) {
	f := newFixture(t)
	img := avatarScene(186, 0)
	aRaw, bRaw := encodeAvatar(t, img, 0), transformedAvatar(t, img, 113, 73)
	aHash, bHash := avatarTestHash(aRaw), avatarTestHash(bRaw)
	data := map[string][]byte{aHash: aRaw, bHash: bRaw}
	reads := 0
	index := NewAvatarIndex(func(_ context.Context, key string, _ int64) ([]byte, error) {
		reads++
		return data[key], nil
	})
	f.e.AvatarIndex = index
	a := f.chatIdent("whatsapp:a", "whatsapp", "16135550101", "Alice Example")
	b := f.chatIdent("telegram:b", "telegram", "200", "Boris Sample")
	for _, p := range []struct {
		id   int64
		hash string
	}{{a, aHash}, {b, bHash}} {
		if err := f.s.SetIdentityAvatar(f.ctx, p.id, "mxc://most.local/"+p.hash); err != nil {
			t.Fatal(err)
		}
	}
	f.recompute()
	if reads != 0 || f.suggested(a, b) {
		t.Fatal("ordinary regroup synchronously loaded pictures")
	}
	refresh := func() {
		t.Helper()
		index.Work(f.ctx, 32, time.Second)
		if err := f.e.RefreshSuggestions(f.ctx); err != nil {
			t.Fatal(err)
		}
	}
	refresh()
	suggestions := f.e.Suggestions()
	if f.personOf(a) == f.personOf(b) || len(suggestions) != 1 ||
		suggestions[0].Reason != "Similar profile pictures" || suggestions[0].Score >= 0 {
		t.Fatalf("expected one low-ranked manual suggestion: %+v", suggestions)
	}
	if err := f.s.SetSuggestionSettings(f.ctx, store.SuggestionSettings{
		PeopleMode: store.PeopleSuggestionsStrict, IncludePossibleGroups: true,
	}); err != nil {
		t.Fatal(err)
	}
	refresh()
	if f.suggested(a, b) {
		t.Fatal("Stricter accepted a photo-only suggestion")
	}
	if err := f.s.SetSuggestionSettings(f.ctx, store.SuggestionSettings{
		PeopleMode: store.PeopleSuggestionsStandard, IncludePossibleGroups: true,
	}); err != nil {
		t.Fatal(err)
	}
	f.recompute()
	refresh()
	if _, err := f.e.Dismiss(f.ctx, suggestions[0].ID); err != nil {
		t.Fatal(err)
	}
	refresh()
	if f.suggested(a, b) {
		t.Fatal("refresh restored a dismissed photo suggestion")
	}
	merged, _, err := f.e.Merge(f.ctx, nil, []int64{a, b})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err = f.e.Split(f.ctx, merged, []int64{b}); err != nil {
		t.Fatal(err)
	}
	refresh()
	if f.personOf(a) == f.personOf(b) || f.suggested(a, b) {
		t.Fatal("photo suggestion overrode the explicit split")
	}
}

func TestAvatarIndexRefusesNonLocalOrMismatchedContent(t *testing.T) {
	for _, ref := range []string{
		"https://example.com/photo.png",
		"content://photos/1",
		"mxc://elsewhere.test/" + strings.Repeat("0", 64),
		"mxc://most.local/" + strings.Repeat("z", 64),
	} {
		if h := avatarBlobHash(ref); h != "" {
			t.Fatalf("non-local content became a local lookup: %q", h)
		}
	}
	fakeHash := strings.Repeat("0", 64)
	data := encodeAvatar(t, avatarScene(186, 0), 0)
	idx := NewAvatarIndex(func(context.Context, string, int64) ([]byte, error) { return data, nil })
	owners := []avatarOwner{{fakeHash, 1}, {fakeHash, 2}}
	idx.observe(owners)
	if changed, pending := idx.Work(context.Background(), 1, time.Second); changed || pending || len(idx.observe(owners)) != 0 {
		t.Fatal("bytes whose content digest does not match their path supplied a suggestion")
	}
}

func TestAvatarExplicitRetryRevisitsUnavailableEvidence(t *testing.T) {
	img := avatarScene(186, 0)
	a, b := encodeAvatar(t, img, 0), transformedAvatar(t, img, 113, 73)
	ha, hb := avatarTestHash(a), avatarTestHash(b)
	data := map[string][]byte{ha: a}
	idx := NewAvatarIndex(func(_ context.Context, hash string, _ int64) ([]byte, error) {
		return data[hash], nil
	})
	owners := sortedAvatarOwners([]avatarOwner{{ha, 1}, {hb, 2}})
	idx.observe(owners)
	ctx := context.Background()
	idx.Work(ctx, 32, time.Second)
	if got := idx.observe(owners); len(got) != 0 {
		t.Fatal("unavailable image supplied evidence")
	}
	data[hb] = b
	idx.RetryUnavailable()
	idx.Work(ctx, 32, time.Second)
	if got := idx.observe(owners); !slices.Equal(got, [][2]int64{{1, 2}}) {
		t.Fatalf("retry did not use the newly available image: %v", got)
	}
}

func TestAvatarEvidenceAppearsOnExistingNameEdgeWithoutReranking(t *testing.T) {
	f := newFixture(t)
	img := avatarScene(186, 0)
	aRaw, bRaw := encodeAvatar(t, img, 0), transformedAvatar(t, img, 113, 73)
	aHash, bHash := avatarTestHash(aRaw), avatarTestHash(bRaw)
	blobs := map[string][]byte{aHash: aRaw, bHash: bRaw}
	index := NewAvatarIndex(func(_ context.Context, hash string, _ int64) ([]byte, error) {
		return blobs[hash], nil
	})
	f.e.AvatarIndex = index
	a := f.chatIdent("whatsapp:a", "whatsapp", "16135550101", "Alice Example")
	b := f.chatIdent("telegram:b", "telegram", "200", "Alice Example")
	for _, owner := range []avatarOwner{{aHash, a}, {bHash, b}} {
		if err := f.s.SetIdentityAvatar(f.ctx, owner.person, "mxc://most.local/"+owner.hash); err != nil {
			t.Fatal(err)
		}
	}
	f.recompute()
	original := f.e.Suggestions()
	if len(original) != 1 || original[0].Reason != "Similar names" || original[0].pictureEvidence {
		t.Fatalf("unexpected name-only evidence before indexing: %+v", original)
	}
	index.Work(f.ctx, 32, time.Second)
	change, err := f.e.Recompute(f.ctx)
	if err != nil || !change.SuggestionsChanged {
		t.Fatalf("settled picture evidence was not published as a change: %+v, %v", change, err)
	}
	updated := f.e.Suggestions()
	if len(updated) != 1 || !updated[0].pictureEvidence || updated[0].ID != original[0].ID ||
		updated[0].Score != original[0].Score || updated[0].Reason != original[0].Reason {
		t.Fatalf("picture evidence changed the existing suggestion: %+v", updated)
	}
	clusters, err := f.e.ClusterViews(f.ctx)
	if err != nil || len(clusters) != 1 || !slices.Equal(clusters[0].Reasons, []string{"Similar names", similarPictureReason}) {
		t.Fatalf("cluster did not show separate reasons: %+v, %v", clusters, err)
	}
	pairs, err := f.e.SuggestionViews(f.ctx)
	if err != nil || len(pairs) != 1 || pairs[0].Reason != "Similar names · "+similarPictureReason {
		t.Fatalf("pair view omitted matching picture evidence: %+v, %v", pairs, err)
	}
	if _, err := f.e.Dismiss(f.ctx, original[0].ID); err != nil {
		t.Fatal(err)
	}
	if f.suggested(a, b) {
		t.Fatal("additional evidence restored a dismissed pair")
	}
}

func TestPhotoOnlyClusterKeepsItsLowRank(t *testing.T) {
	clusters := clusterSuggestions([]*Suggestion{
		{PersonIDs: [2]int64{1, 2}, Reason: similarPictureReason, Score: -1},
		{PersonIDs: [2]int64{3, 4}, Reason: "Similar names", Score: 0},
	})
	if len(clusters) != 2 || clusters[0].PersonIDs[0] != 3 || clusters[1].Score != -1 {
		t.Fatalf("picture-only cluster outranked a name match: %+v", clusters)
	}
}

func TestAvatarEvidenceAllowsSameNetworkWhenOtherIdentitiesOverlap(t *testing.T) {
	f := newFixture(t)
	raw := encodeAvatar(t, avatarScene(186, 0), 0)
	hash := avatarTestHash(raw)
	index := NewAvatarIndex(func(_ context.Context, got string, _ int64) ([]byte, error) {
		if hash != got {
			t.Fatal("unexpected photo loaded")
		}
		return raw, nil
	})
	f.e.AvatarIndex = index
	a := f.chatIdent("whatsapp:a", "whatsapp", "16135550101", "Alice Example")
	b := f.chatIdent("telegram:b", "telegram", "200", "Boris Sample")
	otherB := f.chatIdent("whatsapp:a", "whatsapp", "16135550102", "Boris Sample")
	if _, _, err := f.e.Merge(f.ctx, nil, []int64{b, otherB}); err != nil {
		t.Fatal(err)
	}

	attach := func(id int64, ref string) {
		t.Helper()
		if err := f.s.SetIdentityAvatar(f.ctx, id, ref); err != nil {
			t.Fatal(err)
		}
	}
	refresh := func() {
		t.Helper()
		f.recompute()
		index.Work(f.ctx, 32, time.Second)
		if err := f.e.RefreshSuggestions(f.ctx); err != nil {
			t.Fatal(err)
		}
	}
	uri := "mxc://most.local/" + hash
	attach(a, uri)
	attach(b, uri)
	refresh()
	if f.personOf(a) == f.personOf(b) || !f.suggested(a, b) {
		t.Fatal("a separate shared network suppressed the cross-network picture match")
	}

	attach(b, "")
	attach(otherB, uri)
	refresh()
	if !f.suggested(a, b) {
		t.Fatal("same-network picture evidence was dropped")
	}
}

func TestAvatarFamilyUsesSameNetworkAndSuppressesTransitiveReuse(t *testing.T) {
	fingerprints := map[string]avatarResult{
		"a": {fingerprint: avatarFingerprint{gradient: 0}, valid: true},
		"b": {fingerprint: avatarFingerprint{gradient: 1<<20 - 1}, valid: true},
		"c": {fingerprint: avatarFingerprint{gradient: (1<<20 - 1) << 20}, valid: true},
	}
	if closeAvatar(fingerprints["b"].fingerprint, fingerprints["c"].fingerprint) {
		t.Fatal("the endpoints of the transitive family matched directly")
	}
	owners := []avatarOwner{{"a", 1}, {"b", 2}, {"c", 1}}
	match := newAvatarMatch(owners, fingerprints)
	if !match.advance(context.Background(), time.Now().Add(time.Second), avatarMatchBatch) ||
		!slices.Equal(match.pairs, [][2]int64{{1, 2}}) {
		t.Fatalf("same-network family was lost: %v", match.pairs)
	}
	owners[2].person = 3
	match = newAvatarMatch(owners, fingerprints)
	if !match.advance(context.Background(), time.Now().Add(time.Second), avatarMatchBatch) || len(match.pairs) != 0 {
		t.Fatalf("transitively reused family supplied evidence: %v", match.pairs)
	}
}

func TestAvatarIndexCompletesOverTwentyThousandIdentities(t *testing.T) {
	const count = 20_100
	rng := rand.New(rand.NewPCG(19, 23))
	owners := make([]avatarOwner, 0, count)
	cache := make(map[string]avatarResult, count)
	for j := range count {
		hash := fmt.Sprintf("%064x", j+1)
		owners = append(owners, avatarOwner{hash, int64(j + 1)})
		fp := avatarFingerprint{gradient: rng.Uint64(), luminance: rng.Uint64()}
		for i := range fp.color {
			fp.color[i] = uint8(rng.Uint64())
		}
		cache[hash] = avatarResult{valid: true, fingerprint: fp}
	}
	// The only close pair sits at the far end of the scan and at both hash limits.
	a := owners[count-2]
	b := owners[count-1]
	fp := cache[a.hash].fingerprint
	fp.gradient ^= 0x5555555555
	fp.luminance ^= 0x55555555
	cache[b.hash] = avatarResult{valid: true, fingerprint: fp}
	idx := NewAvatarIndex(func(context.Context, string, int64) ([]byte, error) {
		t.Fatal("cached fingerprints were reloaded")
		return nil, nil
	})
	idx.cache = cache
	if got := idx.observe(owners); len(got) != 0 {
		t.Fatal("published an unfinished generation")
	}
	start := time.Now()
	for batch := 1; ; batch++ {
		changed, pending := idx.Work(context.Background(), 0, time.Second)
		if !pending {
			if !changed || batch < 2 {
				t.Fatalf("large cohort was dropped or never yielded: changed=%t batches=%d", changed, batch)
			}
			t.Logf("compared %d fingerprints in %d batches (%s)", count, batch, time.Since(start))
			break
		}
		if len(idx.observe(owners)) != 0 || changed || batch == 64 {
			t.Fatalf("invalid intermediate state: changed=%t batches=%d", changed, batch)
		}
	}
	if got := idx.observe(owners); !slices.Equal(got, [][2]int64{{a.person, b.person}}) {
		t.Fatalf("lost or invented a qualifying pair: %v", got)
	}
	revision := idx.Revision()
	if changed, pending := idx.Work(context.Background(), 0, time.Second); changed || pending || idx.Revision() != revision {
		t.Fatal("replaying a settled roster restarted work or published it again")
	}
}

func TestAvatarMatchResumesWithinAComparisonRow(t *testing.T) {
	owners := []avatarOwner{{"a", 1}, {"b", 2}, {"c", 3}}
	cache := map[string]avatarResult{
		"a": {fingerprint: avatarFingerprint{gradient: 0}, valid: true},
		"b": {fingerprint: avatarFingerprint{gradient: ^uint64(0)}, valid: true},
		"c": {fingerprint: avatarFingerprint{gradient: 1<<20 - 1, luminance: 1<<16 - 1}, valid: true},
	}
	ctx := context.Background()
	deadline := time.Now().Add(time.Second)
	match := newAvatarMatch(owners, cache)
	// Three owner steps and two comparisons pause before the second pair in row 2.
	if match.advance(ctx, deadline, 5) || match.current != 2 || match.previous != 1 || len(match.pairs) != 0 {
		t.Fatalf("unexpected pause: row %d, comparison %d, pairs %v", match.current, match.previous, match.pairs)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if match.advance(cancelled, deadline, 99) || match.current != 2 || match.previous != 1 {
		t.Fatal("a cancelled pass consumed work")
	}
	if !match.advance(ctx, deadline, 99) || !slices.Equal(match.pairs, [][2]int64{{1, 3}}) {
		t.Fatalf("resumed result lost the only pair: %v", match.pairs)
	}
	if !match.advance(ctx, deadline, 99) || len(match.pairs) != 1 {
		t.Fatalf("completed scan emitted duplicates when resumed: %v", match.pairs)
	}
}

func TestAvatarEvidenceIncludesDirectoryOnlyIdentitiesAndSkipsTransientSources(t *testing.T) {
	f := newFixture(t)
	raw := encodeAvatar(t, avatarScene(186, 0), 0)
	hash := avatarTestHash(raw)
	uri := "mxc://most.local/" + hash
	index := NewAvatarIndex(func(context.Context, string, int64) ([]byte, error) { return raw, nil })
	f.e.AvatarIndex = index
	a := f.dirIdent("steam:a", store.OriginDirectory, "friend", "steam", "111", "Alice Example")
	b := f.dirIdent("steam:b", store.OriginDirectory, "member", "steam", "222", "Boris Sample")
	search := f.dirIdent("steam:a", store.OriginSearch, "", "steam", "333", "Search Only")
	crop := f.dirIdent("gphotos:a", store.OriginDirectory, "photo", "gphotos", "444", "Face Crop")
	for _, id := range []int64{a, b, search, crop} {
		if err := f.s.SetIdentityAvatar(f.ctx, id, uri); err != nil {
			t.Fatal(err)
		}
	}
	refresh := func() {
		t.Helper()
		f.recompute()
		index.Work(f.ctx, 32, time.Second)
		if err := f.e.RefreshSuggestions(f.ctx); err != nil {
			t.Fatal(err)
		}
	}
	refresh()
	if !f.suggested(a, b) || f.suggested(a, search) || f.suggested(a, crop) {
		t.Fatal("wrong directory, temporary search or generated-crop eligibility")
	}
	suggestions := f.e.Suggestions()
	if len(suggestions) != 1 || suggestions[0].Reason != similarPictureReason {
		t.Fatalf("unexpected suggestions: %+v", suggestions)
	}
	f.e.DiscoveryExcluded = func(context.Context) map[int64]bool { return map[int64]bool{f.personOf(b): true} }
	refresh()
	if f.suggested(a, b) {
		t.Fatal("avatar-only suggestion ignored discovery exclusion")
	}
}
