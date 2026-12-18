// Easy DOS Agent host - talking with the user at the DOS machine (CHAT.COM).
//
// Copyright (C) 2026 Daniel Szentmiklosi. GPLv3, see LICENSE.

package main

import (
	"errors"
	"fmt"
	"strings"
	"time"
)

const (
	opMsgGet = 13
	opMsgPut = 14

	flagMailbox = 8
	maxAnswer   = 1000
)

// chatText makes an answer printable on the DOS screen in its code page.
// Letters the code page lacks get a close relative (ő -> ö in 437), else '?'.
func chatText(s string, cp *CodePage) (b []byte, cut bool) {
	repl := strings.NewReplacer("\r", "", "’", "'", "‘", "'",
		"“", "\"", "”", "\"", "„", "\"", "–", "-", "—", "-", "…", "...")
	near := map[rune]rune{'ő': 'ö', 'Ő': 'Ö', 'ű': 'ü', 'Ű': 'Ü', 'Ú': 'U', 'Í': 'I', 'Ó': 'O', 'Á': 'A',
		'ú': 'u', 'í': 'i', 'ó': 'o', 'á': 'a', 'é': 'e', 'É': 'E', 'ö': 'o', 'Ö': 'O', 'ü': 'u', 'Ü': 'U'}
	for _, r := range repl.Replace(s) {
		switch {
		case r == '\n' || r == '\t' || (r >= 0x20 && r < 0x7F):
			b = append(b, byte(r))
		default:
			if c, ok := cp.Byte(r); ok {
				b = append(b, c)
			} else if c, ok := cp.Byte(near[r]); ok && near[r] != 0 {
				b = append(b, c)
			} else if n, ok := near[near[r]]; ok && n < 0x80 {
				b = append(b, byte(n))
			} else {
				b = append(b, '?')
			}
		}
	}
	if len(b) > maxAnswer {
		return append(b[:maxAnswer-4], " ..."...), true
	}
	return b, false
}

func init() {
	tools = append(tools,
		Tool{
			Name: "dos_wait_message",
			Description: "Waits for a message typed by the user at the DOS machine (chat window opened with both " +
				"Shift keys, or CHAT.COM) and returns it. Answer it with dos_reply (the user waits for that), then " +
				"call dos_wait_message again to keep listening. While you call it, the DOS chat window shows " +
				"'AI is listening'. Returns 'No message yet' after the timeout; then simply call it again. " +
				"If the user types only 'bye', 'stop' or 'vége', stop listening and say goodbye with dos_reply.",
			Params: []Param{agentParam,
				{Name: "timeout_s", Type: "integer", Description: "Seconds to wait (1-55, default 50). Longer waits are cut to 55: MCP clients give up on a call after about a minute."}},
			Run: func(s *Selector, args map[string]any) (string, error) {
				wait := 50
				if v, ok := num(args, "timeout_s"); ok {
					wait = v
				}
				if wait > 55 {
					wait = 55 // clients stop waiting after about a minute, and a call that runs on blocks the next ones
				}
				if wait < 1 {
					return "", errors.New("timeout_s must be between 1 and 55")
				}
				a, err := s.Get(str(args, "agent"))
				if err != nil {
					return "", err
				}
				if f, err := a.Flags(); err == nil && f&flagMailbox == 0 {
					return "", errors.New("this EDA.COM has no mailbox yet (update it)")
				}
				end := time.Now().Add(time.Duration(wait) * time.Second)
				for {
					r, err := a.call(opMsgGet, []byte{a.lastMsg})
					if err != nil {
						return "", err
					}
					if len(r.data) >= 2 && r.data[1] > 0 && len(r.data) >= 2+int(r.data[1]) {
						a.lastMsg = r.data[0]
						text, _ := fromDOSText(r.data[2:2+int(r.data[1])], a.CP())
						return fmt.Sprintf("Message from the user at the DOS machine: %s", text), nil
					}
					if len(r.data) >= 1 {
						a.lastMsg = r.data[0] // nothing new: remember where we are
					}
					if time.Now().After(end) {
						return "No message yet.", nil
					}
					time.Sleep(400 * time.Millisecond)
				}
			},
		},
		Tool{
			Name: "dos_reply",
			Description: "Shows an answer to the user at the DOS machine (in CHAT.COM), up to 1000 characters, " +
				"plain text, in the DOS machine's code page (letters it lacks are simplified). Keep it short: " +
				"the chat window shows about 16 lines of 72 characters.",
			Params: []Param{agentParam, {Name: "text", Type: "string", Description: "The answer.", Required: true}},
			Run: func(s *Selector, args map[string]any) (string, error) {
				a, err := s.Get(str(args, "agent"))
				if err != nil {
					return "", err
				}
				b, cut := chatText(str(args, "text"), a.CP())
				if _, err := a.call(opMsgPut, b); err != nil {
					return "", err
				}
				if cut {
					return "Answer shown, cut to 1000 characters.", nil
				}
				return "Answer shown.", nil
			},
		})
}
