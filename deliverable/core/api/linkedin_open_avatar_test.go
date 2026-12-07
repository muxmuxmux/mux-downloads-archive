//go:build !no_linkedin

package api

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/jpeg"
	"sync/atomic"
	"testing"
	"time"

	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/database"
	"maunium.net/go/mautrix/bridgev2/networkid"

	"most/core/localmx"
	"most/core/networks"
	"most/core/sources/fileimport"
	"most/core/store"
)

type linkedInAvatarLogin struct {
	bridgev2.NetworkAPI
	search func(context.Context, string) ([]*bridgev2.ResolveIdentifierResponse, error)
}

func (*linkedInAvatarLogin) IsLoggedIn() bool                                  { return true }
func (*linkedInAvatarLogin) Disconnect()                                       {}
func (*linkedInAvatarLogin) IsThisUser(context.Context, networkid.UserID) bool { return false }
func (*linkedInAvatarLogin) ResolveIdentifier(context.Context, string, bool) (*bridgev2.ResolveIdentifierResponse, error) {
	return nil, errors.New("unexpected identifier resolution")
}
func (l *linkedInAvatarLogin) SearchUsers(ctx context.Context, query string) ([]*bridgev2.ResolveIdentifierResponse, error) {
	return l.search(ctx, query)
}

func TestLinkedInOpenStoresOnlyVerifiedResultAvatar(t *testing.T) {
	c, _ := newBareCore(t)
	ctx := c.ctx
	net, err := networks.Get("linkedin")
	if err != nil {
		t.Fatal(err)
	}
	c.mu.Lock()
	c.bridges["linkedin"] = &bridgeHandle{net: net}
	c.mu.Unlock()
	if err := c.startBridge("linkedin"); err != nil {
		t.Fatal(err)
	}
	h, err := c.bridge("linkedin")
	if err != nil {
		t.Fatal(err)
	}
	owner, err := h.br.GetUserByMXID(ctx, localmx.OwnerMXID)
	if err != nil {
		t.Fatal(err)
	}
	var photo bytes.Buffer
	if err := jpeg.Encode(&photo, image.NewGray(image.Rect(0, 0, 4, 4)), nil); err != nil {
		t.Fatal(err)
	}
	var gets, namesakeGets, searches atomic.Int32
	makeResult := func(user, slug string, count *atomic.Int32) *bridgev2.ResolveIdentifierResponse {
		return &bridgev2.ResolveIdentifierResponse{
			UserID: networkid.UserID(user),
			UserInfo: &bridgev2.UserInfo{
				Identifiers: []string{"linkedin-public:" + slug},
				Avatar: &bridgev2.Avatar{ID: networkid.AvatarID(user), Get: func(ctx context.Context) ([]byte, error) {
					count.Add(1)
					if _, ok := ctx.Deadline(); !ok {
						t.Error("avatar escaped the existing refresh deadline")
					}
					return photo.Bytes(), nil
				}},
			},
		}
	}
	match := makeResult("alice-fixture", "alice-profile", &gets)
	namesake := makeResult("namesake-fixture", "other-profile", &namesakeGets)
	login, err := owner.NewLogin(ctx, &database.UserLogin{ID: "fixture-owner"}, &bridgev2.NewLoginParams{
		LoadUserLogin: func(_ context.Context, login *bridgev2.UserLogin) error {
			login.Client = &linkedInAvatarLogin{search: func(_ context.Context, query string) ([]*bridgev2.ResolveIdentifierResponse, error) {
				searches.Add(1)
				if query != "Alice Fixture" {
					t.Errorf("typeahead query = %q", query)
				}
				return []*bridgev2.ResolveIdentifierResponse{namesake, match}, nil
			}}
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	account := localmx.AccountID(h.mx.BridgeID, login.ID)
	if err := c.Store.UpsertAccount(ctx, &store.Account{ID: account, Kind: "chat", Network: "linkedin", BridgeID: h.mx.BridgeID, LoginID: string(login.ID)}); err != nil {
		t.Fatal(err)
	}
	entries, err := fileimport.DirectoryEntries(fileimport.LinkedIn, account, []fileimport.Record{
		{Key: "alice", Name: "Alice Fixture", URL: "https://www.linkedin.com/in/alice-profile/"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = c.Store.ReplaceFileImport(ctx, account, entries); err != nil {
		t.Fatal(err)
	}
	if _, err = c.people.Recompute(ctx); err != nil {
		t.Fatal(err)
	}
	var personID int64
	if err := c.Store.DB.QueryRowContext(ctx, `
		SELECT pi.person_id FROM most_person_identity pi JOIN most_identity i ON i.id=pi.identity_id
		WHERE i.network='linkedin' AND i.native_id=?`, entries[0].NativeID).Scan(&personID); err != nil {
		t.Fatal(err)
	}
	contact, ok := c.linkedInContact(ctx, personID, store.EverythingProfile)
	if !ok || contact.account != account || c.directoryTarget(account) == nil {
		t.Fatalf("fixture scope: contact=%+v, found=%v, target=%T", contact, ok, c.directoryTarget(account))
	}
	opened := c.openLinkedInProfile(ctx, personID, store.EverythingProfile)
	if opened.State != "available" {
		t.Fatalf("open = %+v, searches = %d", opened, searches.Load())
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		i, err := c.Store.IdentityByMXID(ctx, string(h.mx.FormatGhostMXID(match.UserID)))
		if err != nil {
			t.Fatal(err)
		}
		if i != nil && c.blobs.HasLocalAvatar(i.Avatar) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("verified photo was not stored after %d callbacks", gets.Load())
		}
		time.Sleep(10 * time.Millisecond)
	}
	changedPhoto := *match.UserInfo.Avatar
	changedPhoto.ID = "replacement"
	c.applySearchAvatar(&bridgeTarget{accountID: account, login: login}, match.UserID, &changedPhoto)
	if searches.Load() != 1 || gets.Load() != 1 || namesakeGets.Load() != 0 {
		t.Fatalf("photo callbacks: verified = %d, namesake = %d", gets.Load(), namesakeGets.Load())
	}
}
