// Easy DOS Agent host - finding agents on the local network.
//
// Copyright (C) 2026 Daniel Szentmiklosi. GPLv3, see LICENSE.

package main

import (
	"errors"
	"fmt"
	"net"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Found is one agent that answered the broadcast HELLO.
type Found struct {
	Addr  *net.UDPAddr
	Hello Hello
}

// broadcastAddrs lists 255.255.255.255 and the broadcast address of every
// IPv4 network the PC is on (Windows sends the global broadcast out of one
// card only).
func broadcastAddrs(port int) []*net.UDPAddr {
	out := []*net.UDPAddr{{IP: net.IPv4bcast, Port: port}}
	ifs, _ := net.Interfaces()
	for _, ifc := range ifs {
		if ifc.Flags&net.FlagUp == 0 || ifc.Flags&net.FlagBroadcast == 0 {
			continue
		}
		addrs, _ := ifc.Addrs()
		for _, a := range addrs {
			n, ok := a.(*net.IPNet)
			if !ok || n.IP.To4() == nil {
				continue
			}
			ip := n.IP.To4()
			mask := net.IP(n.Mask).To4()
			if mask == nil {
				continue
			}
			b := make(net.IP, 4)
			for i := range b {
				b[i] = ip[i] | ^mask[i]
			}
			out = append(out, &net.UDPAddr{IP: b, Port: port})
		}
	}
	return out
}

// Discover sends a HELLO to the given addresses (broadcast if nil), collects
// every agent that answers within the wait time, and adds the agents that
// called home (beacons) during that time.
func (t *Transport) Discover(port int, targets []*net.UDPAddr, wait time.Duration) ([]Found, error) {
	if targets == nil {
		targets = broadcastAddrs(port)
	}
	seq, ch := t.wait()
	defer t.unwait(seq)
	pkt := encodeRequest(opHello, seq, nil)
	seen := map[string]Found{}
	end := time.Now().Add(wait)
	for round := 0; round < 3; round++ { // three rounds against packet loss
		for _, tg := range targets {
			t.send(pkt, tg)
		}
		stop := minTime(end, time.Now().Add(wait/3))
	collect:
		for {
			select {
			case in := <-ch:
				if in.r.op != opHello || in.r.status != 0 {
					continue
				}
				if h, err := parseHello(in.r.data); err == nil {
					seen[in.from.String()] = Found{Addr: in.from, Hello: h}
				}
			case <-time.After(time.Until(stop)):
				break collect
			}
		}
	}
	for _, f := range t.recentBeacons(5 * time.Second) {
		seen[f.Addr.String()] = f // same key as a broadcast answer: no duplicates
	}
	list := make([]Found, 0, len(seen))
	for _, f := range seen {
		list = append(list, f)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].Hello.Name < list[j].Hello.Name })
	return list, nil
}

func minTime(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

// Selector finds the agent to talk to: a fixed address, a name, or the only
// agent on the network.
type Selector struct {
	Port       int
	ListenPort int            // 0 = Port
	Fixed      string         // "-agent" option: address[:port] or name
	Targets    []*net.UDPAddr // discovery targets, nil = broadcast
	Wait       time.Duration

	tr    *Transport
	cache map[string]*Agent
}

func (s *Selector) Close() {
	if s.tr != nil {
		s.tr.Close()
	}
}

func (s *Selector) transport() (*Transport, error) {
	if s.tr == nil {
		lp := s.ListenPort
		if lp == 0 {
			lp = s.Port
		}
		if lp < 0 {
			lp = 0 // any port (tests)
		}
		t, err := NewTransport(lp)
		if err != nil {
			return nil, err
		}
		s.tr = t
	}
	return s.tr, nil
}

func (s *Selector) newAgent(addr *net.UDPAddr) *Agent {
	if s.tr != nil && s.tr.slipFor(addr.IP) != nil {
		// a serial line is slow: a full reply takes over a second at 9600 baud
		return &Agent{Addr: addr, Timeout: 3 * time.Second, Retries: 3, tr: s.tr}
	}
	return &Agent{Addr: addr, Timeout: 400 * time.Millisecond, Retries: 5, tr: s.tr}
}

// Discover lists the agents on the network.
func (s *Selector) Discover() ([]Found, error) {
	t, err := s.transport()
	if err != nil {
		return nil, err
	}
	return t.Discover(s.Port, s.Targets, s.Wait)
}

// Get returns the agent called want ("" = the default one).
func (s *Selector) Get(want string) (*Agent, error) {
	if want == "" {
		want = s.Fixed
	}
	if _, err := s.transport(); err != nil {
		return nil, err
	}
	if s.cache == nil {
		s.cache = map[string]*Agent{}
	}
	key := strings.ToUpper(want)
	if a, ok := s.cache[key]; ok {
		return a, nil
	}
	if addr := parseAddr(want, s.Port); addr != nil {
		a := s.newAgent(addr)
		s.cache[key] = a
		return a, nil
	}
	found, err := s.Discover()
	if err != nil {
		return nil, err
	}
	var pick []Found
	for _, f := range found {
		if want == "" || strings.EqualFold(f.Hello.Name, want) {
			pick = append(pick, f)
		}
	}
	switch {
	case len(pick) == 1:
		a := s.newAgent(pick[0].Addr)
		a.name = pick[0].Hello.Name // lets it follow a new address after a restart
		s.cache[key] = a
		return a, nil
	case len(found) == 0:
		return nil, errors.New(s.nobodyText())
	case want == "":
		return nil, fmt.Errorf("%d agents found (%s); say which one", len(found), names(found))
	default:
		return nil, fmt.Errorf("no agent called %q; found: %s", want, names(found))
	}
}

func (s *Selector) nobodyText() string {
	t := "no DOS agent answered on the network; is EDA.COM loaded and the network cable in?"
	if s.tr != nil && !s.tr.Listening {
		t += fmt.Sprintf(" (UDP port %d is used by another edahost, e.g. the one your AI app started, "+
			"so agents in call-home mode cannot be seen from here)", s.Port)
	}
	return t
}

func names(f []Found) string {
	var n []string
	for _, x := range f {
		n = append(n, x.Hello.Name+" ("+x.Addr.IP.String()+")")
	}
	return strings.Join(n, ", ")
}

// parseAddr accepts "1.2.3.4" or "1.2.3.4:port"; anything else is a name.
func parseAddr(s string, port int) *net.UDPAddr {
	host, p := s, port
	if h, ps, err := net.SplitHostPort(s); err == nil {
		n, err := strconv.Atoi(ps)
		if err != nil {
			return nil
		}
		host, p = h, n
	}
	ip := net.ParseIP(host)
	if ip == nil || ip.To4() == nil {
		return nil
	}
	return &net.UDPAddr{IP: ip.To4(), Port: p}
}
