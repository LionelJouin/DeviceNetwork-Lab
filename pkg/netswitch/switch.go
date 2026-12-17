// Package netswitch is an Ethernet switch for the NICs of the virtual
// machines. QEMU connects each NIC to a Unix socket (stream netdev), on which
// every frame is preceded by its length.
package netswitch

import (
	"encoding/binary"
	"errors"
	"io"
	"net"
	"os"
	"sync"
)

// maxFrame is above any frame a NIC sends, jumbo frames included.
const maxFrame = 65536

// Switch is one Ethernet segment.
type Switch struct {
	mu sync.Mutex
	// ports are the connected NICs, and macs the port each source address
	// was last seen on.
	ports map[*port]struct{}
	macs  map[[6]byte]*port
}

type port struct {
	mu   sync.Mutex
	conn io.Writer
}

// New returns a switch with no port.
func New() *Switch {
	return &Switch{ports: map[*port]struct{}{}, macs: map[[6]byte]*port{}}
}

// Listen serves the switch on a Unix socket until the listener fails.
func (s *Switch) Listen(path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	listener, err := net.Listen("unix", path)
	if err != nil {
		return err
	}
	for {
		conn, err := listener.Accept()
		if err != nil {
			return err
		}
		go func() {
			defer conn.Close()
			s.Serve(conn)
		}()
	}
}

// Serve plugs a NIC in the switch and forwards its frames until it closes.
func (s *Switch) Serve(conn io.ReadWriter) {
	p := &port{conn: conn}
	s.mu.Lock()
	s.ports[p] = struct{}{}
	s.mu.Unlock()
	defer s.unplug(p)

	header := make([]byte, 4)
	for {
		if _, err := io.ReadFull(conn, header); err != nil {
			return
		}
		length := binary.BigEndian.Uint32(header)
		if length > maxFrame {
			return
		}
		// The length stays in front of the frame: it is forwarded as is.
		frame := make([]byte, 4+length)
		copy(frame, header)
		if _, err := io.ReadFull(conn, frame[4:]); err != nil {
			return
		}
		if length < 12 {
			continue
		}
		for _, to := range s.destinations(p, frame[4:]) {
			to.mu.Lock()
			_, _ = to.conn.Write(frame)
			to.mu.Unlock()
		}
	}
}

// destinations learns the source of a frame and returns the ports it goes
// to: the one its destination was seen on, or every other one.
func (s *Switch) destinations(from *port, frame []byte) []*port {
	var destination, source [6]byte
	copy(destination[:], frame[0:6])
	copy(source[:], frame[6:12])

	s.mu.Lock()
	defer s.mu.Unlock()
	s.macs[source] = from
	// The low bit of the first byte marks a broadcast or multicast address.
	if destination[0]&1 == 0 {
		if to, ok := s.macs[destination]; ok {
			if to == from {
				return nil
			}
			return []*port{to}
		}
	}
	others := make([]*port, 0, len(s.ports))
	for p := range s.ports {
		if p != from {
			others = append(others, p)
		}
	}
	return others
}

func (s *Switch) unplug(p *port) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.ports, p)
	for mac, owner := range s.macs {
		if owner == p {
			delete(s.macs, mac)
		}
	}
}
