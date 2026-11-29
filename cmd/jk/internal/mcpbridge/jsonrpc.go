package mcpbridge

import (
	"bytes"
	"encoding/json"
	"math"
	"strconv"
	"strings"
)

// message is what the bridge reads of one JSON-RPC line; everything else passes through untouched.
type message struct {
	object bool            // the line is a JSON object
	method string          // "" for a response or a line that is not an object
	id     json.RawMessage // nil when the line has no id member
	reply  bool            // it has a result or an error member
	params json.RawMessage
}

func parseMessage(line string) message {
	var members map[string]json.RawMessage
	if json.Unmarshal([]byte(line), &members) != nil || members == nil {
		return message{}
	}
	m := message{object: true, id: members["id"], params: members["params"]}
	_, result := members["result"]
	_, failure := members["error"]
	m.reply = result || failure
	if raw, ok := members["method"]; ok {
		_ = json.Unmarshal(raw, &m.method)
	}
	return m
}

// hasID reports a non-null id.
func (m message) hasID() bool { return m.id != nil && string(m.id) != "null" }

// isResponse: the client answering a request the daemon sent it.
func (m message) isResponse() bool { return m.method == "" && m.hasID() && m.reply }

// isNotification: a well-formed message with a method and no id.
func (m message) isNotification() bool { return m.object && m.method != "" && m.id == nil }

// progressToken is params._meta.progressToken as raw JSON when it is a string or a number.
func progressToken(params json.RawMessage) json.RawMessage {
	var p struct {
		Meta struct {
			ProgressToken json.RawMessage `json:"progressToken"`
		} `json:"_meta"`
	}
	if len(params) == 0 || json.Unmarshal(params, &p) != nil {
		return nil
	}
	t := p.Meta.ProgressToken
	if len(t) == 0 || !(t[0] == '"' || t[0] == '-' || (t[0] >= '0' && t[0] <= '9')) {
		return nil
	}
	return t
}

// requestID is params.requestId of a notifications/cancelled, raw.
func requestID(params json.RawMessage) json.RawMessage {
	var p struct {
		RequestID json.RawMessage `json:"requestId"`
	}
	if len(params) == 0 || json.Unmarshal(params, &p) != nil {
		return nil
	}
	return p.RequestID
}

// idKey names a request id as a map key: 5 and 5.0 are one id, and a string is never a number.
func idKey(id json.RawMessage) (string, bool) {
	dec := json.NewDecoder(bytes.NewReader(id))
	dec.UseNumber()
	var v any
	if dec.Decode(&v) != nil {
		return "", false
	}
	switch v := v.(type) {
	case string:
		return "s:" + v, true
	case json.Number:
		if i, err := v.Int64(); err == nil {
			return "n:" + strconv.FormatInt(i, 10), true
		}
		if f, err := v.Float64(); err == nil && f == math.Trunc(f) && math.Abs(f) < 1<<63 {
			return "n:" + strconv.FormatInt(int64(f), 10), true
		}
		return "n:" + v.String(), true
	}
	return "", false
}

// errorReply is a JSON-RPC error answering line's id; "" when line is a notification. A line that
// is not a JSON object is answered with a null id, as JSON-RPC answers a parse error.
func errorReply(line, text string) string {
	m := parseMessage(line)
	id := json.RawMessage("null")
	if m.object {
		if m.id == nil {
			return ""
		}
		id = m.id
	}
	type rpcError struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	}
	reply := struct {
		JSONRPC string          `json:"jsonrpc"`
		ID      json.RawMessage `json:"id"`
		Error   rpcError        `json:"error"`
	}{"2.0", id, rpcError{-32603, text}}
	var b strings.Builder
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if enc.Encode(reply) != nil {
		return ""
	}
	return strings.TrimSuffix(b.String(), "\n")
}

// oneLine drops raw line breaks; JSON has none outside strings, so the message is unchanged.
func oneLine(s string) string {
	if !strings.ContainsAny(s, "\r\n") {
		return s
	}
	return strings.NewReplacer("\r", "", "\n", "").Replace(s)
}

// withProgressToken returns line, a JSON object, with params._meta.progressToken set to token (raw
// JSON). The token is spliced into the text and every other byte goes as the client wrote it, so a
// number a parser would round (an id above 2^53) reaches the daemon whole.
func withProgressToken(line, token string) string {
	meta := `{"progressToken":` + token + `}`
	params := `{"_meta":` + meta + `}`
	top := skipSpace(line, 0)
	if top >= len(line) || line[top] != '{' {
		return line
	}
	ps, pe, ok := member(line, top, "params")
	if !ok {
		return insert(line, top, `"params":`+params)
	}
	if line[ps] != '{' {
		return line[:ps] + params + line[pe:]
	}
	ms, me, ok := member(line, ps, "_meta")
	if !ok {
		return insert(line, ps, `"_meta":`+meta)
	}
	if line[ms] != '{' {
		return line[:ms] + meta + line[me:]
	}
	ts, te, ok := member(line, ms, "progressToken")
	if !ok {
		return insert(line, ms, `"progressToken":`+token)
	}
	return line[:ts] + token + line[te:]
}

// member finds the value of key in the object opening at open: its [start, end), the last when
// the key repeats. The text is known to be valid JSON.
func member(s string, open int, key string) (start, end int, ok bool) {
	i := skipSpace(s, open+1)
	for s[i] != '}' {
		keyEnd := skipValue(s, i)
		var k string
		_ = json.Unmarshal([]byte(s[i:keyEnd]), &k)
		vs := skipSpace(s, skipSpace(s, keyEnd)+1) // past the colon
		ve := skipValue(s, vs)
		if k == key {
			start, end, ok = vs, ve, true
		}
		i = skipSpace(s, ve)
		if s[i] == ',' {
			i = skipSpace(s, i+1)
		}
	}
	return start, end, ok
}

// insert puts entry first in the object opening at open.
func insert(s string, open int, entry string) string {
	sep := ","
	if s[skipSpace(s, open+1)] == '}' {
		sep = ""
	}
	return s[:open+1] + entry + sep + s[open+1:]
}

func skipSpace(s string, i int) int {
	for i < len(s) && (s[i] == ' ' || s[i] == '\t' || s[i] == '\n' || s[i] == '\r') {
		i++
	}
	return i
}

// skipValue returns the index just past the JSON value starting at i.
func skipValue(s string, i int) int {
	switch s[i] {
	case '"':
		j := i + 1
		for s[j] != '"' {
			if s[j] == '\\' {
				j++
			}
			j++
		}
		return j + 1
	case '{', '[':
		depth := 0
		j := i
		for {
			switch s[j] {
			case '"':
				j = skipValue(s, j)
				continue
			case '{', '[':
				depth++
			case '}', ']':
				depth--
			}
			j++
			if depth == 0 {
				return j
			}
		}
	default:
		j := i
		for j < len(s) && !strings.ContainsRune(",}] \t\r\n", rune(s[j])) {
			j++
		}
		return j
	}
}
