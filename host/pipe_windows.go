// Easy DOS Agent host - Windows named pipes as consoles (86Box serial ports
// set to "Named Pipe", VirtualBox, Hyper-V...).
//
// Copyright (C) 2026 Daniel Szentmiklosi. GPLv3, see LICENSE.

//go:build windows

package main

import (
	"fmt"
	"syscall"
	"time"
)

var procCancelIoEx = kernel32.NewProc("CancelIoEx")

type winPipe struct {
	h syscall.Handle
}

func openPipe(name string) (*winPipe, error) {
	p, err := syscall.UTF16PtrFromString(`\\.\pipe\` + name)
	if err != nil {
		return nil, err
	}
	var h syscall.Handle
	for i := 0; ; i++ {
		h, err = syscall.CreateFile(p, syscall.GENERIC_READ|syscall.GENERIC_WRITE, 0, nil, syscall.OPEN_EXISTING, 0, 0)
		if err == nil {
			break
		}
		if err == syscall.Errno(231) && i < 50 { // ERROR_PIPE_BUSY: wait a little
			time.Sleep(100 * time.Millisecond)
			continue
		}
		return nil, fmt.Errorf(`cannot open \\.\pipe\%s: %v (is the emulator running, with the serial port set to "Named Pipe", server mode?)`, name, err)
	}
	return &winPipe{h: h}, nil
}

func (p *winPipe) Read(b []byte) (int, error) {
	var n uint32
	err := syscall.ReadFile(p.h, b, &n, nil)
	return int(n), err
}

func (p *winPipe) Write(b []byte) (int, error) {
	var n uint32
	err := syscall.WriteFile(p.h, b, &n, nil)
	return int(n), err
}

func (p *winPipe) Close() error {
	procCancelIoEx.Call(uintptr(p.h), 0) // a read waiting in the reader
	return syscall.CloseHandle(p.h)
}
