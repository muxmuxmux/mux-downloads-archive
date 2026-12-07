package api

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"sync"

	"most/core/networks"
	"most/core/secrets"
)

// matrixPickleKeyName is the secret-store entry of the key that encrypts Matrix's crypto store at
// rest (matrix.md "End-to-end encryption").
const matrixPickleKeyName = "matrix/pickle_key"

var matrixPickleMu sync.Mutex

// matrixPickleKey reads the Matrix crypto store's key from the secret store, making 32 random bytes
// on first use.
func (c *Core) matrixPickleKey() ([]byte, error) {
	matrixPickleMu.Lock()
	defer matrixPickleMu.Unlock()
	if c.secrets == nil {
		return nil, errors.New("the secret store is not open")
	}
	raw, err := c.secrets.Get(matrixPickleKeyName)
	if err == nil {
		key, err := base64.StdEncoding.DecodeString(raw)
		if err != nil || len(key) != 32 {
			return nil, errors.New("the stored Matrix encryption key is damaged")
		}
		return key, nil
	}
	if !errors.Is(err, secrets.ErrNotFound) {
		return nil, err
	}
	key := make([]byte, 32)
	if _, err = rand.Read(key); err != nil {
		return nil, err
	}
	if err = c.secrets.Put(matrixPickleKeyName, base64.StdEncoding.EncodeToString(key)); err != nil {
		return nil, err
	}
	return key, nil
}

// handleMatrix reads a Matrix account's encryption state and verifies its device with the recovery
// key (matrix.md "Verification and key backup"). The key is never stored or logged.
func (c *Core) handleMatrix(method string, params json.RawMessage) (result any, ok bool, err error) {
	switch method {
	case "account.matrix_encryption", "account.matrix_verify":
	default:
		return nil, false, nil
	}
	p, err := parse[struct {
		AccountID   string `json:"account_id"`
		RecoveryKey string `json:"recovery_key"`
	}](params)
	if err != nil {
		return nil, true, err
	}
	acc, err := c.Store.GetAccount(c.ctx, p.AccountID)
	if err != nil {
		return nil, true, err
	} else if acc == nil {
		return nil, true, errors.New("no such account")
	} else if acc.Network != "matrix" {
		return nil, true, errors.New("this is not a Matrix account")
	}
	login, err := c.bridgeLogin(acc)
	if err != nil {
		return nil, true, err
	}
	var matched bool
	if method == "account.matrix_verify" {
		result, matched, err = networks.MatrixVerify(c.ctx, login, p.RecoveryKey)
	} else {
		result, matched, err = networks.MatrixEncryption(c.ctx, login)
	}
	if err == nil && !matched {
		err = fmt.Errorf("account %s is not loaded as a Matrix account", acc.ID)
	}
	return result, true, err
}
