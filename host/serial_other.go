// Easy DOS Agent host - no serial ports on other systems (yet).
//
// Copyright (C) 2026 Daniel Szentmiklosi. GPLv3, see LICENSE.

//go:build !windows && !linux

package main

import "errors"

func openSerial(c SerialConfig) (serialPort, error) {
	return nil, errors.New("serial ports are only supported on Windows and Linux; use tcp:host:port")
}
