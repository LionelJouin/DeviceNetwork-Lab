package netswitch_test

import (
	"encoding/binary"
	"io"
	"net"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/lioneljouin/devicenetwork-lab/pkg/netswitch"
)

// frame is an Ethernet frame as QEMU sends it: its length, then its bytes.
func frame(destination, source byte, payload string) []byte {
	ethernet := append([]byte{destination, 0, 0, 0, 0, destination, source, 0, 0, 0, 0, source}, payload...)
	return append(binary.BigEndian.AppendUint32(nil, uint32(len(ethernet))), ethernet...)
}

func TestSwitch_Listen(t *testing.T) {
	const a, b, c, unknown, broadcast = 0x02, 0x04, 0x06, 0x08, 0xff

	type sent struct {
		from  int
		frame []byte
	}
	tests := []struct {
		name string
		sent []sent
		// want are the frames each of the three ports receives.
		want [3][][]byte
	}{
		{
			name: "a frame to an unknown address goes to every other port",
			sent: []sent{{from: 0, frame: frame(unknown, a, "x")}},
			want: [3][][]byte{nil, {frame(unknown, a, "x")}, {frame(unknown, a, "x")}},
		},
		{
			name: "a broadcast frame goes to every other port",
			sent: []sent{{from: 1, frame: frame(broadcast, b, "x")}},
			want: [3][][]byte{{frame(broadcast, b, "x")}, nil, {frame(broadcast, b, "x")}},
		},
		{
			name: "a frame to a learned address only goes to its port",
			sent: []sent{
				{from: 0, frame: frame(broadcast, a, "hello")},
				{from: 1, frame: frame(a, b, "reply")},
			},
			want: [3][][]byte{{frame(a, b, "reply")}, {frame(broadcast, a, "hello")}, {frame(broadcast, a, "hello")}},
		},
		{
			name: "a frame to an address of its own port goes nowhere",
			sent: []sent{
				{from: 2, frame: frame(broadcast, c, "vf0")},
				{from: 2, frame: frame(c, a, "vf1")},
			},
			want: [3][][]byte{{frame(broadcast, c, "vf0")}, {frame(broadcast, c, "vf0")}, nil},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			socket := filepath.Join(t.TempDir(), "switch.sock")
			go func() { _ = netswitch.New().Listen(socket) }()
			var nics [3]net.Conn
			for i := range nics {
				var err error
				for range 100 {
					if nics[i], err = net.Dial("unix", socket); err == nil {
						break
					}
					time.Sleep(10 * time.Millisecond)
				}
				if err != nil {
					t.Fatal(err)
				}
				defer nics[i].Close()
			}
			// A port is plugged once its Serve runs: a frame sent before
			// that would not reach it.
			time.Sleep(50 * time.Millisecond)

			for _, s := range tt.sent {
				if _, err := nics[s.from].Write(s.frame); err != nil {
					t.Fatal(err)
				}
				// Frames are forwarded in order of arrival at the switch.
				time.Sleep(50 * time.Millisecond)
			}

			var got [3][][]byte
			for i, nic := range nics {
				for range tt.want[i] {
					received := make([]byte, len(tt.want[i][len(got[i])]))
					_ = nic.SetReadDeadline(time.Now().Add(time.Second))
					if _, err := io.ReadFull(nic, received); err != nil {
						t.Fatalf("port %d: %v", i, err)
					}
					got[i] = append(got[i], received)
				}
				// Nothing more than what is expected.
				_ = nic.SetReadDeadline(time.Now().Add(50 * time.Millisecond))
				if n, _ := nic.Read(make([]byte, 1)); n != 0 {
					t.Errorf("port %d received an unexpected frame", i)
				}
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("received %q, want %q", got, tt.want)
			}
		})
	}
}
