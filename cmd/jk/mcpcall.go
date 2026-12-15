package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"jumpkick.build/jk/cmd/jk/internal/mcpbridge"
)

// toolAnswer is one MCP tools/call's answer: its text and whether the tool said it failed.
type toolAnswer struct {
	Text       string
	IsError    bool
	Structured json.RawMessage
}

// callTool calls one of jkd's MCP tools for project (the workspace root) through the same bridge
// jk mcp runs: the verbs whose backend jkd serves only as a tool (the refactorings, read, query)
// answer on the command line exactly as they answer an agent, except that the calls an answer
// names next are jk's command line (Jk-Calls: cli).
func (c *client) callTool(ctx context.Context, project, tool string, arguments map[string]any) (toolAnswer, error) {
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	done := make(chan error, 1)
	go func() {
		err := mcpbridge.Run(ctx, mcpbridge.Config{
			In: inR, Out: outW, Err: io.Discard, Project: project, Env: envMap(c.environ()), CLICalls: true,
			Discover: func(ctx context.Context) (mcpbridge.Endpoint, error) { return c.mcpEndpoint(ctx) },
		})
		outW.CloseWithError(errors.Join(err, io.EOF))
		done <- err
	}()
	defer func() {
		inW.Close()
		go io.Copy(io.Discard, outR) //nolint:errcheck // drained so the bridge can finish
		<-done
	}()
	lines := bufio.NewReaderSize(outR, 1<<20)
	await := func(id int) (map[string]json.RawMessage, error) {
		for {
			line, err := lines.ReadString('\n')
			if strings.TrimSpace(line) != "" {
				var m map[string]json.RawMessage
				if json.Unmarshal([]byte(line), &m) == nil && string(m["id"]) == fmt.Sprint(id) {
					return m, nil
				}
			}
			if err != nil {
				return nil, fmt.Errorf("jkd's MCP endpoint closed before it answered: %w", err)
			}
		}
	}
	send := func(v any) error {
		b, err := json.Marshal(v)
		if err != nil {
			return err
		}
		_, err = inW.Write(append(b, '\n'))
		return err
	}
	if err := send(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "initialize", "params": map[string]any{
		"protocolVersion": "2025-06-18", "capabilities": map[string]any{},
		"clientInfo": map[string]any{"name": "jk", "version": version}}}); err != nil {
		return toolAnswer{}, err
	}
	m, err := await(1)
	if err != nil {
		return toolAnswer{}, err
	}
	if e := m["error"]; len(e) > 0 {
		return toolAnswer{}, fmt.Errorf("MCP initialize: %s", rpcMessage(e))
	}
	if err := send(map[string]any{"jsonrpc": "2.0", "method": "notifications/initialized"}); err != nil {
		return toolAnswer{}, err
	}
	if err := send(map[string]any{"jsonrpc": "2.0", "id": 2, "method": "tools/call", "params": map[string]any{"name": tool, "arguments": arguments}}); err != nil {
		return toolAnswer{}, err
	}
	m, err = await(2)
	if err != nil {
		return toolAnswer{}, err
	}
	if e := m["error"]; len(e) > 0 {
		return toolAnswer{}, errors.New(rpcMessage(e))
	}
	var res struct {
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
		IsError    bool            `json:"isError"`
		Structured json.RawMessage `json:"structuredContent"`
	}
	if err := json.Unmarshal(m["result"], &res); err != nil {
		return toolAnswer{}, fmt.Errorf("the %s tool's answer: %w", tool, err)
	}
	var text []string
	for _, p := range res.Content {
		if p.Type == "text" {
			text = append(text, p.Text)
		}
	}
	return toolAnswer{Text: strings.Join(text, "\n"), IsError: res.IsError, Structured: res.Structured}, nil
}

func rpcMessage(raw json.RawMessage) string {
	var e struct {
		Message string `json:"message"`
	}
	if json.Unmarshal(raw, &e) == nil && e.Message != "" {
		return e.Message
	}
	return string(raw)
}
