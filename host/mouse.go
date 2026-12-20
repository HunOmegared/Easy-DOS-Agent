// Easy DOS Agent host - the mouse: PS/2 packets fed through the keyboard
// controller (as if the mouse had sent them), and the position read from the
// mouse driver (INT 33h) to move to a given point.
//
// Copyright (C) 2026 Daniel Szentmiklosi. GPLv3, see LICENSE.

package main

import (
	"encoding/binary"
	"errors"
	"fmt"
	"strings"
	"time"
)

const (
	opMouse    = 16
	mouseQueue = 63 // bytes the agent's mouse queue holds
	mouseStep  = 40 // largest movement in one packet
)

// Mouse buttons, as in the PS/2 packet and INT 33h.
const (
	btnLeft   = 1
	btnRight  = 2
	btnMiddle = 4
)

// MouseState is what the agent says about the mouse.
type MouseState struct {
	IRQOpen bool // IRQ 12 open at the PIC: someone reads the mouse
	Driver  bool // a mouse driver (INT 33h) is loaded
	X, Y    int  // position in the driver's coordinates (pixels; 8 per character in text mode)
	Buttons int
	Free    int // free bytes in the agent's mouse queue
}

func (m MouseState) String() string {
	if !m.Driver {
		if m.IRQOpen {
			return "no mouse driver (INT 33h); the mouse interrupt is open (a program reads the mouse itself)"
		}
		return "no mouse driver (INT 33h) and the mouse interrupt (IRQ 12) is closed"
	}
	var b []string
	for _, n := range []struct {
		bit  int
		name string
	}{{btnLeft, "left"}, {btnRight, "right"}, {btnMiddle, "middle"}} {
		if m.Buttons&n.bit != 0 {
			b = append(b, n.name)
		}
	}
	held := "no button held"
	if len(b) > 0 {
		held = strings.Join(b, "+") + " button held"
	}
	return fmt.Sprintf("mouse at x %d, y %d, %s", m.X, m.Y, held)
}

var errNoMouseKBC = errors.New("this machine has no AT keyboard controller, so the mouse cannot be moved (or EDA runs with /KBD:BIOS)")

func (a *Agent) MouseState() (MouseState, error) {
	r, err := a.call(opMouse, []byte{0})
	if err != nil {
		return MouseState{}, err
	}
	if r.status == 1 {
		return MouseState{}, errors.New("the agent does not know the mouse: update EDA.COM")
	}
	if r.status == 3 {
		return MouseState{}, errNoMouseKBC
	}
	if r.status != 0 || len(r.data) < 8 {
		return MouseState{}, fmt.Errorf("MOUSE: status %d", r.status)
	}
	d := r.data
	return MouseState{
		IRQOpen: d[0]&1 != 0,
		Driver:  d[0]&2 != 0,
		X:       int(int16(binary.LittleEndian.Uint16(d[1:]))),
		Y:       int(int16(binary.LittleEndian.Uint16(d[3:]))),
		Buttons: int(binary.LittleEndian.Uint16(d[5:])),
		Free:    int(d[7]),
	}, nil
}

// SendMouse queues PS/2 bytes; the agent feeds them on its timer ticks.
func (a *Agent) SendMouse(b []byte) error {
	stalls := 0
	for len(b) > 0 {
		n := len(b)
		if n > 60 {
			n = 60
		}
		r, err := a.call(opMouse, append([]byte{1, byte(n)}, b[:n]...))
		if err != nil {
			return err
		}
		if r.status == 1 {
			return errors.New("the agent does not know the mouse: update EDA.COM")
		}
		if r.status == 3 {
			return errNoMouseKBC
		}
		if r.status != 0 || len(r.data) < 2 {
			return fmt.Errorf("MOUSE: status %d", r.status)
		}
		done := int(r.data[0])
		b = b[done:]
		if done == 0 {
			stalls++
			if stalls > 40 {
				return errors.New("the mouse bytes are not taken: no program reads the mouse " +
					"(load a mouse driver such as CTMOUSE, or start a program that uses the mouse)")
			}
		} else {
			stalls = 0
		}
		if len(b) > 0 {
			time.Sleep(80 * time.Millisecond)
		}
	}
	return nil
}

