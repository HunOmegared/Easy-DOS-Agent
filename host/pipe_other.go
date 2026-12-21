// Easy DOS Agent host - named pipes are a Windows thing.
//
// Copyright (C) 2026 Daniel Szentmiklosi. GPLv3, see LICENSE.

//go:build !windows

package main

import (
	"errors"
	"io"
)

func openPipe(name string) (io.ReadWriteCloser, error) {
	return nil, errors.New("pipe: works on Windows; here use a serial port or tcp:host:port")
}
