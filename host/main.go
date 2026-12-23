// Easy DOS Agent host: lets people and AI agents use a DOS machine that runs
// EDA.COM, from the command line or as an MCP server.
//
// Copyright (C) 2026 Daniel Szentmiklosi
// This program is free software: you can redistribute it and/or modify it
// under the terms of the GNU General Public License version 3 or later.

package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"
)

const hostVersion = "0.4"

const usageText = `Easy DOS Agent host %s - use a DOS machine running EDA.COM

Usage: edahost [options] <command> [arguments]

Commands:
  list                     find the DOS machines on the network
  info                     agent and DOS version
  screen                   print the text screen
  run "command"            run a DOS command at the prompt, print its output
  shot [file.png]          save a picture of a graphics screen
  mouse ACTION [args]      mouse: state, move X Y, move_by DX DY, click [X Y] [right|middle],
                           double_click [X Y], down [button], up, drag X Y
  type "text{ENTER}"       type: text through the BIOS buffer, special keys through the controller
  typekbd "text"           type everything as scan codes through the keyboard controller
  typebios "text"          type through the BIOS keyboard buffer only
  peek SEG:OFF [length]    hex dump of DOS memory
  ls C:\DIR                list a directory
  cat C:\FILE.TXT          show a file
  get C:\FILE local        copy a file from DOS to this PC
  put local C:\FILE        copy a file from this PC to DOS (old one backed up)
  rm C:\FILE               delete a file (backed up first)
  mkdir C:\DIR             create a directory
  reboot                   restart the DOS machine and wait for the agent
  term TARGET              a simple terminal on a serial port or telnet console
                           (COM3:9600, /dev/ttyUSB0:9600:7E1, tcp:host:port); ~. quits
  mcp                      run as an MCP server on stdin/stdout (for AI agents)

Options:
`

func main() {
	os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}

