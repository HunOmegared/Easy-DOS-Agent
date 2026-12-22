// Easy DOS Agent host - run a DOS command and return what it printed.
//
// The command is typed at the DOS prompt (through the BIOS keyboard buffer),
// then the screen is watched until a new, empty prompt appears. The output is
// the text between the command line and that prompt. With capture, the
// output is redirected to a file and read back, so long output that scrolls
// off the screen is not lost.
//
// Copyright (C) 2026 Daniel Szentmiklosi. GPLv3, see LICENSE.

package main

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
)

// a DOS prompt with nothing typed after it, e.g. "C:\>" or "C:\GAMES>"
var promptRe = regexp.MustCompile(`^[A-Za-z]:\\[^>]*>$`)

// The output file goes on the drive of the prompt (a floppy-only machine
// has no C:).
func captureFile(prompt string) string {
	return prompt[:1] + `:\EDARUN.TMP`
}

// RunResult is what Run found.
type RunResult struct {
	Output   string // the lines the command printed
	Finished bool   // a new prompt appeared
	Scrolled bool   // the start of the output scrolled off the screen
	Screen   Screen // the screen at the end
}

func chatWindowOpen(s Screen) bool {
	for _, l := range s.Lines {
		if strings.Contains(l, "Easy DOS Agent - chat with the AI") {
			return true
		}
	}
	return false
}

// atPrompt gives the prompt text if the cursor stands right after an empty
// DOS prompt.
func atPrompt(s Screen) (string, bool) {
	row, col := int(s.Video.CursorRow), int(s.Video.CursorCol)
	if row < 0 || row >= len(s.Lines) {
		return "", false
	}
	line := s.Lines[row]
	if len(line) > col {
		return "", false // something stands after the cursor
	}
	line = strings.TrimRight(line, " ")
	if !promptRe.MatchString(line) {
		return "", false
	}
	return line, true
}

func sameScreen(a, b Screen) bool {
	if a.Video.CursorRow != b.Video.CursorRow || a.Video.CursorCol != b.Video.CursorCol || len(a.Lines) != len(b.Lines) {
		return false
	}
	for i := range a.Lines {
		if a.Lines[i] != b.Lines[i] {
			return false
		}
	}
	return true
}

// Run types command at the DOS prompt and waits up to timeout for the next prompt.
func (a *Agent) Run(command string, timeout time.Duration, capture bool) (RunResult, error) {
	command = strings.TrimSpace(command)
	if command == "" || strings.ContainsAny(command, "\r\n") {
		return RunResult{}, errors.New("give one command line")
	}
	start, err := a.ReadScreen()
	if err != nil {
		return RunResult{}, err
	}
	if chatWindowOpen(start) {
		return RunResult{}, errors.New("the chat window is open on the DOS machine: ask the user to close it (Esc) first")
	}
	prompt, ok := atPrompt(start)
	if !ok {
		return RunResult{Screen: start}, errors.New("the DOS machine is not waiting at an empty prompt (a program runs, or " +
			"something is typed already); look at the screen with dos_screen")
	}
	line := command
	if capture {
		if strings.Contains(command, ">") {
			return RunResult{}, errors.New("the command redirects its output already; run it without capture")
		}
		line += " > " + captureFile(prompt)
	}
	escaped := strings.NewReplacer("{", "{{", "}", "}}").Replace(line)
	keys, err := parseKeysCP(escaped+"{ENTER}", a.CP())
	if err != nil {
		return RunResult{}, err
	}
	if err := a.SendKeys(keys); err != nil {
		return RunResult{}, err
	}
	echo := prompt + line
	deadline := time.Now().Add(timeout)
	var last Screen
	stable := 0
	for time.Now().Before(deadline) {
		time.Sleep(250 * time.Millisecond)
		s, err := a.ReadScreen()
		if err != nil {
			stable = 0
			continue // graphics mode for a while: keep waiting
		}
		if _, ok := atPrompt(s); ok && !sameScreen(s, start) && !chatWindowOpen(s) {
			if sameScreen(s, last) {
				stable++
			} else {
				stable = 0
			}
			if stable >= 1 {
				res := RunResult{Finished: true, Screen: s}
				res.Output, res.Scrolled = outputBetween(s, echo)
				if capture {
					data, _, err := a.ReadFile(captureFile(prompt), 1<<20)
					if err == nil {
						text, _ := fromDOSText(data, a.CP())
						res.Output, res.Scrolled = strings.TrimRight(text, "\r\n "), false
						a.Delete(captureFile(prompt))
					}
				}
				return res, nil
			}
		} else {
			stable = 0
		}
		last = s
	}
	s, _ := a.ReadScreen()
	return RunResult{Screen: s}, nil
}

// outputBetween takes the lines between the echoed command line and the
// final prompt (the cursor line).
func outputBetween(s Screen, echo string) (string, bool) {
	end := int(s.Video.CursorRow)
	from, scrolled := -1, false
	for i := end - 1; i >= 0; i-- {
		if strings.TrimRight(s.Lines[i], " ") == echo {
			from = i + 1
			break
		}
	}
	if from < 0 { // the command line scrolled away (or wrapped)
		from, scrolled = 0, true
	}
	out := s.Lines[from:end]
	for len(out) > 0 && strings.TrimSpace(out[len(out)-1]) == "" {
		out = out[:len(out)-1]
	}
	for len(out) > 0 && strings.TrimSpace(out[0]) == "" {
		out = out[1:]
	}
	return strings.Join(out, "\n"), scrolled
}

func init() {
	tools = append(tools, Tool{
		Name: "dos_run",
		Description: "Runs one DOS command at the prompt (like typing it and pressing Enter), waits until the prompt " +
			"comes back and returns what the command printed. The machine must be waiting at an empty DOS prompt. " +
			"Use capture_to_file for long output (the output is redirected to a file and read back). For programs " +
			"that do not come back to the prompt (games, editors, menus) use dos_type and dos_screen instead.",
		Params: []Param{agentParam,
			{Name: "command", Type: "string", Description: "The command line, e.g. DIR C:\\GAMES /W", Required: true},
			{Name: "timeout_s", Type: "integer", Description: "Seconds to wait for the prompt (1-55, default 30)."},
			{Name: "capture_to_file", Type: "boolean", Description: "Redirect the output to a file and read it back " +
				"(complete output even when it scrolls; not for programs that write directly to the screen)."}},
		Run: func(s *Selector, args map[string]any) (string, error) {
			wait := 30
			if v, ok := num(args, "timeout_s"); ok {
				wait = v
			}
			if wait < 1 {
				return "", errors.New("timeout_s must be between 1 and 55")
			}
			if wait > 55 {
				wait = 55
			}
			a, err := s.Get(str(args, "agent"))
			if err != nil {
				return "", err
			}
			capture, _ := args["capture_to_file"].(bool)
			r, err := a.Run(str(args, "command"), time.Duration(wait)*time.Second, capture)
			if err != nil {
				if len(r.Screen.Lines) > 0 {
					return "", fmt.Errorf("%v\n\n%s", err, r.Screen)
				}
				return "", err
			}
			if !r.Finished {
				return fmt.Sprintf("The command is still running after %d s (no prompt yet). The screen now:\n\n%s",
					wait, r.Screen), nil
			}
			out := r.Output
			if out == "" {
				out = "(no output)"
			}
			if r.Scrolled {
				out = "(the start of the output scrolled off the screen; run it again with capture_to_file)\n" + out
			}
			return out, nil
		},
	})
}
