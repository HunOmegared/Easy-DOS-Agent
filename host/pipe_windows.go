// Easy DOS Agent host - Windows named pipes as consoles (86Box serial ports
// set to "Named Pipe", VirtualBox, Hyper-V...).
//
// The pipe is opened for overlapped I/O: on a plain handle Windows runs one
// call at a time, so a read waiting for the machine to say something would
// hold up every write.
//
// Copyright (C) 2026 Daniel Szentmiklosi. GPLv3, see LICENSE.

//go:build windows

package main

import (
	"errors"
	"fmt"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

var (
	procCancelIoEx          = kernel32.NewProc("CancelIoEx")
	procGetOverlappedResult = kernel32.NewProc("GetOverlappedResult")
	procCreateEventW        = kernel32.NewProc("CreateEventW")
)

const fileFlagOverlapped = 0x40000000

type winPipe struct {
	h      syscall.Handle
	rd, wr syscall.Overlapped
	wmu    sync.Mutex
	closed bool
}

func newEvent() (syscall.Handle, error) {
	r, _, err := procCreateEventW.Call(0, 1, 0, 0) // manual reset, not signalled
	if r == 0 {
		return 0, err
	}
	return syscall.Handle(r), nil
}

func openPipe(name string) (*winPipe, error) {
	p, err := syscall.UTF16PtrFromString(`\\.\pipe\` + name)
	if err != nil {
		return nil, err
	}
	var h syscall.Handle
	for i := 0; ; i++ {
		h, err = syscall.CreateFile(p, syscall.GENERIC_READ|syscall.GENERIC_WRITE, 0, nil,
			syscall.OPEN_EXISTING, fileFlagOverlapped, 0)
		if err == nil {
			break
		}
		if err == syscall.Errno(231) && i < 50 { // ERROR_PIPE_BUSY: wait a little
			time.Sleep(100 * time.Millisecond)
			continue
		}
		return nil, fmt.Errorf(`cannot open \\.\pipe\%s: %v (is the emulator running, with the serial port set to "Named Pipe", server mode?)`, name, err)
	}
	wp := &winPipe{h: h}
	if wp.rd.HEvent, err = newEvent(); err != nil {
		syscall.CloseHandle(h)
		return nil, err
	}
	if wp.wr.HEvent, err = newEvent(); err != nil {
		syscall.CloseHandle(wp.rd.HEvent)
		syscall.CloseHandle(h)
		return nil, err
	}
	return wp, nil
}

// io runs one overlapped read or write and waits for it.
func (p *winPipe) io(write bool, b []byte, ov *syscall.Overlapped) (int, error) {
	var n uint32
	var err error
	if write {
		err = syscall.WriteFile(p.h, b, &n, ov)
	} else {
		err = syscall.ReadFile(p.h, b, &n, ov)
	}
	if err != nil && err != syscall.ERROR_IO_PENDING {
		return 0, err
	}
	r, _, e := procGetOverlappedResult.Call(uintptr(p.h), uintptr(unsafe.Pointer(ov)), uintptr(unsafe.Pointer(&n)), 1)
	if r == 0 {
		if e == syscall.ERROR_OPERATION_ABORTED {
			return 0, errors.New("closed")
		}
		return int(n), e
	}
	return int(n), nil
}

func (p *winPipe) Read(b []byte) (int, error) {
	if len(b) == 0 {
		return 0, nil
	}
	return p.io(false, b, &p.rd)
}

func (p *winPipe) Write(b []byte) (int, error) {
	p.wmu.Lock()
	defer p.wmu.Unlock()
	done := 0
	for done < len(b) {
		n, err := p.io(true, b[done:], &p.wr)
		done += n
		if err != nil {
			return done, err
		}
	}
	return done, nil
}

func (p *winPipe) Close() error {
	if p.closed {
		return nil
	}
	p.closed = true
	procCancelIoEx.Call(uintptr(p.h), 0) // the read waiting in the reader
	err := syscall.CloseHandle(p.h)
	go func() { // after the reader has seen the cancel
		time.Sleep(time.Second)
		syscall.CloseHandle(p.rd.HEvent)
		syscall.CloseHandle(p.wr.HEvent)
	}()
	return err
}