// WaitMouse waits until the agent has fed every queued byte and the driver
// had a moment to take them.
func (a *Agent) WaitMouse(max time.Duration) (MouseState, error) {
	end := time.Now().Add(max)
	for {
		st, err := a.MouseState()
		if err != nil {
			return st, err
		}
		if st.Free >= mouseQueue || time.Now().After(end) {
			time.Sleep(40 * time.Millisecond)
			return a.MouseState()
		}
		time.Sleep(40 * time.Millisecond)
	}
}

// mousePackets turns a movement (screen direction: y grows downwards) into
// PS/2 packets of at most mouseStep each, with the given buttons held.
func mousePackets(dx, dy, buttons int) []byte {
	return mousePacketsStep(dx, dy, buttons, mouseStep)
}

// mousePacketsStep: packets of at most step counts. Small steps (1-3) keep
// mouse drivers from speeding the movement up (acceleration), so that a
// game that counts the raw movement moves its pointer by just dx, dy.
func mousePacketsStep(dx, dy, buttons, step int) []byte {
	if step < 1 || step > 127 {
		step = mouseStep
	}
	var out []byte
	for {
		sx, sy := clampStep(dx, step), clampStep(dy, step)
		py := -sy // PS/2: y grows upwards
		b0 := byte(0x08 | buttons&7)
		if sx < 0 {
			b0 |= 0x10
		}
		if py < 0 {
			b0 |= 0x20
		}
		out = append(out, b0, byte(sx), byte(py))
		dx -= sx
		dy -= sy
		if dx == 0 && dy == 0 {
			return out
		}
	}
}

func clampStep(v, step int) int {
	if v > step {
		return step
	}
	if v < -step {
		return -step
	}
	return v
}

// MouseMoveBy moves by a number of mouse counts (no driver needed).
func (a *Agent) MouseMoveBy(dx, dy, buttons, step int) error {
	if err := a.SendMouse(mousePacketsStep(dx, dy, buttons, step)); err != nil {
		return err
	}
	_, err := a.WaitMouse(3 * time.Second)
	if errors.Is(err, errNoMouseKBC) {
		return err
	}
	return nil
}

// MouseMoveTo moves the pointer to x, y of the mouse driver, reading back
// where it went: the driver's speed and acceleration are not known, so it
// corrects itself a few times.
func (a *Agent) MouseMoveTo(tx, ty, buttons int) (MouseState, error) {
	st, err := a.MouseState()
	if err != nil {
		return st, err
	}
	if !st.Driver {
		return st, errors.New("no mouse driver (INT 33h) on the DOS machine, so the pointer position is not known: " +
			"use move_by with mouse counts and look at a screenshot, or load a mouse driver such as CTMOUSE")
	}
	rx, ry := 1.0, 2.0 // counts per pixel: the INT 33h defaults (8 and 16 mickeys per 8 pixels)
	still := 0
	for i := 0; i < 16; i++ {
		ex, ey := tx-st.X, ty-st.Y
		if ex == 0 && ey == 0 {
			return st, nil
		}
		cx, cy := counts(ex, rx), counts(ey, ry)
		if err := a.SendMouse(mousePackets(cx, cy, buttons)); err != nil {
			return st, err
		}
		now, err := a.WaitMouse(3 * time.Second)
		if err != nil {
			return st, err
		}
		mx, my := now.X-st.X, now.Y-st.Y
		if mx == 0 && my == 0 {
			still++
			if still >= 2 { // at the edge of the screen, or the driver ignores us
				return now, nil
			}
		} else {
			still = 0
		}
		rx = learn(rx, cx, mx)
		ry = learn(ry, cy, my)
		st = now
	}
	return st, nil
}

func counts(pixels int, ratio float64) int {
	c := int(float64(pixels)*ratio + 0.5*sign(pixels))
	if c == 0 && pixels != 0 {
		c = int(sign(pixels))
	}
	return c
}

func sign(v int) float64 {
	if v < 0 {
		return -1
	}
	return 1
}

