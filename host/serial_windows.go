// Easy DOS Agent host - serial ports on Windows (COM1, COM3, \\.\COM12...),
// with the Win32 calls directly, so the host needs nothing besides Go.
//
// Copyright (C) 2026 Daniel Szentmiklosi. GPLv3, see LICENSE.

//go:build windows

package main

import (
	"fmt"
	"strings"
	"syscall"
	"unsafe"
)

var (
	kernel32            = syscall.NewLazyDLL("kernel32.dll")
	procGetCommState    = kernel32.NewProc("GetCommState")
	procSetCommState    = kernel32.NewProc("SetCommState")
	procSetCommTimeouts = kernel32.NewProc("SetCommTimeouts")
	procSetCommBreak    = kernel32.NewProc("SetCommBreak")
	procClearCommBreak  = kernel32.NewProc("ClearCommBreak")
	procPurgeComm       = kernel32.NewProc("PurgeComm")
)

// dcb is the Win32 DCB structure.
type dcb struct {
	DCBlength  uint32
	BaudRate   uint32
	Flags      uint32
	wReserved  uint16
	XonLim     uint16
	XoffLim    uint16
	ByteSize   byte
	Parity     byte
	StopBits   byte
	XonChar    byte
	XoffChar   byte
	ErrorChar  byte
	EofChar    byte
	EvtChar    byte
	wReserved1 uint16
}

type commTimeouts struct {
	ReadIntervalTimeout         uint32
	ReadTotalTimeoutMultiplier  uint32
	ReadTotalTimeoutConstant    uint32
	WriteTotalTimeoutMultiplier uint32
	WriteTotalTimeoutConstant   uint32
}

type winSerial struct {
	h syscall.Handle
}

func openSerial(c SerialConfig) (serialPort, error) {
	name := c.Device
	if !strings.HasPrefix(name, `\\.\`) {
		name = `\\.\` + name // needed for COM10 and up, harmless below
	}
	p, err := syscall.UTF16PtrFromString(name)
	if err != nil {
		return nil, err
	}
	h, err := syscall.CreateFile(p, syscall.GENERIC_READ|syscall.GENERIC_WRITE, 0, nil,
		syscall.OPEN_EXISTING, 0, 0)
	if err != nil {
		return nil, fmt.Errorf("cannot open %s: %v", c.Device, err)
	}
	var d dcb
	d.DCBlength = uint32(unsafe.Sizeof(d))
	if r, _, err := procGetCommState.Call(uintptr(h), uintptr(unsafe.Pointer(&d))); r == 0 {
		syscall.CloseHandle(h)
		return nil, fmt.Errorf("%s: GetCommState: %v", c.Device, err)
	}
	d.BaudRate = uint32(c.Baud)
	d.ByteSize = byte(c.DataBits)
	switch c.Parity {
	case 'E':
		d.Parity = 2
	case 'O':
		d.Parity = 1
	case 'M':
		d.Parity = 3
	case 'S':
		d.Parity = 4
	default:
		d.Parity = 0
	}
	if c.StopBits == 2 {
		d.StopBits = 2
	} else {
		d.StopBits = 0
	}
	// fBinary, DTR and RTS on; no flow control unless asked for
	d.Flags = 0x0001 | 0x0010 | 0x1000
	if c.Parity != 'N' {
		d.Flags |= 0x0002 // fParity
	}
	if c.RTSCTS {
		d.Flags = 0x0001 | 0x0004 | 0x0010 | 0x2000 // fOutxCtsFlow, RTS handshake
	}
	if c.XonXoff {
		d.Flags |= 0x0100 | 0x0200 // fOutX, fInX
		d.XonChar, d.XoffChar = 0x11, 0x13
		d.XonLim, d.XoffLim = 512, 512
	}
	if r, _, err := procSetCommState.Call(uintptr(h), uintptr(unsafe.Pointer(&d))); r == 0 {
		syscall.CloseHandle(h)
		return nil, fmt.Errorf("%s: cannot set %d baud %d%c%d: %v", c.Device, c.Baud, c.DataBits, c.Parity, c.StopBits, err)
	}
	// reads return after 100 ms without data, so the reader can be stopped
	t := commTimeouts{ReadIntervalTimeout: 0xFFFFFFFF, ReadTotalTimeoutMultiplier: 0xFFFFFFFF,
		ReadTotalTimeoutConstant: 100, WriteTotalTimeoutConstant: 5000}
	if r, _, err := procSetCommTimeouts.Call(uintptr(h), uintptr(unsafe.Pointer(&t))); r == 0 {
		syscall.CloseHandle(h)
		return nil, fmt.Errorf("%s: SetCommTimeouts: %v", c.Device, err)
	}
	procPurgeComm.Call(uintptr(h), 0x0004|0x0008) // clear what was waiting
	return &winSerial{h: h}, nil
}

func (s *winSerial) Read(b []byte) (int, error) {
	var n uint32
	err := syscall.ReadFile(s.h, b, &n, nil)
	return int(n), err
}

func (s *winSerial) Write(b []byte) (int, error) {
	var n uint32
	err := syscall.WriteFile(s.h, b, &n, nil)
	return int(n), err
}

func (s *winSerial) Break() error {
	procSetCommBreak.Call(uintptr(s.h))
	sleepMs(300)
	procClearCommBreak.Call(uintptr(s.h))
	return nil
}

func (s *winSerial) Close() error { return syscall.CloseHandle(s.h) }
