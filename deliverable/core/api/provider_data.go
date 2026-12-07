package api

import (
	"context"
	"encoding/json"

	"most/core/knowledge"
)

func handleProviderData(ctx context.Context, reads knowledge.Reader, method string, params json.RawMessage) (any, error) {
	switch method {
	case "data.source_coverage":
		p, err := parse[struct {
			ProfileID string `json:"profile_id"`
			AccountID string `json:"account_id"`
		}](params)
		if err != nil {
			return nil, err
		}
		return reads.ProviderSourceCoverage(ctx, p.ProfileID, p.AccountID)
	case "data.account_people":
		p, err := parse[knowledge.AccountPeopleQuery](params)
		if err != nil {
			return nil, err
		}
		return reads.AccountPeople(ctx, p)
	default:
		p, err := parse[knowledge.RecordQuery](params)
		if err != nil {
			return nil, err
		}
		return reads.ProviderSourceRecords(ctx, p)
	}
}