func run(argv []string, stdin io.Reader, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("edahost", flag.ContinueOnError)
	fs.SetOutput(stderr)
	agent := fs.String("agent", "", "DOS machine to use: name or IP address[:port] (default: the only one found)")
	port := fs.Int("port", defaultPort, "UDP port of the agents")
	slip := fs.String("slip", "", "reach a DOS machine over a serial cable with SLIP: COM3:115200 (or pipe:NAME), "+
		"optionally with this PC's and the DOS machine's address: COM3:115200,192.168.99.1/24,192.168.99.2")
	backups := fs.String("backups", "", "folder for copies of changed DOS files (default: %AppData%\\EasyDOSAgent\\backups)")
	fs.Usage = func() {
		fmt.Fprintf(stderr, usageText, hostVersion)
		fs.PrintDefaults()
		fmt.Fprintf(stderr, "\nKeys for \"type\":\n%s\n", KeyHelp)
	}
	if err := fs.Parse(argv); err != nil {
		return 2
	}
	args := fs.Args()
	if len(args) == 0 {
		fs.Usage()
		return 2
	}
	if *backups != "" {
		BackupDir = *backups
	}
	sel := &Selector{Port: *port, Fixed: *agent, Wait: 1500 * time.Millisecond}
	defer sel.Close()
	if *slip != "" {
		parts := strings.Split(*slip, ",")
		for len(parts) < 3 {
			parts = append(parts, "")
		}
		msg, err := openSlipOn(sel, parts[0], parts[1], parts[2], args[0] != "mcp")
		if err != nil {
			fmt.Fprintln(stderr, "edahost: -slip:", err)
			return 1
		}
		if args[0] != "mcp" {
			fmt.Fprintln(stderr, msg)
		}
	}

	if args[0] == "term" {
		if len(args) != 2 {
			fmt.Fprintln(stderr, "usage: edahost term COM3:9600 | /dev/ttyUSB0:9600:7E1 | tcp:host:port")
			return 2
		}
		return runTerm(args[1], stdin, stdout, stderr)
	}
	if args[0] == "mcp" {
		if err := serveMCP(sel, stdin, stdout, stderr); err != nil {
			fmt.Fprintln(stderr, "edahost:", err)
			return 1
		}
		return 0
	}

	toolArgs := map[string]any{}
	var name string
	switch args[0] {
	case "list":
		name = "dos_list_agents"
	case "info":
		name = "dos_info"
	case "screen":
		name = "dos_screen"
	case "type", "typebios", "typekbd":
		if len(args) < 2 {
			fmt.Fprintln(stderr, `usage: edahost type "text{ENTER}"`)
			return 2
		}
		name = "dos_type"
		toolArgs["text"] = strings.Join(args[1:], " ")
		toolArgs["wait_ms"] = 0
		toolArgs["method"] = map[string]string{"type": "auto", "typebios": "bios", "typekbd": "keyboard"}[args[0]]
	case "mouse":
		if len(args) < 2 {
			fmt.Fprintln(stderr, "usage: edahost mouse state | move X Y | move_by DX DY | click [X Y] [right|middle] | drag X Y")
			return 2
		}
		name = "dos_mouse"
		toolArgs["action"] = args[1]
		var nums []float64
		for _, w := range args[2:] {
			if v, err := strconv.Atoi(w); err == nil {
				nums = append(nums, float64(v))
			} else {
				toolArgs["button"] = w
			}
		}
		keys := []string{"x", "y"}
		if args[1] == "move_by" {
			keys = []string{"dx", "dy"}
		}
		for i, v := range nums {
			if i < 2 {
				toolArgs[keys[i]] = v
			}
		}
	case "peek":
		if len(args) < 2 {
			fmt.Fprintln(stderr, "usage: edahost peek SEG:OFF [length]")
			return 2
		}
		name = "dos_peek"
		toolArgs["address"] = args[1]
		if len(args) > 2 {
			toolArgs["length"] = args[2]
		}
	case "reboot":
		name = "dos_reboot"
	case "shot":
		file := "screenshot.png"
		if len(args) > 1 {
			file = args[1]
		}
		if len(args) > 1 && (args[1] == "saved" || args[1] == "-saved") {
			toolArgs["saved"] = true
			args = args[1:]
			file = "screenshot.png"
			if len(args) > 1 {
				file = args[1]
			}
		}
		pic, text, err := findTool("dos_screenshot").Image(sel, toolArgs)
		if err == nil && pic == nil {
			fmt.Fprintln(stdout, text)
			return 0
		}
		if err == nil {
			err = os.WriteFile(file, pic, 0o644)
		}
		if err != nil {
			fmt.Fprintln(stderr, "edahost:", err)
			return 1
		}
		fmt.Fprintf(stdout, "%s\nwritten to %s\n", text, file)
		return 0
	case "run":
		if len(args) < 2 {
			fmt.Fprintln(stderr, `usage: edahost run "dir /w"`)
			return 2
		}
		name = "dos_run"
		toolArgs["command"] = strings.Join(args[1:], " ")
	case "ls", "cat", "rm", "mkdir":
		if len(args) != 2 {
			fmt.Fprintf(stderr, "usage: edahost %s C:\\PATH\n", args[0])
			return 2
		}
		name = map[string]string{"ls": "dos_list_dir", "cat": "dos_read_file", "rm": "dos_delete_file",
			"mkdir": "dos_make_dir"}[args[0]]
		toolArgs["path"] = args[1]
	case "get":
		if len(args) != 3 {
			fmt.Fprintln(stderr, "usage: edahost get C:\\DOS\\FILE localfile")
			return 2
		}
		name = "dos_copy_from_dos"
		toolArgs["path"], toolArgs["local_path"] = args[1], args[2]
	case "put":
		if len(args) != 3 {
			fmt.Fprintln(stderr, "usage: edahost put localfile C:\\DOS\\FILE")
			return 2
		}
		name = "dos_copy_to_dos"
		toolArgs["local_path"], toolArgs["path"] = args[1], args[2]
	default:
		fmt.Fprintf(stderr, "unknown command %q\n", args[0])
		fs.Usage()
		return 2
	}
	out, err := findTool(name).Run(sel, toolArgs)
	if err != nil {
		fmt.Fprintln(stderr, "edahost:", err)
		return 1
	}
	fmt.Fprint(stdout, out)
	if !strings.HasSuffix(out, "\n") {
		fmt.Fprintln(stdout)
	}
	return 0
}
