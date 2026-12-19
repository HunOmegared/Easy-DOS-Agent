// Easy DOS Agent host - files on the DOS machine.
//
// Copyright (C) 2026 Daniel Szentmiklosi. GPLv3, see LICENSE.

package main

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

const (
	opList   = 7
	opRead   = 8
	opWrite  = 9
	opDelete = 10
	opMkdir  = 11
	opReboot = 12

	flagFiles = 4 // HELLO flag: file operations available

	fileChunk = 1400
)

// DOSError is an error code returned by DOS (INT 21h).
type DOSError byte

var dosErrorText = map[DOSError]string{
	2: "file not found", 3: "path not found", 4: "too many open files", 5: "access denied",
	6: "invalid handle", 8: "not enough memory", 15: "invalid drive", 16: "cannot remove the current directory",
	18: "no more files", 19: "disk is write protected", 21: "drive not ready", 23: "data error (CRC)",
	25: "seek error", 26: "unknown media type", 27: "sector not found", 29: "write fault", 30: "read fault",
	31: "general failure", 32: "sharing violation", 33: "lock violation", 80: "file exists",
	82: "cannot make directory entry", 83: "fail on INT 24h (disk error)",
}

func (e DOSError) Error() string {
	if t, ok := dosErrorText[e]; ok {
		return fmt.Sprintf("DOS error %d: %s", byte(e), t)
	}
	return fmt.Sprintf("DOS error %d", byte(e))
}

var (
	errDOSBusy = errors.New("DOS stayed busy for 5 seconds (a program is in the middle of a DOS call); try again")
	errOldDOS  = errors.New("file operations need DOS 3.10 or newer")
)

var dosPathRE = regexp.MustCompile(`^[A-Za-z]:\\[\x21-\x7E\\ ]*$`)

