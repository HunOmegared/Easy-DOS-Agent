// Easy DOS Agent host - SLIP links: the agent on a DOS machine without a
// network card, over a serial cable. The DOS machine runs the EtherSLIP packet
// driver (ETHERSL.COM), which looks like an Ethernet card to EDA.COM and mTCP
// but sends IP packets over the serial port; the host speaks SLIP (RFC 1055)
// on its end of the cable and passes the agent's UDP packets on to the
// Transport, so every tool works as over the network.
//
// Copyright (C) 2026 Daniel Szentmiklosi. GPLv3, see LICENSE.

package main

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"time"
)

const (
	slipEnd    = 0xC0
	slipEsc    = 0xDB
	slipEscEnd = 0xDC
	slipEscEsc = 0xDD
)

// SlipLink is one serial line with SLIP on it.
type SlipLink struct {
	Target string
	HostIP net.IP     // this PC's address on the link
	Net    *net.IPNet // the link's subnet: agents in it are reached through the link

	conn   io.ReadWriteCloser
	wmu    sync.Mutex
	mu     sync.Mutex
	peers  map[string]bool // agent addresses seen on the link
	closed bool
	err    error
	id     uint16
	rx, tx int
}

func slipEncode(pkt []byte) []byte {
	out := make([]byte, 0, len(pkt)+8)
	out = append(out, slipEnd)
	for _, b := range pkt {
		switch b {
		case slipEnd:
			out = append(out, slipEsc, slipEscEnd)
		case slipEsc:
			out = append(out, slipEsc, slipEscEsc)
		default:
			out = append(out, b)
		}
	}
	return append(out, slipEnd)
}

// slipDecoder collects bytes into frames.
type slipDecoder struct {
	buf []byte
	esc bool
}

func (d *slipDecoder) feed(in []byte, frame func([]byte)) {
	for _, b := range in {
		if d.esc {
			d.esc = false
			switch b {
			case slipEscEnd:
				d.buf = append(d.buf, slipEnd)
			case slipEscEsc:
				d.buf = append(d.buf, slipEsc)
			default:
				d.buf = append(d.buf, b) // protocol error: keep the byte
			}
			continue
		}
		switch b {
		case slipEnd:
			if len(d.buf) > 0 {
				frame(d.buf)
				d.buf = nil
			}
		case slipEsc:
			d.esc = true
		default:
			if len(d.buf) < 4096 {
				d.buf = append(d.buf, b)
			}
		}
	}
}

func ipChecksum(h []byte) uint16 {
	var sum uint32
	for i := 0; i+1 < len(h); i += 2 {
		sum += uint32(h[i])<<8 | uint32(h[i+1])
	}
	if len(h)%2 == 1 {
		sum += uint32(h[len(h)-1]) << 8
	}
	for sum>>16 != 0 {
		sum = sum&0xFFFF + sum>>16
	}
	return ^uint16(sum)
}

// udpPacket builds an IPv4 packet with a UDP datagram (with checksum).
func udpPacket(id uint16, src, dst net.IP, sport, dport int, payload []byte) []byte {
	ulen := 8 + len(payload)
	p := make([]byte, 20+ulen)
	p[0], p[8], p[9] = 0x45, 64, 17
	binary.BigEndian.PutUint16(p[2:], uint16(len(p)))
	binary.BigEndian.PutUint16(p[4:], id)
	copy(p[12:16], src.To4())
	copy(p[16:20], dst.To4())
	binary.BigEndian.PutUint16(p[10:], ipChecksum(p[:20]))
	u := p[20:]
	binary.BigEndian.PutUint16(u[0:], uint16(sport))
	binary.BigEndian.PutUint16(u[2:], uint16(dport))
	binary.BigEndian.PutUint16(u[4:], uint16(ulen))
	copy(u[8:], payload)
	pseudo := make([]byte, 12+ulen)
	copy(pseudo[0:4], src.To4())
	copy(pseudo[4:8], dst.To4())
	pseudo[9] = 17
	binary.BigEndian.PutUint16(pseudo[10:], uint16(ulen))
	copy(pseudo[12:], u)
	cs := ipChecksum(pseudo)
	if cs == 0 {
		cs = 0xFFFF
	}
	binary.BigEndian.PutUint16(u[6:], cs)
	return p
}

