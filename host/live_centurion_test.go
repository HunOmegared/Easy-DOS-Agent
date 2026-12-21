package main

import (
	"fmt"
	"os"
	"strings"
	"testing"
)

// Run with CENTURION=127.0.0.1:2323 and the emulator started as
// ./centurion -d -s 1 -S 10 -l 2323 (the diag board's Test OS).
func TestLiveCenturion(t *testing.T) {
	addr := os.Getenv("CENTURION")
	if addr == "" {
		t.Skip("CENTURION not set")
	}
	code, err := os.ReadFile(os.Getenv("CODE"))
	if err != nil {
		t.Fatal(err)
	}
	s := &Selector{}
	call := func(name string, args map[string]any) string {
		out, err := findTool(name).Run(s, args)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		fmt.Printf("--- %s %v\n%s\n", name, args["text"], out)
		return out
	}
	call("term_open", map[string]any{"target": "tcp:" + addr, "name": "centurion", "char_delay_ms": 5.0})
	var hex strings.Builder
	hex.WriteString("M0100 ")
	for _, b := range code {
		fmt.Fprintf(&hex, "%02X ", b)
	}
	call("term_send", map[string]any{"text": hex.String(), "idle_ms": 500.0, "timeout_s": 30.0})
	// read it back: M0100 then space shows each byte
	out := call("term_send", map[string]any{"text": "{ENTER}M0100" + strings.Repeat(" ", 8), "idle_ms": 500.0})
	_ = out
	call("term_send", map[string]any{"text": "{ENTER}G0100{ENTER}", "wait_for": "Liftoff", "timeout_s": 10.0})
}