// checkDOSPath accepts absolute DOS paths like C:\DOS\CONFIG.SYS.
func checkDOSPath(p string) (string, error) {
	p = strings.ReplaceAll(strings.TrimSpace(p), "/", `\`)
	for strings.Contains(p, `\\`) { // C:\\DOS\\X from JSON or a shell: one backslash
		p = strings.ReplaceAll(p, `\\`, `\`)
	}
	if !dosPathRE.MatchString(p) {
		return "", fmt.Errorf("%q is not a full DOS path; use the form C:\\DIR\\FILE.EXT", p)
	}
	if len(p) >= 127 {
		return "", errors.New("the DOS path is too long")
	}
	return strings.ToUpper(p), nil
}

// fileCall is a call with more patience: the agent may wait up to 5 s for DOS.
func (a *Agent) fileCall(op byte, args []byte) (reply, error) {
	old := a.Retries
	a.Retries = 16
	defer func() { a.Retries = old }()
	return a.call(op, args)
}

// DirEntry is one file or directory.
type DirEntry struct {
	Name string
	Attr byte
	Size uint32
	Time uint16
	Date uint16
}

func (e DirEntry) IsDir() bool { return e.Attr&0x10 != 0 }

func (e DirEntry) Stamp() string {
	return fmt.Sprintf("%04d-%02d-%02d %02d:%02d", 1980+int(e.Date>>9), (e.Date>>5)&15, e.Date&31,
		e.Time>>11, (e.Time>>5)&63)
}

// List returns the entries matching a pattern like C:\DOS\*.*.
func (a *Agent) List(pattern string, withDirs bool) ([]DirEntry, error) {
	var attr byte = 0x06 // hidden and system too
	if withDirs {
		attr |= 0x10
	}
	var out []DirEntry
	for {
		args := binary.LittleEndian.AppendUint16(nil, uint16(len(out)))
		args = append(append(append(args, attr), pattern...), 0)
		r, err := a.fileCall(opList, args)
		if err != nil {
			return nil, err
		}
		d := r.data
		if len(d) < 2 || len(d) < 2+int(d[0])*22 {
			return nil, errors.New("short LIST reply")
		}
		for i := 0; i < int(d[0]); i++ {
			e := d[2+i*22 : 2+(i+1)*22]
			name := string(bytes.SplitN(e[9:], []byte{0}, 2)[0])
			if name == "." || name == ".." {
				continue
			}
			out = append(out, DirEntry{Name: name, Attr: e[0], Time: binary.LittleEndian.Uint16(e[1:]),
				Date: binary.LittleEndian.Uint16(e[3:]), Size: binary.LittleEndian.Uint32(e[5:])})
		}
		if d[1] == 0 || d[0] == 0 {
			return out, nil
		}
		if len(out) > 4000 {
			return out, errors.New("more than 4000 entries, list cut")
		}
	}
}

// ReadFile reads a whole file (up to max bytes).
func (a *Agent) ReadFile(path string, max int) ([]byte, uint32, error) {
	var out []byte
	for {
		args := binary.LittleEndian.AppendUint32(nil, uint32(len(out)))
		args = binary.LittleEndian.AppendUint16(args, fileChunk)
		args = append(append(args, path...), 0)
		r, err := a.fileCall(opRead, args)
		if err != nil {
			return nil, 0, err
		}
		if len(r.data) < 10 {
			return nil, 0, errors.New("short READ reply")
		}
		size := binary.LittleEndian.Uint32(r.data[4:])
		n := int(binary.LittleEndian.Uint16(r.data[8:]))
		if len(r.data) < 10+n {
			return nil, 0, errors.New("short READ data")
		}
		out = append(out, r.data[10:10+n]...)
		if n == 0 || uint32(len(out)) >= size {
			return out, size, nil
		}
		if len(out) >= max {
			return out[:max], size, nil
		}
	}
}

// WriteFile creates (or replaces) a file with the given content.
func (a *Agent) WriteFile(path string, data []byte) error {
	off := 0
	for first := true; first || off < len(data); first = false {
		n := len(data) - off
		if n > fileChunk {
			n = fileChunk
		}
		var flags byte
		if first {
			flags = 1
		}
		args := binary.LittleEndian.AppendUint32(nil, uint32(off))
		args = append(args, flags)
		args = binary.LittleEndian.AppendUint16(args, uint16(n))
		args = append(append(append(args, data[off:off+n]...), path...), 0)
		r, err := a.fileCall(opWrite, args)
		if err != nil {
			return err
		}
		if len(r.data) < 2 || int(binary.LittleEndian.Uint16(r.data)) != n {
			return errors.New("the disk is full or the write was cut short")
		}
		off += n
	}
	return nil
}

func (a *Agent) Delete(path string) error {
	_, err := a.fileCall(opDelete, append([]byte(path), 0))
	return err
}

func (a *Agent) Mkdir(path string) error {
	_, err := a.fileCall(opMkdir, append([]byte(path), 0))
	return err
}

// --- text <-> DOS (code page 437, CR LF) -------------------------------------

// toDOSText converts UTF-8 text to the DOS code page with CR LF line ends.
func toDOSText(s string, cp *CodePage) ([]byte, error) {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	var out []byte
	for _, r := range s {
		switch {
		case r == '\n':
			out = append(out, '\r', '\n')
		case r == '\t' || (r >= 0x20 && r < 0x7F):
			out = append(out, byte(r))
		default:
			b, ok := cp.Byte(r)
			if !ok {
				return nil, fmt.Errorf("character %q does not exist in the DOS machine's code page (%d)", r, cp.Number)
			}
			out = append(out, b)
		}
	}
	return out, nil
}

// fromDOSText gives the text of a DOS file, or ok=false if it looks binary.
func fromDOSText(b []byte, cp *CodePage) (string, bool) {
	b = bytes.TrimRight(b, "\x1a") // DOS end-of-file marker
	ctrl := 0
	for _, c := range b {
		if c == 0 {
			return "", false
		}
		if c < 0x20 && c != '\r' && c != '\n' && c != '\t' && c != 0x1b && c != 0x0c {
			ctrl++
		}
	}
	if len(b) > 0 && ctrl*20 > len(b) {
		return "", false
	}
	var sb strings.Builder
	for i := 0; i < len(b); i++ {
		c := b[i]
		switch {
		case c == '\r' && i+1 < len(b) && b[i+1] == '\n':
		case c == '\r' || c == '\n' || c == '\t':
			sb.WriteByte(c)
		default:
			sb.WriteRune(cp.Rune(c))
		}
	}
	return sb.String(), true
}

// --- backups on the PC -------------------------------------------------------

// BackupDir is where copies of changed DOS files are kept (set by -backups).
var BackupDir = ""

func backupRoot() string {
	if BackupDir != "" {
		return BackupDir
	}
	if d, err := os.UserConfigDir(); err == nil {
		return filepath.Join(d, "EasyDOSAgent", "backups")
	}
	return "eda-backups"
}

// backup saves the current content of a DOS file on the PC before it is
// changed or deleted. It returns "" when the file does not exist yet.
func (a *Agent) backup(path string) (string, error) {
	data, size, err := a.ReadFile(path, 16<<20)
	if err != nil {
		var de DOSError
		if errors.As(err, &de) && (de == 2 || de == 3) {
			return "", nil
		}
		return "", fmt.Errorf("could not back up %s first: %w", path, err)
	}
	if uint32(len(data)) != size {
		return "", fmt.Errorf("could not back up %s first: read %d of %d bytes", path, len(data), size)
	}
	name := a.name
	if h, err := a.Hello(); err == nil && h.Name != "" {
		name, a.name = h.Name, h.Name // the machine may have been renamed since we first asked
	}
	if name == "" {
		name = a.Addr.IP.String()
	}
	dir := filepath.Join(backupRoot(), sanitize(name), time.Now().Format("2006-01-02_150405"))
	local := filepath.Join(dir, strings.ReplaceAll(strings.Replace(path, ":", "_", 1), `\`, string(filepath.Separator)))
	if err := os.MkdirAll(filepath.Dir(local), 0o755); err != nil {
		return "", err
	}
	if err := os.WriteFile(local, data, 0o644); err != nil {
		return "", err
	}
	return local, nil
}

func sanitize(s string) string {
	return strings.Map(func(r rune) rune {
		if r < 0x20 || strings.ContainsRune(`<>:"/\|?*`, r) {
			return '_'
		}
		return r
	}, s)
}
