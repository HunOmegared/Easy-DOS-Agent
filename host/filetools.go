// Easy DOS Agent host - file tools for people (command line) and AI agents (MCP).
//
// Copyright (C) 2026 Daniel Szentmiklosi. GPLv3, see LICENSE.

package main

import (
	"bytes"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"
)

func init() {
	tools = append(tools, fileTools...)
}

var pathParam = Param{Name: "path", Type: "string", Required: true,
	Description: `Full DOS path, e.g. C:\CONFIG.SYS`}

// fileAgent finds the agent and checks that it can do file operations.
func fileAgent(s *Selector, args map[string]any) (*Agent, error) {
	a, err := s.Get(str(args, "agent"))
	if err != nil {
		return nil, err
	}
	f, err := a.Flags()
	if err != nil {
		return nil, err
	}
	if f&flagFiles == 0 {
		return nil, errors.New("this agent cannot do file operations (EDA.COM older than 0.1 with files, or DOS older than 3.10)")
	}
	return a, nil
}

var fileTools = []Tool{
	{
		Name: "dos_list_dir",
		Description: `Lists a directory on the DOS machine (like DIR): name, size or <DIR>, date. ` +
			`Give a directory (C:\, C:\DOS) or a pattern (C:\*.BAT).`,
		Params: []Param{agentParam, pathParam},
		Run: func(s *Selector, args map[string]any) (string, error) {
			p, err := checkDOSPath(str(args, "path"))
			if err != nil {
				return "", err
			}
			a, err := fileAgent(s, args)
			if err != nil {
				return "", err
			}
			given := p
			if !strings.ContainsAny(p, "*?") {
				p = strings.TrimSuffix(p, `\`) + `\*.*`
			}
			list, err := a.List(p, true)
			var de DOSError
			if err != nil && errors.As(err, &de) && given != p && !strings.HasSuffix(given, `\`) {
				// not a directory: maybe a single file (C:\DOS\EMM386.EXE)
				if l2, err2 := a.List(given, true); err2 == nil && len(l2) > 0 {
					list, err, p = l2, nil, given
				}
			}
			if err != nil {
				return "", err
			}
			var b strings.Builder
			fmt.Fprintf(&b, "%s: %d entries\n", p, len(list))
			for _, e := range list {
				size := fmt.Sprintf("%10d", e.Size)
				if e.IsDir() {
					size = "     <DIR>"
				}
				fmt.Fprintf(&b, "%-12s %s  %s\n", e.Name, size, e.Stamp())
			}
			return b.String(), nil
		},
	},
	{
		Name: "dos_read_file",
		Description: "Reads a file on the DOS machine. Text files are shown as text (code page 437 converted); " +
			"binary files as a hex dump of the start.",
		Params: []Param{agentParam, pathParam},
		Run: func(s *Selector, args map[string]any) (string, error) {
			p, err := checkDOSPath(str(args, "path"))
			if err != nil {
				return "", err
			}
			a, err := fileAgent(s, args)
			if err != nil {
				return "", err
			}
			data, size, err := a.ReadFile(p, 256<<10)
			if err != nil {
				return "", err
			}
			cut := ""
			if uint32(len(data)) < size {
				cut = fmt.Sprintf(" (first %d bytes shown)", len(data))
			}
			if text, ok := fromDOSText(data, a.CP()); ok {
				return fmt.Sprintf("%s, %d bytes%s:\n%s", p, size, cut, text), nil
			}
			if len(data) > 1024 {
				data, cut = data[:1024], " (binary, first 1024 bytes shown)"
			}
			return fmt.Sprintf("%s, %d bytes%s:\n%s", p, size, cut, hex.Dump(data)), nil
		},
	},
	{
		Name: "dos_write_file",
		Description: "Writes a text file on the DOS machine (creates it or replaces it). The text is converted to " +
			"the DOS machine's code page (e.g. 437 or 852) with CR LF line ends. If the file exists, a copy is saved on the PC first and the result " +
			"is read back to check it. Ask the user before changing CONFIG.SYS, AUTOEXEC.BAT or other system files.",
		Params: []Param{agentParam, pathParam,
			{Name: "content", Type: "string", Description: "The whole new content of the file.", Required: true}},
		Run: func(s *Selector, args map[string]any) (string, error) {
			p, err := checkDOSPath(str(args, "path"))
			if err != nil {
				return "", err
			}
			if strings.ContainsAny(p, "*?") {
				return "", errors.New("wildcards are not allowed here")
			}
			a, err := fileAgent(s, args)
			if err != nil {
				return "", err
			}
			data, err := toDOSText(str(args, "content"), a.CP())
			if err != nil {
				return "", err
			}
			return writeWithBackup(s, args, p, data)
		},
	},
	{
		Name:        "dos_delete_file",
		Description: "Deletes a file on the DOS machine; a copy is saved on the PC first. Ask the user first.",
		Params:      []Param{agentParam, pathParam},
		Run: func(s *Selector, args map[string]any) (string, error) {
			p, err := checkDOSPath(str(args, "path"))
			if err != nil {
				return "", err
			}
			if strings.ContainsAny(p, "*?") {
				return "", errors.New("wildcards are not allowed here")
			}
			a, err := fileAgent(s, args)
			if err != nil {
				return "", err
			}
			saved, err := a.backup(p)
			if err != nil {
				return "", err
			}
			if err := a.Delete(p); err != nil {
				return "", err
			}
			if saved == "" {
				return "Deleted " + p + ".", nil
			}
			return fmt.Sprintf("Deleted %s (copy saved on the PC: %s).", p, saved), nil
		},
	},
	{
		Name:        "dos_make_dir",
		Description: "Creates a directory on the DOS machine.",
		Params:      []Param{agentParam, pathParam},
		Run: func(s *Selector, args map[string]any) (string, error) {
			p, err := checkDOSPath(str(args, "path"))
			if err != nil {
				return "", err
			}
			a, err := fileAgent(s, args)
			if err != nil {
				return "", err
			}
			if err := a.Mkdir(strings.TrimSuffix(p, `\`)); err != nil {
				return "", err
			}
			return "Created " + p + ".", nil
		},
	},
	{
		Name: "dos_copy_to_dos",
		Description: "Copies a file from this PC to the DOS machine, byte for byte (drivers, programs, archives). " +
			"An existing DOS file is backed up on the PC first.",
		Params: []Param{agentParam,
			{Name: "local_path", Type: "string", Description: "File on this PC.", Required: true},
			{Name: "path", Type: "string", Description: `Full DOS path to write, e.g. C:\DRIVERS\SB16.EXE`, Required: true}},
		Run: func(s *Selector, args map[string]any) (string, error) {
			p, err := checkDOSPath(str(args, "path"))
			if err != nil {
				return "", err
			}
			data, err := os.ReadFile(str(args, "local_path"))
			if err != nil {
				return "", err
			}
			if len(data) > 16<<20 {
				return "", errors.New("files over 16 MB are not supported")
			}
			return writeWithBackup(s, args, p, data)
		},
	},
	{
		Name:        "dos_copy_from_dos",
		Description: "Copies a file from the DOS machine to this PC, byte for byte. Does not overwrite a PC file.",
		Params: []Param{agentParam, pathParam,
			{Name: "local_path", Type: "string", Description: "Where to save it on this PC (must not exist).", Required: true}},
		Run: func(s *Selector, args map[string]any) (string, error) {
			p, err := checkDOSPath(str(args, "path"))
			if err != nil {
				return "", err
			}
			local := str(args, "local_path")
			if _, err := os.Stat(local); err == nil {
				return "", fmt.Errorf("%s already exists on the PC", local)
			}
			a, err := fileAgent(s, args)
			if err != nil {
				return "", err
			}
			data, size, err := a.ReadFile(p, 16<<20)
			if err != nil {
				return "", err
			}
			if uint32(len(data)) != size {
				return "", fmt.Errorf("read %d of %d bytes (files over 16 MB are not supported)", len(data), size)
			}
			if err := os.WriteFile(local, data, 0o644); err != nil {
				return "", err
			}
			return fmt.Sprintf("Copied %s (%d bytes) to %s.", p, len(data), local), nil
		},
	},
}

func init() {
	tools = append(tools, Tool{
		Name: "dos_reboot",
		Description: "Restarts the DOS machine (warm boot, after writing the disk buffers) and waits until the " +
			"agent is back, which needs EDA.COM in AUTOEXEC.BAT. Use it after changing CONFIG.SYS or AUTOEXEC.BAT. " +
			"Ask the user first: a running program loses unsaved work.",
		Params: []Param{agentParam,
			{Name: "wait_s", Type: "integer", Description: "Seconds to wait for the agent to come back (10-300, default 120)."}},
		Run: func(s *Selector, args map[string]any) (string, error) {
			wait := 120
			if v, ok := num(args, "wait_s"); ok {
				wait = v
			}
			if wait < 10 || wait > 300 {
				return "", errors.New("wait_s must be between 10 and 300")
			}
			a, err := fileAgent(s, args)
			if err != nil {
				return "", err
			}
			if _, err := a.fileCall(opReboot, nil); err != nil {
				return "", err
			}
			start := time.Now()
			time.Sleep(5 * time.Second) // the old agent is gone after two timer ticks
			for time.Since(start) < time.Duration(wait)*time.Second {
				if h, err := a.Hello(); err == nil {
					return fmt.Sprintf("Restarted; the agent was back after %d seconds (%s).",
						int(time.Since(start).Seconds()), h), nil
				}
				time.Sleep(time.Second)
			}
			return "", fmt.Errorf("the machine was restarted, but the agent did not come back within %d seconds "+
				"(is EDA.COM in AUTOEXEC.BAT, after the packet driver and DHCP?)", wait)
		},
	})
}

// writeWithBackup saves the old file on the PC, writes the new one and reads
// it back to make sure it arrived.
func writeWithBackup(s *Selector, args map[string]any, p string, data []byte) (string, error) {
	a, err := fileAgent(s, args)
	if err != nil {
		return "", err
	}
	saved, err := a.backup(p)
	if err != nil {
		return "", err
	}
	if err := a.WriteFile(p, data); err != nil {
		return "", err
	}
	back, size, err := a.ReadFile(p, len(data)+1)
	if err != nil {
		return "", fmt.Errorf("written, but reading it back failed: %w", err)
	}
	if int(size) != len(data) || !bytes.Equal(back, data) {
		return "", fmt.Errorf("written, but the file on the DOS machine differs (%d bytes instead of %d)", size, len(data))
	}
	msg := fmt.Sprintf("Wrote %s (%d bytes, checked).", p, len(data))
	if saved != "" {
		msg += " The old version is saved on the PC: " + saved
	}
	return msg, nil
}