// learn: counts sent and pixels moved give a better counts-per-pixel ratio.
func learn(ratio float64, sent, moved int) float64 {
	if sent == 0 || moved == 0 || (sent > 0) != (moved > 0) {
		return ratio
	}
	r := float64(sent) / float64(moved)
	if r < 0.1 {
		r = 0.1
	}
	if r > 8 {
		r = 8
	}
	return r
}

// holdTime: how long a button stays down. Programs such as Norton Commander
// look at the buttons now and then (INT 33h function 3) and miss a press
// that is let go in the same moment.
const holdTime = 150 * time.Millisecond

// MouseButtons sends one packet with these buttons held and waits until the
// driver has it, and a little more.
func (a *Agent) MouseButtons(buttons int) error {
	if err := a.SendMouse(mousePackets(0, 0, buttons)); err != nil {
		return err
	}
	if _, err := a.WaitMouse(3 * time.Second); err != nil {
		return err
	}
	time.Sleep(holdTime)
	return nil
}

// MouseClick presses and lets go of a button where the pointer is.
func (a *Agent) MouseClick(button int, times int) error {
	for i := 0; i < times; i++ {
		if err := a.MouseButtons(button); err != nil {
			return err
		}
		if err := a.MouseButtons(0); err != nil {
			return err
		}
	}
	return nil
}

func buttonBit(name string) (int, error) {
	switch strings.ToLower(name) {
	case "", "left":
		return btnLeft, nil
	case "right":
		return btnRight, nil
	case "middle":
		return btnMiddle, nil
	}
	return 0, fmt.Errorf("unknown button %q: left, right or middle", name)
}

