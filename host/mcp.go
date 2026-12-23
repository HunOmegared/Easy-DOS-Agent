// Easy DOS Agent host - MCP server over stdio (JSON-RPC 2.0, one message per
// line), so Claude Desktop, Claude Code, Codex, Cursor, VS Code and other MCP
// clients can use the DOS machine.
//
// Copyright (C) 2026 Daniel Szentmiklosi. GPLv3, see LICENSE.

package main

import (
	"bufio"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"sync"
	"time"
)

// lockedEncoder lets progress notifications and replies share stdout.
type lockedEncoder struct {
	mu  sync.Mutex
	enc *json.Encoder
}

func (l *lockedEncoder) Encode(v any) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.enc.Encode(v)
}

// progressEvery is how often a long tool call reports progress, so clients
// that reset their time limit on progress keep waiting (dos_wait_message).
var progressEvery = 10 * time.Second

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

var supportedVersions = []string{"2025-06-18", "2025-03-26", "2024-11-05"}

// serveMCP answers requests from r on w until r ends.
func serveMCP(s *Selector, r io.Reader, w io.Writer, logw io.Writer) error {
	logger := log.New(logw, "edahost: ", log.LstdFlags)
	enc := &lockedEncoder{enc: json.NewEncoder(w)}
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 1<<20), 16<<20)
	for sc.Scan() {
		line := sc.Bytes()
		if len(line) == 0 {
			continue
		}
		var req rpcRequest
		if err := json.Unmarshal(line, &req); err != nil {
			enc.Encode(rpcResponse{JSONRPC: "2.0", ID: json.RawMessage("null"),
				Error: &rpcError{Code: -32700, Message: "parse error"}})
			continue
		}
		if len(req.ID) == 0 { // notification
			continue
		}
		stop := startProgress(enc, req)
		result, rerr := handleMCP(s, req, logger)
		stop()
		resp := rpcResponse{JSONRPC: "2.0", ID: req.ID}
		if rerr != nil {
			resp.Error = rerr
		} else {
			resp.Result = result
		}
		if err := enc.Encode(resp); err != nil {
			return err
		}
	}
	return sc.Err()
}

func handleMCP(s *Selector, req rpcRequest, logger *log.Logger) (any, *rpcError) {
	switch req.Method {
	case "initialize":
		var p struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		json.Unmarshal(req.Params, &p)
		ver := supportedVersions[0]
		for _, v := range supportedVersions {
			if v == p.ProtocolVersion {
				ver = v
			}
		}
		return map[string]any{
			"protocolVersion": ver,
			"capabilities":    map[string]any{"tools": map[string]any{}},
			"serverInfo":      map[string]any{"name": "easy-dos-agent", "version": hostVersion},
			"instructions": "These tools reach a real MS-DOS computer over the network. " +
				"Read the screen with dos_screen, type with dos_type, then read the screen again. " +
				"DOS is slow and single-tasking: wait for a command to finish before typing the next one. " +
				"Ask the user before changing CONFIG.SYS, AUTOEXEC.BAT, formatting or deleting.",
		}, nil
	case "ping":
		return map[string]any{}, nil
	case "tools/list":
		list := []any{}
		for _, t := range tools {
			props := map[string]any{}
			required := []string{}
			for _, p := range t.Params {
				props[p.Name] = map[string]any{"type": p.Type, "description": p.Description}
				if p.Required {
					required = append(required, p.Name)
				}
			}
			list = append(list, map[string]any{
				"name":        t.Name,
				"description": t.Description,
				"inputSchema": map[string]any{"type": "object", "properties": props, "required": required},
			})
		}
		return map[string]any{"tools": list}, nil
	case "tools/call":
		var p struct {
			Name      string         `json:"name"`
			Arguments map[string]any `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &p); err != nil {
			return nil, &rpcError{Code: -32602, Message: "bad parameters"}
		}
		t := findTool(p.Name)
		if t == nil {
			return nil, &rpcError{Code: -32602, Message: "unknown tool " + p.Name}
		}
		if p.Arguments == nil {
			p.Arguments = map[string]any{}
		}
		logger.Printf("%s %v", p.Name, p.Arguments)
		if t.Image != nil {
			pic, text, err := t.Image(s, p.Arguments)
			if err != nil {
				logger.Printf("%s failed: %v", p.Name, err)
				return map[string]any{"content": []any{map[string]any{"type": "text", "text": "Error: " + err.Error()}},
					"isError": true}, nil
			}
			if pic == nil { // a text screen: text only
				return map[string]any{"content": []any{map[string]any{"type": "text", "text": text}}}, nil
			}
			return map[string]any{"content": []any{
				map[string]any{"type": "image", "data": base64.StdEncoding.EncodeToString(pic), "mimeType": "image/png"},
				map[string]any{"type": "text", "text": text}}}, nil
		}
		text, err := t.Run(s, p.Arguments)
		if err != nil {
			logger.Printf("%s failed: %v", p.Name, err)
			return map[string]any{"content": []any{map[string]any{"type": "text", "text": "Error: " + err.Error()}},
				"isError": true}, nil
		}
		return map[string]any{"content": []any{map[string]any{"type": "text", "text": text}}}, nil
	default:
		return nil, &rpcError{Code: -32601, Message: fmt.Sprintf("method %q not found", req.Method)}
	}
}

// startProgress sends notifications/progress while a tools/call runs, when
// the client gave a progress token. It returns a function that stops it.
func startProgress(enc *lockedEncoder, req rpcRequest) func() {
	var p struct {
		Meta struct {
			ProgressToken json.RawMessage `json:"progressToken"`
		} `json:"_meta"`
	}
	if req.Method != "tools/call" || json.Unmarshal(req.Params, &p) != nil || len(p.Meta.ProgressToken) == 0 {
		return func() {}
	}
	done := make(chan struct{})
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		t := time.NewTicker(progressEvery)
		defer t.Stop()
		n := 0
		for {
			select {
			case <-done:
				return
			case <-t.C:
				n++
				enc.Encode(map[string]any{"jsonrpc": "2.0", "method": "notifications/progress",
					"params": map[string]any{"progressToken": p.Meta.ProgressToken, "progress": n,
						"message": "still waiting"}})
			}
		}
	}()
	return func() { close(done); <-finished }
}
