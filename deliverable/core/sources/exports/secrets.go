package exports

import "encoding/json"

// SecretStore is the app's encrypted secret store. Sessions and signed URLs belong here.
type SecretStore interface {
	Get(string) (string, error)
	Put(string, string) error
	Delete(string) error
}

func LoadSecret[T any](vault SecretStore, key string) (T, error) {
	var value T
	raw, err := vault.Get(key)
	if err == nil {
		err = json.Unmarshal([]byte(raw), &value)
	}
	return value, err
}

func SaveSecret[T any](vault SecretStore, key string, value T) error {
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return vault.Put(key, string(raw))
}