// parseUDP takes an IPv4 packet apart: source, destination port, payload.
func parseUDP(p []byte) (src *net.UDPAddr, dport int, payload []byte, ok bool) {
	if len(p) < 28 || p[0]>>4 != 4 || p[9] != 17 {
		return nil, 0, nil, false
	}
	ihl := int(p[0]&15) * 4
	total := int(binary.BigEndian.Uint16(p[2:]))
	if ihl < 20 || total > len(p) || total < ihl+8 || binary.BigEndian.Uint16(p[6:])&0x3FFF != 0 { // no fragments
		return nil, 0, nil, false
	}
	u := p[ihl:total]
	ulen := int(binary.BigEndian.Uint16(u[4:]))
	if ulen < 8 || ulen > len(u) {
		return nil, 0, nil, false
	}
	ip := net.IPv4(p[12], p[13], p[14], p[15])
	return &net.UDPAddr{IP: ip, Port: int(binary.BigEndian.Uint16(u[0:]))},
		int(binary.BigEndian.Uint16(u[2:])), u[8:ulen], true
}

// OpenSlip opens a serial port (or a named pipe / telnet port of an emulator)
// for SLIP. hostCIDR is this PC's address on the link with its prefix, e.g.
// 192.168.99.1/24; the DOS machine gets another address in that network.
func OpenSlip(target, hostCIDR string) (*SlipLink, error) {
	ip, ipn, err := net.ParseCIDR(hostCIDR)
	if err != nil || ip.To4() == nil {
		return nil, fmt.Errorf("%q: give this PC's address on the link like 192.168.99.1/24", hostCIDR)
	}
	sc, addr, err := parseTarget(target)
	if err != nil {
		return nil, err
	}
	l := &SlipLink{Target: target, HostIP: ip.To4(), Net: ipn, peers: map[string]bool{}}
	switch {
	case sc != nil:
		p, err := openSerial(*sc)
		if err != nil {
			return nil, err
		}
		l.conn = p
	case strings.HasPrefix(addr, "pipe:"):
		p, err := openPipe(addr[5:])
		if err != nil {
			return nil, err
		}
		l.conn = p
	default:
		c, err := net.DialTimeout("tcp", addr, 5*time.Second)
		if err != nil {
			return nil, fmt.Errorf("cannot connect to %s: %v", addr, err)
		}
		l.conn = c
	}
	return l, nil
}

// reaches reports whether an address is on this link (or a broadcast).
func (l *SlipLink) reaches(ip net.IP) bool {
	ip4 := ip.To4()
	if ip4 == nil {
		return false
	}
	if ip4.Equal(net.IPv4bcast) || l.Net.Contains(ip4) {
		return true
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.peers[ip4.String()]
}

func (l *SlipLink) send(payload []byte, sport int, to *net.UDPAddr) error {
	l.mu.Lock()
	if l.closed {
		err := l.err
		l.mu.Unlock()
		if err == nil {
			err = errors.New("the SLIP link is closed")
		}
		return err
	}
	l.id++
	id := l.id
	l.tx++
	l.mu.Unlock()
	dst := to.IP.To4()
	if dst.Equal(net.IPv4bcast) {
		// a broadcast stays on the link: the subnet's broadcast address
		dst = make(net.IP, 4)
		for i := range dst {
			dst[i] = l.HostIP[i] | ^l.Net.Mask[i]
		}
	}
	frame := slipEncode(udpPacket(id, l.HostIP, dst, sport, to.Port, payload))
	l.wmu.Lock()
	defer l.wmu.Unlock()
	_, err := l.conn.Write(frame)
	return err
}

// run reads frames and gives UDP payloads sent to port to deliver.
func (l *SlipLink) run(port int, deliver func(from *net.UDPAddr, payload []byte)) {
	var dec slipDecoder
	buf := make([]byte, 4096)
	for {
		n, err := l.conn.Read(buf)
		if n > 0 {
			dec.feed(buf[:n], func(f []byte) {
				src, dport, payload, ok := parseUDP(f)
				if !ok || dport != port {
					return
				}
				l.mu.Lock()
				l.rx++
				l.peers[src.IP.String()] = true
				l.mu.Unlock()
				deliver(src, append([]byte(nil), payload...))
			})
		}
		if err != nil {
			l.mu.Lock()
			if !l.closed {
				l.closed, l.err = true, err
			}
			l.mu.Unlock()
			return
		}
	}
}

func (l *SlipLink) Close() {
	l.mu.Lock()
	already := l.closed
	l.closed = true
	l.mu.Unlock()
	if !already {
		go l.conn.Close()
	}
}

func (l *SlipLink) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	state := "open"
	if l.closed {
		state = "closed"
		if l.err != nil {
			state += ": " + l.err.Error()
		}
	}
	return fmt.Sprintf("SLIP on %s, this PC %s/%d (%s; %d packets in, %d out)", l.Target, l.HostIP,
		maskBits(l.Net.Mask), state, l.rx, l.tx)
}

