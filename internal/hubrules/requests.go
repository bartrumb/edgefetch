package hubrules

import (
	"encoding/json"
	"errors"
	"net/url"
	"strings"
)

// callerError is an error whose text is shown to the caller as it is.
type callerError string

func (e callerError) Error() string { return string(e) }

const (
	errNotJSONObject = callerError("Request body must be a JSON object")
	errInvalidJSON   = callerError("Invalid JSON")
	errRepeated      = callerError("A parameter is given more than once")
	errInvalidForm   = callerError("Invalid form")
	errNoSecret      = callerError("Owner token secret is not configured on hub")
)

// ReadJSONObject reads a JSON object. An empty body is an error unless emptyOK is set.
func ReadJSONObject(body string, emptyOK bool) (map[string]json.RawMessage, error) {
	if strings.TrimSpace(body) == "" && emptyOK {
		return map[string]json.RawMessage{}, nil
	}
	if !json.Valid([]byte(body)) {
		return nil, errInvalidJSON
	}
	dec := json.NewDecoder(strings.NewReader(body))
	if start, _ := dec.Token(); start != json.Delim('{') {
		return nil, errNotJSONObject
	}
	out := map[string]json.RawMessage{}
	for dec.More() {
		name, err := dec.Token()
		var value json.RawMessage
		if err != nil || dec.Decode(&value) != nil {
			return nil, errInvalidJSON
		}
		// Two readers of the same body must not see two different values.
		if _, seen := out[name.(string)]; seen {
			return nil, errRepeated
		}
		out[name.(string)] = value
	}
	return out, nil
}

// JSONProblem is the code with which the dashboard's API answers an error of ReadJSONObject.
func JSONProblem(err error) string {
	if errors.Is(err, errNotJSONObject) {
		return "bad_json"
	}
	return "invalid_json"
}

// ReadForm reads the text parameters of a form or JSON body. A parameter that is given twice is an error (RFC 6749,
// section 3.1): a proxy in front of the hub may look at the other one.
func ReadForm(contentType, body string) (map[string]string, error) {
	out := map[string]string{}
	if strings.Contains(strings.ToLower(contentType), "application/json") {
		fields, err := ReadJSONObject(body, true)
		if err != nil {
			return nil, err
		}
		for name, raw := range fields {
			if text, ok := jsonText(raw); ok {
				out[name] = text
			}
		}
		return out, nil
	}
	values, err := url.ParseQuery(body)
	if err != nil {
		return nil, errInvalidForm
	}
	for name, all := range values {
		if len(all) > 1 {
			return nil, errRepeated
		}
		out[name] = all[0]
	}
	return out, nil
}

// OptionalText reads a text field of an admin request, "" if it is missing or null. Any other kind of value is an error.
func OptionalText(fields map[string]json.RawMessage, name string) (string, bool) {
	raw, given := fields[name]
	if !given || string(raw) == "null" {
		return "", true
	}
	text, ok := jsonText(raw)
	return strings.TrimSpace(text), ok
}

func jsonText(raw json.RawMessage) (string, bool) {
	var text *string
	if json.Unmarshal(raw, &text) != nil || text == nil {
		return "", false
	}
	return *text, true
}