func init() {
	tools = append(tools, Tool{
		Name: "dos_mouse",
		Description: "Moves the DOS machine's mouse and clicks, as if a PS/2 mouse were used (works with mouse " +
			"drivers such as CTMOUSE and with games that read the mouse themselves). Actions: state (where the " +
			"pointer is), move (to x, y), move_by (dx, dy mouse counts, no driver needed), click, double_click, " +
			"down, up (press or let go of a button), drag (button held from where the pointer is to x, y), home " +
			"(push the pointer into the top left corner, a known place for games with their own pointer). " +
			"x and y are the mouse driver's coordinates: pixels in graphics modes; in text mode 8 per character " +
			"(column 10, row 5 counted from 0 is x 80, y 40). Give x and y with click to move there first. " +
			"Check the result with dos_screenshot or dos_screen.",
		Params: []Param{agentParam,
			{Name: "action", Type: "string", Description: "state, move, move_by, home, click, double_click, down, up or drag", Required: true},
			{Name: "x", Type: "integer", Description: "Target x (move, drag; optional for click)."},
			{Name: "y", Type: "integer", Description: "Target y (move, drag; optional for click)."},
			{Name: "dx", Type: "integer", Description: "move_by: mouse counts to the right (negative: left)."},
			{Name: "dy", Type: "integer", Description: "move_by: mouse counts down (negative: up)."},
			{Name: "button", Type: "string", Description: "left (default), right or middle."},
			{Name: "step", Type: "integer", Description: "move_by and home: largest movement per mouse packet (1-127, " +
				"default 40). Use 1-3 for games that draw their own pointer from the raw movement: mouse drivers " +
				"speed up large steps, small ones arrive as they are."},
			{Name: "pointer", Type: "string", Description: "driver (default): x, y are the mouse driver's " +
				"coordinates, read back from INT 33h. game: for games that draw their own pointer from the raw " +
				"movement (e.g. The Settlers II): x, y are screen pixels; the pointer is pushed into the top left " +
				"corner first, then moved in small steps. Check with dos_screenshot; some games move 2 pixels per count."},
			{Name: "from_x", Type: "integer", Description: "drag with pointer game: where the drag starts."},
			{Name: "from_y", Type: "integer", Description: "drag with pointer game: where the drag starts."}},
		Run: func(s *Selector, args map[string]any) (string, error) {
			a, err := s.Get(str(args, "agent"))
			if err != nil {
				return "", err
			}
			btn, err := buttonBit(str(args, "button"))
			if err != nil {
				return "", err
			}
			x, hasX := num(args, "x")
			y, hasY := num(args, "y")
			action := strings.ToLower(str(args, "action"))
			step, _ := num(args, "step")
			game := strings.ToLower(str(args, "pointer")) == "game"
			// gameMove: to x, y of a game's own pointer: into the corner, then small steps
			gameMove := func(x, y int) error {
				if err := a.MouseMoveBy(-2000, -2000, 0, 100); err != nil {
					return err
				}
				return a.MouseMoveBy(x, y, 0, 2)
			}
			needXY := func() error {
				if !hasX || !hasY {
					return fmt.Errorf("%s needs x and y", action)
				}
				return nil
			}
			report := func(prefix string) (string, error) {
				st, err := a.MouseState()
				if err != nil {
					return prefix, nil
				}
				if !st.Driver {
					return prefix, nil
				}
				return prefix + "; " + st.String(), nil
			}
			switch action {
			case "state", "":
				st, err := a.MouseState()
				if err != nil {
					return "", err
				}
				return st.String(), nil
			case "move":
				if err := needXY(); err != nil {
					return "", err
				}
				if game {
					if err := gameMove(x, y); err != nil {
						return "", err
					}
					return fmt.Sprintf("game pointer moved to x %d, y %d (from the top left corner)", x, y), nil
				}
				st, err := a.MouseMoveTo(x, y, 0)
				if err != nil {
					return "", err
				}
				if st.X != x || st.Y != y {
					return fmt.Sprintf("could not reach x %d, y %d (edge of the screen?); %s", x, y, st), nil
				}
				return st.String(), nil
			case "move_by":
				dx, _ := num(args, "dx")
				dy, _ := num(args, "dy")
				if err := a.MouseMoveBy(dx, dy, 0, step); err != nil {
					return "", err
				}
				return report(fmt.Sprintf("moved by %d, %d counts", dx, dy))
			case "home":
				if err := a.MouseMoveBy(-2000, -2000, 0, 100); err != nil {
					return "", err
				}
				return report("pushed into the top left corner")
			case "click", "double_click":
				where := ""
				if hasX || hasY {
					if err := needXY(); err != nil {
						return "", err
					}
					if game {
						if err := gameMove(x, y); err != nil {
							return "", err
						}
					} else {
						st, err := a.MouseMoveTo(x, y, 0)
						if err != nil {
							return "", err
						}
						if st.X != x || st.Y != y {
							return "", fmt.Errorf("could not reach x %d, y %d, did not click; %s", x, y, st)
						}
					}
					where = fmt.Sprintf(" at x %d, y %d", x, y)
				}
				n := 1
				if action == "double_click" {
					n = 2
				}
				if err := a.MouseClick(btn, n); err != nil {
					return "", err
				}
				return strings.ReplaceAll(action, "_", " ") + "ed" + where, nil
			case "down", "up":
				b := btn
				if action == "up" {
					b = 0
				}
				if err := a.MouseButtons(b); err != nil {
					return "", err
				}
				return report("button " + action)
			case "drag":
				if err := needXY(); err != nil {
					return "", err
				}
				if game {
					fx, okx := num(args, "from_x")
					fy, oky := num(args, "from_y")
					if !okx || !oky {
						return "", errors.New("drag with pointer game needs from_x and from_y (where the drag starts)")
					}
					if err := gameMove(fx, fy); err != nil {
						return "", err
					}
					if err := a.MouseButtons(btn); err != nil {
						return "", err
					}
					err := a.MouseMoveBy(x-fx, y-fy, btn, 2)
					time.Sleep(holdTime)
					if err2 := a.MouseButtons(0); err == nil {
						err = err2
					}
					if err != nil {
						return "", err
					}
					return fmt.Sprintf("game pointer dragged from x %d, y %d to x %d, y %d", fx, fy, x, y), nil
				}
				if err := a.MouseButtons(btn); err != nil {
					return "", err
				}
				st, err := a.MouseMoveTo(x, y, btn)
				time.Sleep(holdTime)
				if err2 := a.MouseButtons(0); err == nil {
					err = err2
				}
				if err != nil {
					return "", err
				}
				return fmt.Sprintf("dragged to x %d, y %d", st.X, st.Y), nil
			}
			return "", fmt.Errorf("unknown action %q: state, move, move_by, home, click, double_click, down, up or drag", action)
		},
	})
}