func maskBits(m net.IPMask) int {
	ones, _ := m.Size()
	return ones
}

// openSlipOn opens a link and puts it to use; it asks the DOS machine for a
// HELLO and says what came back.
func openSlipOn(s *Selector, target, hostCIDR, dosIP string, ask bool) (string, error) {
	if hostCIDR == "" {
		hostCIDR = "192.168.99.1/24"
	}
	if dosIP == "" {
		dosIP = "192.168.99.2"
	}
	dip := net.ParseIP(dosIP).To4()
	if dip == nil {
		return "", fmt.Errorf("%q is not an IPv4 address", dosIP)
	}
	t, err := s.transport()
	if err != nil {
		return "", err
	}
	for _, e := range t.Slips() {
		if strings.EqualFold(e.link.Target, target) {
			return "", fmt.Errorf("%s is in use for SLIP already", target)
		}
	}
	l, err := OpenSlip(target, hostCIDR)
	if err != nil {
		return "", err
	}
	if !l.Net.Contains(dip) {
		l.Close()
		return "", fmt.Errorf("the DOS machine's address %s is not in this PC's network on the link (%s)", dip, l.Net)
	}
	t.AddSlip(l, dip)
	if !ask {
		return l.String(), nil
	}
	a := s.newAgent(&net.UDPAddr{IP: dip, Port: s.Port})
	h, err := a.Hello()
	msg := l.String()
	if err != nil {
		return msg + fmt.Sprintf("\nno answer from %s yet. On the DOS machine: load the EtherSLIP packet driver "+
			"(e.g. ETHERSL 0x60 4 0x3F8 115200 for COM1 at 115200 baud), give mTCP IPADDR %s, NETMASK %s, "+
			"GATEWAY %s, then EDA. The baud rate must be the same on both ends.", dip, dip,
			net.IP(l.Net.Mask), l.HostIP), nil
	}
	return msg + "\n" + h.String() + " at " + dip.String(), nil
}

func init() {
	tools = append(tools,
		Tool{
			Name: "dos_slip_open",
			Description: "Reaches a DOS machine without a network card over a serial cable: SLIP on a serial port of " +
				"this PC (or an emulator's named pipe / telnet port). The DOS machine runs the EtherSLIP packet " +
				"driver and EDA.COM as usual; after this every dos_* tool works with it, just slower. " +
				"Targets as for term_open: COM3:115200, /dev/ttyUSB0:57600, pipe:86box_com1.",
			Params: []Param{
				{Name: "target", Type: "string", Description: "Serial port with baud rate (same as on the DOS machine), or pipe:NAME / tcp:host:port.", Required: true},
				{Name: "host_ip", Type: "string", Description: "This PC's address on the link with prefix (default 192.168.99.1/24)."},
				{Name: "dos_ip", Type: "string", Description: "The DOS machine's address (its mTCP IPADDR; default 192.168.99.2)."}},
			Run: func(s *Selector, args map[string]any) (string, error) {
				return openSlipOn(s, str(args, "target"), str(args, "host_ip"), str(args, "dos_ip"), true)
			},
		},
		Tool{
			Name:        "dos_slip_close",
			Description: "Stops using a SLIP link and frees the serial port.",
			Params:      []Param{{Name: "target", Type: "string", Description: "The link's target as given to dos_slip_open (leave out when there is one)."}},
			Run: func(s *Selector, args map[string]any) (string, error) {
				t, err := s.transport()
				if err != nil {
					return "", err
				}
				want := str(args, "target")
				var pick []*slipEntry
				for _, e := range t.Slips() {
					if want == "" || strings.EqualFold(e.link.Target, want) {
						pick = append(pick, e)
					}
				}
				switch len(pick) {
				case 0:
					return "", errors.New("no SLIP link is open" + map[bool]string{true: "", false: " on " + want}[want == ""])
				case 1:
					t.RemoveSlip(pick[0].link)
					s.cache = nil // agents found through it are gone
					return "SLIP on " + pick[0].link.Target + " closed", nil
				}
				return "", errors.New("more than one SLIP link is open: give the target")
			},
		},
	)
}
