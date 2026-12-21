// Easy DOS Agent host - serial ports on Linux (/dev/ttyUSB0, /dev/ttyS0...).
//
// Copyright (C) 2026 Daniel Szentmiklosi. GPLv3, see LICENSE.

//go:build linux

package main

import (
	"fmt"
	"io"
	"os"
	"syscall"
	"unsafe"
)

var linuxBauds = map[int]uint32{
	300: syscall.B300, 600: syscall.B600, 1200: syscall.B1200, 2400: syscall.B2400,
	4800: syscall.B4800, 9600: syscall.B9600, 19200: syscall.B19200, 38400: syscall.B38400,
	57600: syscall.B57600, 115200: syscall.B115200, 230400: syscall.B230400,
}

type linuxSerial struct {
	f *os.File
}

func ioctl(fd uintptr, req uintptr, arg unsafe.Pointer) error {
	if _, _, e := syscall.Syscall(syscall.SYS_IOCTL, fd, req, uintptr(arg)); e != 0 {
		return e
	}
	return nil
}

func openSerial(c SerialConfig) (serialPort, error) {
	speed, ok := linuxBauds[c.Baud]
	if !ok {
		return nil, fmt.Errorf("%d baud is not supported here", c.Baud)
	}
	f, err := os.OpenFile(c.Device, os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		return nil, err
	}
	fd := f.Fd()
	var t syscall.Termios
	if err := ioctl(fd, syscall.TCGETS, unsafe.Pointer(&t)); err != nil {
		f.Close()
		return nil, fmt.Errorf("%s is not a serial port: %v", c.Device, err)
	}
	// raw mode
	t.Iflag &^= syscall.IGNBRK | syscall.BRKINT | syscall.PARMRK | syscall.ISTRIP | syscall.INLCR |
		syscall.IGNCR | syscall.ICRNL | syscall.IXON | syscall.IXOFF
	t.Oflag &^= syscall.OPOST
	t.Lflag &^= syscall.ECHO | syscall.ECHONL | syscall.ICANON | syscall.ISIG | syscall.IEXTEN
	t.Cflag &^= syscall.CSIZE | syscall.PARENB | syscall.PARODD | syscall.CSTOPB | 0x100f | 0x80000000 // CBAUD, CRTSCTS
	t.Cflag |= syscall.CREAD | syscall.CLOCAL | speed
	switch c.DataBits {
	case 7:
		t.Cflag |= syscall.CS7
	default:
		t.Cflag |= syscall.CS8
	}
	switch c.Parity {
	case 'E':
		t.Cflag |= syscall.PARENB
	case 'O':
		t.Cflag |= syscall.PARENB | syscall.PARODD
	}
	if c.StopBits == 2 {
		t.Cflag |= syscall.CSTOPB
	}
	if c.RTSCTS {
		t.Cflag |= 0x80000000
	}
	if c.XonXoff {
		t.Iflag |= syscall.IXON | syscall.IXOFF
	}
	t.Ispeed, t.Ospeed = speed, speed
	t.Cc[syscall.VMIN] = 0
	t.Cc[syscall.VTIME] = 1 // reads return after 100 ms without data
	if err := ioctl(fd, syscall.TCSETS, unsafe.Pointer(&t)); err != nil {
		f.Close()
		return nil, fmt.Errorf("%s: cannot set %d baud: %v", c.Device, c.Baud, err)
	}
	return &linuxSerial{f: f}, nil
}

func (s *linuxSerial) Read(b []byte) (int, error) {
	n, err := s.f.Read(b)
	if err == io.EOF { // no data within VTIME
		return n, nil
	}
	return n, err
}

func (s *linuxSerial) Write(b []byte) (int, error) { return s.f.Write(b) }

func (s *linuxSerial) Break() error {
	const tcsbrk = 0x5409
	_, _, e := syscall.Syscall(syscall.SYS_IOCTL, s.f.Fd(), tcsbrk, 0)
	if e != 0 {
		return e
	}
	return nil
}

func (s *linuxSerial) Close() error { return s.f.Close() }
