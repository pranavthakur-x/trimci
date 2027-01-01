// Package strictjson decodes small, bounded protocol objects with exact keys.
package strictjson

import (
	"encoding/json"
	"io"
)

// Object rejects duplicate, unknown, null and trailing fields. Callers validate
// required fields and enforce a transport size limit before decoding.
func Object(r io.Reader, fields map[string]any) bool {
	d := json.NewDecoder(r)
	start, err := d.Token()
	if err != nil || start != json.Delim('{') {
		return false
	}
	seen := make(map[string]bool, len(fields))
	for d.More() {
		token, err := d.Token()
		key, ok := token.(string)
		if err != nil || !ok || seen[key] || fields[key] == nil {
			return false
		}
		seen[key] = true
		var raw json.RawMessage
		if d.Decode(&raw) != nil || string(raw) == "null" || json.Unmarshal(raw, fields[key]) != nil {
			return false
		}
	}
	end, err := d.Token()
	return err == nil && end == json.Delim('}') && d.Decode(new(any)) == io.EOF
}
