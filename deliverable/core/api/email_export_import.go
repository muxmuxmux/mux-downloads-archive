package api

import (
	"strings"

	"most/core/sources/exports"
	"most/core/sources/gmail"
	"most/core/store"
)

type emailExportImport struct {
	Network    string   `json:"network"`
	AccountIDs []string `json:"account_ids"`
}

func (c *Core) emailExportImportFor(item *store.Item, payload *gmail.Payload, allowed map[string]bool, all bool) (*emailExportImport, error) {
	if item.FromMe || payload.Auth == nil || (!all && !allowed[item.AccountID]) {
		return nil, nil
	}
	mailNetwork, mailbox, ok := strings.Cut(item.AccountID, ":")
	if !ok || (mailNetwork != "gmail" && mailNetwork != "outlook") {
		return nil, nil
	}
	mail := exports.ReadyMail{MailboxNetwork: mailNetwork, MailboxAddress: mailbox, From: payload.From.Addr,
		To: payload.To, Auth: payload.Auth}
	network := exports.ProviderReadyNetwork(mail, payload.Subject, payload.Text)
	if network == "" {
		return nil, nil
	}
	owner, err := c.reads.GetAccount(c.ctx, item.AccountID)
	if err != nil || owner == nil || owner.Kind != "email" || owner.Network != mailNetwork {
		return nil, err
	}
	accounts, err := c.reads.ListAccounts(c.ctx)
	if err != nil {
		return nil, err
	}
	match := emailExportImport{Network: network}
	for _, account := range accounts {
		if account.Network == network && account.LoginID != "" && account.State != "UNCONFIGURED" && (all || allowed[account.ID]) {
			match.AccountIDs = append(match.AccountIDs, account.ID)
		}
	}
	if len(match.AccountIDs) == 0 {
		return nil, nil
	}
	return &match, nil
}
