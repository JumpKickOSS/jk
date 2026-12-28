package protocol

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
)

// AsyncAPIFile is where the generated AsyncAPI document lives, relative to this package.
const AsyncAPIFile = "asyncapi.json"

// AsyncAPI generates an AsyncAPI 3.0 document over Methods and the schemas, from jkd's point of
// view: a message jkd receives is a receive operation, one it sends is a send operation, and a
// request's response is the operation's reply. It is for reading; nothing is generated from it.
func AsyncAPI() ([]byte, error) {
	type ref struct {
		Ref string `json:"$ref"`
	}
	type payload struct {
		SchemaFormat string `json:"schemaFormat"`
		Schema       ref    `json:"schema"`
	}
	type message struct {
		Name        string  `json:"name"`
		Title       string  `json:"title"`
		Summary     string  `json:"summary,omitempty"`
		ContentType string  `json:"contentType"`
		Payload     payload `json:"payload"`
	}
	type reply struct {
		Channel  ref   `json:"channel"`
		Messages []ref `json:"messages"`
	}
	type operation struct {
		Action   string `json:"action"`
		Channel  ref    `json:"channel"`
		Title    string `json:"title"`
		Summary  string `json:"summary"`
		Messages []ref  `json:"messages"`
		Reply    *reply `json:"reply,omitempty"`
	}
	type channel struct {
		Address     *string        `json:"address"`
		Title       string         `json:"title"`
		Description string         `json:"description"`
		Messages    map[string]ref `json:"messages"`
	}

	const format = "application/schema+json;version=draft-2020-12"
	pl := func(schemaRef string) payload {
		return payload{SchemaFormat: format, Schema: ref{Ref: "schema/" + schemaRef}}
	}
	channels := map[string]*channel{}
	for c, d := range map[Contract][2]string{
		ContractClient: {"Client contract", "jk, jkx, editors and the web UI ↔ jkd: newline-delimited JSON-RPC 2.0 over a Unix socket (loopback TCP with a token on Windows); the same messages over HTTP + SSE."},
		ContractPack:   {"Pack contract", "jkd ↔ a language pack host: newline-delimited JSON-RPC 2.0 over the two files JK_PROTOCOL_IN and JK_PROTOCOL_OUT name in the host's environment."},
		ContractWorker: {"Worker contract", "jkd ↔ a worker process: newline-delimited JSON-RPC 2.0 over the two files JK_PROTOCOL_IN and JK_PROTOCOL_OUT name in the worker's environment."},
	} {
		channels[string(c)] = &channel{Title: d[0], Description: d[1], Messages: map[string]ref{}}
	}
	messages := map[string]message{
		"error": {Name: "error", Title: "JSON-RPC error", ContentType: "application/json", Payload: pl("envelope.schema.json#/$defs/Error")},
	}
	operations := map[string]operation{}
	id := func(s string) string {
		s = strings.TrimPrefix(s, "$/")
		return strings.NewReplacer("/", "_", "$", "").Replace(s)
	}
	for _, m := range Methods {
		c := string(m.Contract)
		chRef := ref{Ref: "#/channels/" + c}
		base := c + "." + id(m.Name)
		if strings.HasPrefix(m.Name, "$/") {
			base += "_rt"
		}
		params := base + ".params"
		messages[params] = message{Name: m.Name, Title: m.Name + " params", Summary: m.Summary, ContentType: "application/json", Payload: pl(m.Params)}
		channels[c].Messages[params] = ref{Ref: "#/components/messages/" + params}
		var rep *reply
		if !m.Notification {
			result := base + ".result"
			messages[result] = message{Name: m.Name, Title: m.Name + " result", ContentType: "application/json", Payload: pl(m.Result)}
			channels[c].Messages[result] = ref{Ref: "#/components/messages/" + result}
			channels[c].Messages["error"] = ref{Ref: "#/components/messages/error"}
			rep = &reply{Channel: chRef, Messages: []ref{
				{Ref: "#/channels/" + c + "/messages/" + result},
				{Ref: "#/channels/" + c + "/messages/error"},
			}}
		}
		for _, from := range m.From {
			action := "receive"
			if from == PartyJkd {
				action = "send"
			}
			kind := "request"
			if m.Notification {
				kind = "notification"
			}
			operations[base+"."+action] = operation{
				Action: action, Channel: chRef,
				Title:    fmt.Sprintf("%s (%s, %s → %s)", m.Name, kind, from, m.Contract.Peer(from)),
				Summary:  m.Summary,
				Messages: []ref{{Ref: "#/channels/" + c + "/messages/" + params}},
				Reply:    rep,
			}
		}
	}
	doc := map[string]any{
		"asyncapi": "3.0.0",
		"info": map[string]any{
			"title":   "jk protocol",
			"version": "0.0.0",
			"description": "Generated from protocol.Methods by protocol/cmd/asyncapi; do not edit. " +
				"Every message is a JSON-RPC 2.0 request, notification or response (envelope.schema.json), " +
				"one per line; the payloads below are the params and results inside that envelope.",
		},
		"defaultContentType": "application/json",
		"channels":           channels,
		"operations":         operations,
		"components":         map[string]any{"messages": messages},
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(doc); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
