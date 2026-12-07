//go:build !no_messenger

package networks

import (
	"bytes"
	"encoding/json"
	"errors"
)

type messengerRelayPatch struct {
	Path  []any           `json:"path"`
	Data  json.RawMessage `json:"data"`
	Items []any           `json:"items"`
}

func decodeMessengerRelay(body []byte) (map[string]json.RawMessage, map[string]any, []json.RawMessage, error) {
	const maxRecords = 4096
	var data map[string]any
	var records []json.RawMessage
	var patchErr error
	keys := make(map[string]json.RawMessage)
	for {
		body = bytes.TrimSpace(body)
		body = bytes.TrimSpace(bytes.TrimPrefix(body, []byte("for (;;);")))
		if len(body) == 0 {
			return keys, data, records, patchErr
		}
		decoder := json.NewDecoder(bytes.NewReader(body))
		var raw json.RawMessage
		if decoder.Decode(&raw) != nil || len(records) >= maxRecords {
			return keys, data, records, errors.New("invalid Relay stream")
		}
		body = body[decoder.InputOffset():]
		var fields map[string]json.RawMessage
		if json.Unmarshal(raw, &fields) != nil || fields == nil {
			return keys, data, records, errors.New("invalid Relay record")
		}
		for key, value := range fields {
			keys[key] = value
		}
		records = append(records, raw)
		var patch messengerRelayPatch
		partDecoder := json.NewDecoder(bytes.NewReader(raw))
		partDecoder.UseNumber()
		if partDecoder.Decode(&patch) != nil {
			return keys, data, records, errors.New("invalid Relay patch")
		}
		if len(patch.Path) == 0 {
			if len(patch.Data) != 0 && !bytes.Equal(patch.Data, []byte("null")) {
				var fragment map[string]any
				if err := decodeRelayValue(patch.Data, &fragment); err != nil {
					return keys, data, records, err
				}
				if data == nil {
					data = fragment
				} else {
					mergeRelayObject(data, fragment)
				}
			}
		} else if !applyMessengerRelayPatch(data, patch) {
			patchErr = errors.New("invalid Relay patch path")
		}
		var incremental []json.RawMessage
		if field := fields["incremental"]; field != nil && json.Unmarshal(field, &incremental) != nil {
			return keys, data, records, errors.New("invalid Relay incremental records")
		}
		for _, rawPatch := range incremental {
			if len(records) >= maxRecords {
				return keys, data, records, errors.New("too many Relay patches")
			}
			records = append(records, rawPatch)
			var part messengerRelayPatch
			if decodeRelayValue(rawPatch, &part) != nil || !applyMessengerRelayPatch(data, part) {
				patchErr = errors.New("invalid Relay incremental patch")
			}
		}
	}
}

func decodeRelayValue(body []byte, target any) error {
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	return decoder.Decode(target)
}

func mergeRelayObject(dst, src map[string]any) {
	for key, value := range src {
		if object, ok := dst[key].(map[string]any); ok {
			if fragment, ok := value.(map[string]any); ok {
				mergeRelayObject(object, fragment)
				continue
			}
		}
		dst[key] = value
	}
}

func applyMessengerRelayPatch(root map[string]any, patch messengerRelayPatch) bool {
	if len(patch.Data) == 0 && patch.Items == nil {
		return true // Errors-only patch. Classified by the caller.
	}
	if root == nil || len(patch.Path) == 0 || len(patch.Path) > 32 {
		return false
	}
	value := any(nil)
	if len(patch.Data) != 0 && decodeRelayValue(patch.Data, &value) != nil {
		return false
	}
	key, ok := patch.Path[0].(string)
	if !ok {
		return false
	}
	next, ok := mergeRelayAt(root[key], patch.Path[1:], value, patch.Items)
	if ok {
		root[key] = next
	}
	return ok
}

func mergeRelayAt(current any, path []any, value any, items []any) (any, bool) {
	if len(path) == 0 {
		if items != nil {
			list, ok := current.([]any)
			return append(list, items...), ok
		}
		if dst, ok := current.(map[string]any); ok {
			if fragment, ok := value.(map[string]any); ok {
				mergeRelayObject(dst, fragment)
				return dst, true
			}
		}
		return value, true
	}
	switch step := path[0].(type) {
	case string:
		object, ok := current.(map[string]any)
		if !ok {
			return nil, false
		}
		child, ok := mergeRelayAt(object[step], path[1:], value, items)
		if ok {
			object[step] = child
		}
		return object, ok
	case json.Number:
		list, ok := current.([]any)
		index, err := step.Int64()
		if !ok || err != nil || index < 0 || index > int64(len(list)) {
			return nil, false
		}
		if len(path) == 1 {
			if items == nil {
				items = []any{value}
			}
			for _, item := range items {
				if index == int64(len(list)) {
					list = append(list, item)
				} else {
					list[index], _ = mergeRelayAt(list[index], nil, item, nil)
				}
				index++
			}
			return list, true
		}
		if index == int64(len(list)) {
			return nil, false
		}
		child, ok := mergeRelayAt(list[index], path[1:], value, items)
		if ok {
			list[index] = child
		}
		return list, ok
	default:
		return nil, false
	}
}
