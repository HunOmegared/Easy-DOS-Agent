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

// Discover sends a HELLO to the given addresses (broadcast if nil) and
// collects every agent that answers within the wait time.
func Discover(port int, targets []*net.UDPAddr, wait time.Duration) ([]Found, error) {
	if targets == nil {
		targets = broadcastAddrs(port)
	}
	c, err := net.ListenUDP("udp4", nil)
	if err != nil {
		return nil, err
	}
	defer c.Close()
	pkt := encodeRequest(opHello, 0xD15C, nil)
	seen := map[string]Found{}
	buf := make([]byte, 2048)
	end := time.Now().Add(wait)
	for round := 0; time.Now().Before(end); round++ {
		if round < 3 { // three rounds against packet loss
			for _, t := range targets {
				c.WriteToUDP(pkt, t)
			}
		}
		c.SetReadDeadline(minTime(end, time.Now().Add(wait/3)))
		for {
			n, from, err := c.ReadFromUDP(buf)
			if err != nil {
				break
			}
			r, err := decodeReply(buf[:n])
			if err != nil || r.op != opHello || r.status != 0 {
				continue
			}
			h, err := parseHello(r.data)
			if err != nil {
				continue
			}
			seen[from.IP.String()] = Found{Addr: &net.UDPAddr{IP: from.IP, Port: from.Port}, Hello: h}
		}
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
	Port    int
	Fixed   string         // "-agent" option: address[:port] or name
	Targets []*net.UDPAddr // discovery targets, nil = broadcast
	Wait    time.Duration

	cache map[string]*Agent
}

func (s *Selector) Close() {
	for _, a := range s.cache {
		a.Close()
	}
}

// Get returns the agent called want ("" = the default one).
func (s *Selector) Get(want string) (*Agent, error) {
	if want == "" {
		want = s.Fixed
	}
	if s.cache == nil {
		s.cache = map[string]*Agent{}
	}
	key := strings.ToUpper(want)
	if a, ok := s.cache[key]; ok {
		return a, nil
	}
	if addr := parseAddr(want, s.Port); addr != nil {
		a := NewAgent(addr)
		s.cache[key] = a
		return a, nil
	}
	found, err := Discover(s.Port, s.Targets, s.Wait)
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
		a := NewAgent(pick[0].Addr)
		s.cache[key] = a
		return a, nil
	case len(found) == 0:
		return nil, errors.New("no DOS agent answered on the network; is EDA.COM loaded and the network cable in?")
	case want == "":
		return nil, fmt.Errorf("%d agents found (%s); say which one", len(found), names(found))
	default:
		return nil, fmt.Errorf("no agent called %q; found: %s", want, names(found))
	}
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
