package api

import (
	"errors"

	"most/core/secrets"
)

// telegramHashKey names the Telegram api_hash in the secret store (data-model.md, "Secrets").
const telegramHashKey = "telegram/api_hash"

// moveTelegramHash loads the api_hash from the secret store, or moves it there from settings.json.
// The move is safe for an install that is logged in: the hash is written and read back before it is
// removed from settings.json, and Telegram's login (in the database) is not touched.
func (c *Core) moveTelegramHash() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	stored, err := c.secrets.Get(telegramHashKey)
	switch {
	case err == nil:
		c.tgHashInSecrets = true
		inFile := c.settings.Telegram.APIHash
		if inFile != "" && inFile != stored {
			// settings.json was written by an older build after the move; it is the newer value.
			if err = secrets.Move(c.secrets, map[string]string{telegramHashKey: inFile}); err != nil {
				c.log.Err(err).Msg("Failed to update the Telegram api_hash in the secret store")
				c.tgHashInSecrets = false
				return nil
			}
			stored = inFile
		}
		c.settings.Telegram.APIHash = stored
		if inFile != "" {
			return c.saveSettingsLogged()
		}
		return nil
	case !errors.Is(err, secrets.ErrNotFound):
		// Keep using the hash in settings.json; nothing is lost.
		c.log.Err(err).Msg("Failed to read the Telegram api_hash from the secret store")
		return nil
	}
	if c.settings.Telegram.APIHash == "" {
		return nil
	}
	if err = secrets.Move(c.secrets, map[string]string{telegramHashKey: c.settings.Telegram.APIHash}); err != nil {
		c.log.Err(err).Msg("Failed to move the Telegram api_hash into the secret store; it stays in settings.json")
		return nil
	}
	c.tgHashInSecrets = true
	if err = c.saveSettingsLogged(); err != nil {
		return nil
	}
	c.log.Info().Msg("Moved the Telegram api_hash from settings.json into the secret store")
	return nil
}

func (c *Core) saveSettingsLogged() error {
	err := c.saveSettings()
	if err != nil {
		c.log.Err(err).Msg("Failed to rewrite settings.json")
	}
	return err
}

// setTelegramKeys stores new app keys: the api_hash in the secret store, the api_id in settings.
// Call with c.mu held.
func (c *Core) setTelegramKeys(apiID int, apiHash string) error {
	if err := secrets.Move(c.secrets, map[string]string{telegramHashKey: apiHash}); err != nil {
		return err
	}
	c.tgHashInSecrets = true
	c.settings.Telegram.APIID, c.settings.Telegram.APIHash = apiID, apiHash
	return c.saveSettings()
}
