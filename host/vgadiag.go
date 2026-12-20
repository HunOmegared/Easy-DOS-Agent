// Easy DOS Agent host - a diagnostic tool for the VGA operation: runs one
// kind of request many times, optionally with pauses, so that a problem with
// a program running on the DOS machine (e.g. under a DOS extender) can be
// narrowed down step by step.
//
// Copyright (C) 2026 Daniel Szentmiklosi. GPLv3, see LICENSE.

package main

import (
	"errors"
	"fmt"
	"time"
)

func init() {
	tools = append(tools, Tool{
		Name: "dos_debug_vga",
		Description: "Diagnostics for screenshots (only when asked to test): repeats one kind of request. " +
			"what: info (HELLO, no VGA access), state (VGA registers and palette), plane (64 KB of display " +
			"memory without bank switching), bank (64 KB through SVGA bank 1). Stops at the first error.",
		Params: []Param{agentParam,
			{Name: "what", Type: "string", Description: "info, state, plane or bank", Required: true},
			{Name: "count", Type: "integer", Description: "How many times (1-500, default 20)."},
			{Name: "delay_ms", Type: "integer", Description: "Pause between requests (0-1000 ms, default 0)."}},
		Run: func(s *Selector, args map[string]any) (string, error) {
			count, delay := 20, 0
			if v, ok := num(args, "count"); ok {
				count = v
			}
			if v, ok := num(args, "delay_ms"); ok {
				delay = v
			}
			if count < 1 || count > 500 || delay < 0 || delay > 1000 {
				return "", errors.New("count 1-500, delay_ms 0-1000")
			}
			a, err := s.Get(str(args, "agent"))
			if err != nil {
				return "", err
			}
			what := str(args, "what")
			start := time.Now()
			reqs := 0
			for i := 0; i < count; i++ {
				var err error
				switch what {
				case "info":
					_, err = a.Hello()
					reqs++
				case "state":
					_, err = a.VGAState()
					reqs++
				case "plane":
					_, err = vgaPaced(a, 0xFF, 0xFF, delay)
					reqs += 47
				case "bank":
					_, err = vgaPaced(a, 0xFF, 16, delay)
					reqs += 47
				default:
					return "", errors.New("what: info, state, plane or bank")
				}
				if err != nil {
					return "", fmt.Errorf("failed at round %d after %d requests (%v): %v", i+1, reqs,
						time.Since(start).Round(time.Millisecond), err)
				}
				if delay > 0 {
					time.Sleep(time.Duration(delay) * time.Millisecond)
				}
			}
			return fmt.Sprintf("%d rounds of %s, %d requests in %v: all answered.", count, what, reqs,
				time.Since(start).Round(time.Millisecond)), nil
		},
	})
}

// vgaPaced reads 64 KB like the screenshot does, with a pause between the requests.
func vgaPaced(a *Agent, plane, bank byte, delay int) ([]byte, error) {
	var out []byte
	for off := 0; off < 0x10000; off += maxPeek {
		n := maxPeek
		if off+n > 0x10000 {
			n = 0x10000 - off
		}
		b, err := a.vgaRead(plane, bank, off, n)
		if err != nil {
			return nil, err
		}
		out = append(out, b...)
		if delay > 0 {
			time.Sleep(time.Duration(delay) * time.Millisecond)
		}
	}
	return out, nil
}
