package scenariofile

import (
	"bytes"
	"encoding/json"
)

// Payload is what a request sends: a text as it is, or keys and values, which are sent
// as JSON.
type Payload string

// UnmarshalJSON takes both forms. The scenario arrives here as JSON, whatever it was
// written in.
func (p *Payload) UnmarshalJSON(raw []byte) error {
	var text string
	if json.Unmarshal(raw, &text) == nil {
		*p = Payload(text) // also for null, which leaves it empty
		return nil
	}
	values := json.NewDecoder(bytes.NewReader(raw))
	values.UseNumber() // 12345678901234567 is an id, not 1.2345678901234568e16
	var v any
	if err := values.Decode(&v); err != nil {
		return err
	}
	var out bytes.Buffer
	enc := json.NewEncoder(&out)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return err
	}
	*p = Payload(bytes.TrimSpace(out.Bytes()))
	return nil
}
