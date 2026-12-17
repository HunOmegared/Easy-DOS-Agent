// Easy DOS Agent host - the tools offered to people (command line) and AI
// agents (MCP). Both use the same functions, so they behave the same.
//
// Copyright (C) 2026 Daniel Szentmiklosi. GPLv3, see LICENSE.

package main

import (
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Tool is one action on the DOS machine.
type Tool struct {
	Name        string
	Description string
	Params      []Param
	Run         func(s *Selector, args map[string]any) (string, error)
}

type Param struct {
	Name, Type, Description string
	Required                bool
}

var agentParam = Param{Name: "agent", Type: "string",
	Description: "Which DOS machine: its name or IP address. Leave out when there is only one."}

var tools = []Tool{
	{
		Name:        "dos_list_agents",
		Description: "Lists the DOS machines on the local network that run the Easy DOS Agent (EDA.COM).",
		Run: func(s *Selector, args map[string]any) (string, error) {
			found, err := s.Discover()
			if err != nil {
				return "", err
			}
			if len(found) == 0 {
				return "No DOS agent answered. " + strings.TrimPrefix(s.nobodyText(), "no DOS agent answered on the network; "), nil
			}
			var b strings.Builder
			for _, f := range found {
				fmt.Fprintf(&b, "%s at %s\n", f.Hello, f.Addr.IP)
			}
			return b.String(), nil
		},
	},
	{
		Name:        "dos_info",
		Description: "Shows the agent version, DOS version and packet counters of a DOS machine.",
		Params:      []Param{agentParam},
		Run: func(s *Selector, args map[string]any) (string, error) {
			a, err := s.Get(str(args, "agent"))
			if err != nil {
				return "", err
			}
			h, err := a.Hello()
			if err != nil {
				return "", err
			}
			return h.String() + " at " + a.Addr.IP.String(), nil
		},
	},
	{
		Name: "dos_screen",
		Description: "Reads the text on the DOS machine's screen, line by line, with the cursor position. " +
			"Use it after typing to see what happened. Works while any text-mode program runs.",
		Params: []Param{agentParam},
		Run: func(s *Selector, args map[string]any) (string, error) {
			a, err := s.Get(str(args, "agent"))
			if err != nil {
				return "", err
			}
			sc, err := a.ReadScreen()
			if err != nil {
				return "", err
			}
			return sc.String(), nil
		},
	},
	{
		Name: "dos_type",
		Description: "Types on the DOS machine's keyboard, as if a person typed. " + KeyHelp +
			" Example: \"dir /w{ENTER}\". Commands take time to run: read the screen afterwards " +
			"(wait_ms waits before returning).",
		Params: []Param{agentParam,
			{Name: "text", Type: "string", Description: "What to type, with {KEY} names for special keys.", Required: true},
			{Name: "wait_ms", Type: "integer", Description: "Milliseconds to wait after typing (0-30000, default 500)."}},
		Run: func(s *Selector, args map[string]any) (string, error) {
			keys, err := ParseKeys(str(args, "text"))
			if err != nil {
				return "", err
			}
			a, err := s.Get(str(args, "agent"))
			if err != nil {
				return "", err
			}
			if err := a.SendKeys(keys); err != nil {
				return "", err
			}
			wait := 500
			if v, ok := num(args, "wait_ms"); ok {
				wait = v
			}
			if wait < 0 || wait > 30000 {
				return "", errors.New("wait_ms must be between 0 and 30000")
			}
			time.Sleep(time.Duration(wait) * time.Millisecond)
			return fmt.Sprintf("Typed %d keys.", len(keys)), nil
		},
	},
	{
		Name: "dos_peek",
		Description: "Reads memory of the DOS machine below 1 MB and shows it as a hex dump " +
			"(e.g. the BIOS data area at 0040:0000). Read only.",
		Params: []Param{agentParam,
			{Name: "address", Type: "string", Description: "segment:offset in hex, e.g. 0040:0000", Required: true},
			{Name: "length", Type: "integer", Description: "Number of bytes, 1-4096 (default 256)."}},
		Run: func(s *Selector, args map[string]any) (string, error) {
			seg, off, err := parseSegOff(str(args, "address"))
			if err != nil {
				return "", err
			}
			n := 256
			if v, ok := num(args, "length"); ok {
				n = v
			}
			if n < 1 || n > 4096 {
				return "", errors.New("length must be between 1 and 4096")
			}
			a, err := s.Get(str(args, "agent"))
			if err != nil {
				return "", err
			}
			data, err := a.Peek(seg, off, n)
			if err != nil {
				return "", err
			}
			return fmt.Sprintf("%04X:%04X, %d bytes\n", seg, off, n) + hex.Dump(data), nil
		},
	},
}

func findTool(name string) *Tool {
	for i := range tools {
		if tools[i].Name == name {
			return &tools[i]
		}
	}
	return nil
}

func parseSegOff(s string) (uint16, uint16, error) {
	p := strings.SplitN(strings.TrimSpace(s), ":", 2)
	if len(p) != 2 {
		return 0, 0, fmt.Errorf("address %q must be segment:offset in hex, e.g. B800:0000", s)
	}
	seg, err1 := strconv.ParseUint(strings.TrimSuffix(strings.ToUpper(p[0]), "H"), 16, 16)
	off, err2 := strconv.ParseUint(strings.TrimSuffix(strings.ToUpper(p[1]), "H"), 16, 16)
	if err1 != nil || err2 != nil {
		return 0, 0, fmt.Errorf("address %q must be segment:offset in hex, e.g. B800:0000", s)
	}
	return uint16(seg), uint16(off), nil
}

func str(args map[string]any, k string) string {
	if v, ok := args[k].(string); ok {
		return v
	}
	return ""
}

func num(args map[string]any, k string) (int, bool) {
	switch v := args[k].(type) {
	case float64:
		return int(v), true
	case int:
		return v, true
	case string:
		n, err := strconv.Atoi(v)
		return n, err == nil
	}
	return 0, false
}
