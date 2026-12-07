// Package knowledge is the typed boundary for captured provider evidence and scoped people reads.
package knowledge

import (
	"context"
	"errors"
)

const (
	Snapshot = "snapshot"
	Partial  = "partial"
	Delta    = "delta"
	Legacy   = "legacy"
)

var (
	ErrRequiredScope = errors.New("a provider account and collection are required")
	ErrInvalidPage   = errors.New("invalid provider data page")
	ErrSourceChanged = errors.New("provider records changed; start a new page")
)

type Reader interface {
	ProviderSourceCoverage(ctx context.Context, profileID, accountID string) ([]Coverage, error)
	ProviderSourceRecords(ctx context.Context, query RecordQuery) (RecordPage, error)
	AccountPeople(ctx context.Context, query AccountPeopleQuery) (AccountPeoplePage, error)
}

// DirectoryReader provides the scoped directory-only people that have durable account evidence.
type DirectoryReader interface {
	DirectoryPeople(ctx context.Context, query DirectoryQuery) ([]DirectoryPerson, error)
}

type DirectoryQuery struct {
	ProfileID        string
	ExcludedNetworks []string
}

type DirectoryPerson struct {
	PersonID   int64
	AccountIDs []string
}

type Batch struct {
	AccountID, Collection, Scope, Coverage, Cursor string
	SchemaVersion                                  int
	RetainOmittedFields                            bool
	Records                                        []Record
}

// A Fact's source is its enclosing Record. The source does not infer identity matches.
type Fact struct {
	Predicate        string `json:"predicate"`
	ValueType        string `json:"value_type"`
	Value            string `json:"value"`
	ObservedRevision int64  `json:"observed_revision,omitempty"`
}

type Record struct {
	NativeKey      string   `json:"native_key"`
	Kind           string   `json:"kind"`
	IdentityID     *int64   `json:"identity_id,omitempty"`
	ArchiveOrdinal *int     `json:"archive_ordinal,omitempty"`
	Revision       int64    `json:"revision,omitempty"`
	Facts          []Fact   `json:"facts"`
	ClearFields    []string `json:"clear_fields,omitempty"`
}

type Coverage struct {
	AccountID     string `json:"account_id"`
	Collection    string `json:"collection"`
	Scope         string `json:"scope"`
	SchemaVersion int    `json:"schema_version"`
	Revision      int64  `json:"revision"`
	Coverage      string `json:"coverage"`
	Accepted      int    `json:"accepted"`
	Records       int    `json:"records"`
	Identities    int    `json:"identities"`
	People        int    `json:"people"`
	CommittedTS   int64  `json:"committed_ts"`
}

type RecordQuery struct {
	ProfileID  string `json:"profile_id"`
	AccountID  string `json:"account_id"`
	Collection string `json:"collection"`
	Scope      string `json:"scope"`
	After      string `json:"after"`
	Limit      int    `json:"limit"`
}

type RecordPage struct {
	Revision int64    `json:"revision"`
	Records  []Record `json:"records"`
	Next     string   `json:"next,omitempty"`
}

type AccountPeopleQuery struct {
	ProfileID     string   `json:"profile_id"`
	AccountIDs    []string `json:"account_ids"`
	Networks      []string `json:"networks"`
	AfterPersonID int64    `json:"after_person_id"`
	Limit         int      `json:"limit"`
}

type AccountPersonEvidence struct {
	AccountID       string `json:"account_id"`
	IdentityID      int64  `json:"identity_id"`
	SourceAccountID string `json:"source_account_id"`
	Origin          string `json:"origin"`
	Relation        string `json:"relation,omitempty"`
}

type AccountPerson struct {
	PersonID int64                   `json:"person_id"`
	Evidence []AccountPersonEvidence `json:"evidence"`
}

type AccountPeopleCount struct {
	AccountID string `json:"account_id"`
	People    int    `json:"people"`
}

type AccountPeoplePage struct {
	Total             int                  `json:"total"`
	Accounts          []AccountPeopleCount `json:"accounts"`
	People            []AccountPerson      `json:"people"`
	NextAfterPersonID int64                `json:"next_after_person_id,omitempty"`
}
