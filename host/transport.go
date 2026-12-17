// Easy DOS Agent host - one UDP socket for all agents.
//
// The socket is bound to the agent port (6510) when possible, so agents in
// call-home mode (EDA /HOST:..., e.g. behind 86Box SLiRP) can send their
// beacons to it, and replies to requests sent from it come back through NAT.
//
// Copyright (C) 2026 Daniel Szentmiklosi. GPLv3, see LICENSE.

package main

import (
	"math/rand"
	"net"
	"sync"
	"time"
)

type incoming struct {
	from *net.UDPAddr
	r    reply
}

// Transport owns the UDP socket and hands replies to the waiting requests.
type Transport struct {
	conn      *net.UDPConn
	Listening bool // bound to the agent port: beacons can arrive

	mu      sync.Mutex
	seq     uint16
	waiters map[uint16]chan incoming
	beacons map[string]beaconSeen
}

type beaconSeen struct {
	found Found
	at    time.Time
}

// NewTransport binds to the given port, or to any port if it is taken
// (another edahost, e.g. the one Claude Desktop started, already has it).
func NewTransport(port int) (*Transport, error) {
	t := &Transport{waiters: map[uint16]chan incoming{}, beacons: map[string]beaconSeen{},
		seq: uint16(rand.Intn(65536))}
	c, err := net.ListenUDP("udp4", &net.UDPAddr{Port: port})
	if err == nil {
		t.Listening = true
	} else {
		c, err = net.ListenUDP("udp4", nil)
		if err != nil {
			return nil, err
		}
	}
	t.conn = c
	go t.read()
	return t, nil
}

func (t *Transport) Close() { t.conn.Close() }

func (t *Transport) LocalPort() int { return t.conn.LocalAddr().(*net.UDPAddr).Port }

func (t *Transport) send(pkt []byte, to *net.UDPAddr) error {
	_, err := t.conn.WriteToUDP(pkt, to)
	return err
}

// wait reserves a sequence number and a channel for its replies.
func (t *Transport) wait() (uint16, chan incoming) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for {
		t.seq++
		if _, used := t.waiters[t.seq]; !used && t.seq != 0 {
			break
		}
	}
	ch := make(chan incoming, 64)
	t.waiters[t.seq] = ch
	return t.seq, ch
}

func (t *Transport) unwait(seq uint16) {
	t.mu.Lock()
	delete(t.waiters, seq)
	t.mu.Unlock()
}

func (t *Transport) read() {
	buf := make([]byte, 2048)
	for {
		n, from, err := t.conn.ReadFromUDP(buf)
		if err != nil {
			if ne, ok := err.(net.Error); ok && ne.Timeout() {
				continue
			}
			return // closed
		}
		r, err := decodeReply(buf[:n])
		if err != nil {
			continue
		}
		data := append([]byte(nil), r.data...)
		r.data = data
		if r.op == opBeacon {
			if h, err := parseHello(r.data); err == nil {
				t.mu.Lock()
				t.beacons[from.String()] = beaconSeen{Found{Addr: from, Hello: h}, time.Now()}
				t.mu.Unlock()
			}
			continue
		}
		t.mu.Lock()
		ch := t.waiters[r.seq]
		t.mu.Unlock()
		if ch != nil {
			select {
			case ch <- incoming{from, r}:
			default:
			}
		}
	}
}

// recentBeacons lists the agents that called home within the last few seconds.
func (t *Transport) recentBeacons(maxAge time.Duration) []Found {
	t.mu.Lock()
	defer t.mu.Unlock()
	var out []Found
	for k, b := range t.beacons {
		if time.Since(b.at) > maxAge {
			delete(t.beacons, k)
			continue
		}
		out = append(out, b.found)
	}
	return out
}
