package hubrules

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/url"
	"strings"
	"unicode/utf8"
)

// callerError is an error whose text is shown to the caller as it is.
type callerError string

func (e callerError) Error() string { return string(e) }

const (
	errNotJSONObject        = callerError("Request body must be a JSON object")
	errInvalidJSON          = callerError("Invalid JSON")
	errRepeated             = callerError("A parameter is given more than once")
	errInvalidForm          = callerError("Invalid form")
	errInvalidBasicAuth     = callerError("Invalid HTTP Basic credentials")
	errConflictClientID     = callerError("Conflicting client_id in Authorization header and request body")
	errConflictClientSecret = callerError("Conflicting client_secret in Authorization header and request body")
	errNoSecret             = callerError("Owner token secret is not configured on hub")

	maxBasicAuthEncodedBytes = 4096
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

// HasBasicAuthScheme reports whether authorization uses the HTTP Basic scheme.
func HasBasicAuthScheme(authorization string) bool {
	header := strings.TrimSpace(authorization)
	return len(header) >= 5 && strings.EqualFold(header[:5], "basic") && (len(header) == 5 || header[5] == ' ' || header[5] == '\t')
}

// ApplyBasicClientAuth extracts client_id (and optional client_secret) from an RFC 6749 section 2.3.1 HTTP Basic
// Authorization header for token and revocation requests. If client_id or client_secret is also present in params,
// the values must match.
func ApplyBasicClientAuth(params map[string]string, authorization string) error {
	header := strings.TrimSpace(authorization)
	if !HasBasicAuthScheme(header) {
		return nil
	}
	if params == nil {
		return errInvalidForm
	}
	encoded := strings.TrimSpace(header[5:])
	if encoded == "" || len(encoded) > maxBasicAuthEncodedBytes {
		return errInvalidBasicAuth
	}
	raw, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return errInvalidBasicAuth
	}
	rawID, rawSecret, ok := strings.Cut(string(raw), ":")
	if !ok {
		return errInvalidBasicAuth
	}
	unescaped, err := url.QueryUnescape(rawID)
	if err != nil {
		return errInvalidBasicAuth
	}
	clientID := strings.TrimSpace(unescaped)
	if clientID == "" || !utf8.ValidString(clientID) || strings.ContainsFunc(clientID, func(r rune) bool { return r < 0x20 || r == 0x7F }) {
		return errInvalidBasicAuth
	}
	if existing := strings.TrimSpace(params["client_id"]); existing != "" && existing != clientID {
		return errConflictClientID
	} else if existing == "" {
		params["client_id"] = clientID
	}
	if rawSecret != "" {
		unescapedSecret, sErr := url.QueryUnescape(rawSecret)
		if sErr != nil || !utf8.ValidString(unescapedSecret) || strings.ContainsFunc(unescapedSecret, func(r rune) bool { return r < 0x20 || r == 0x7F }) {
			return errInvalidBasicAuth
		}
		if existingSec := params["client_secret"]; existingSec != "" && existingSec != unescapedSecret {
			return errConflictClientSecret
		} else if existingSec == "" {
			params["client_secret"] = unescapedSecret
		}
	}
	return nil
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
