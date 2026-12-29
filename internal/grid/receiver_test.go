package grid

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"testing"
	"time"

	"github.com/integrated-recorder/source.soop/internal/grid/center"
	wire "github.com/integrated-recorder/source.soop/internal/grid/protocol"
)

func TestPublicEndpointsOnly(t *testing.T) {
	for _, s := range []string{"0.0.0.0", "::ffff:1.1.1.1", "::1", "localhost", "127.0.0.1", "169.254.169.254", "100.100.100.100", "10.0.0.1", "172.16.0.1", "192.168.1.1", "192.0.2.1", "203.0.113.1", "198.18.1.1", "224.0.0.1", "255.255.255.255", "240.12.12.12"} {
		if _, e := Endpoint(s, "443"); e == nil {
			t.Errorf("accepted %s", s)
		}
	}
	for _, port := range []string{"0", "65536", "-1", ":42"} {
		if _, e := Endpoint("1.2.3.4", port); e == nil {
			t.Errorf("accepted port %s", port)
		}
	}
	addr, e := Endpoint("1.2.3.4", "443")
	if e != nil || addr.String() != "1.2.3.4:443" {
		t.Fatal("public endpoint rejected")
	}
}

const parentsFixture = `{"list":[{"parent_ip":16777343,"parent_port":47873,"quality":1,"cur_frame_no":1},{"parent_ip":67305985,"parent_port":47873,"quality":4,"cur_frame_no":4},{"parent_ip":67305985,"parent_port":47873,"quality":1,"cur_frame_no":5}]}`

func TestParentListBoundToQuality(t *testing.T) {
	body := jsonRequest(parentsFixture)
	got, e := parseParents(body, 1)
	if e != nil || len(got) != 1 || got[0].address.String() != "1.2.3.4:443" || got[0].frame != 5 {
		t.Fatal("wrong selected parent")
	}
	if _, e = parseParents(body, 8); !errors.Is(e, errParents) {
		t.Fatal("downgraded quality")
	}
	for _, b := range [][]byte{nil, body[:len(body)-1], append(bytes.Clone(body), 1), jsonRequest(`{"list":[{},{},{},{},{},{},{},{},{}]}`), {0xff, 0xff, 0xff, 0xff}} {
		if _, e := parseParents(b, 1); e == nil {
			t.Fatal("invalid parent list accepted")
		}
	}
}

func pipe(t *testing.T) (net.Conn, net.Conn) {
	t.Helper()
	c, s := net.Pipe()
	t.Cleanup(func() { _ = c.Close(); _ = s.Close() })
	if err := s.SetDeadline(time.Now().Add(3 * time.Second)); err != nil {
		t.Fatal(err)
	}
	return c, s
}

func TestCenterDuplicateHandleAndJoinOrder(t *testing.T) {
	for _, first := range []uint32{0x4a, 0x46} {
		t.Run(fmt.Sprintf("%x-first", first), func(t *testing.T) {
			c, s := pipe(t)
			done := make(chan error, 1)
			go func() {
				r, e := allocate(c, 42, 1)
				if e == nil && (r.nodeKey != 42 || len(r.nodes) != 1 || r.nodes[0].frame != 5) {
					e = errors.New("wrong route")
				}
				done <- e
			}()
			send := func(cmd uint32, body []byte) {
				t.Helper()
				b, e := center.Encode(cmd, body)
				if e != nil {
					t.Fatal(e)
				}
				if _, e = s.Write(b); e != nil {
					t.Fatal(e)
				}
			}
			expect := func(cmd uint32) []byte {
				t.Helper()
				f, e := center.Read(s)
				if e != nil || f.Command != cmd {
					t.Fatalf("wanted %x got %x err=%v", cmd, f.Command, e)
				}
				return f.Body
			}
			handle := make([]byte, 52)
			handle[0] = 7
			if first == 0x4a {
				send(first, handle)
				send(0x46, nil)
			} else {
				send(first, nil)
				send(0x4a, handle)
			}
			expect(0x71)
			if !bytes.Equal(expect(0x50), handle[:4]) {
				t.Fatal("handle not bound to request")
			}
			// Actual Centers repeat 0x4a between JOIN and the 0x50 reply.
			// There must be only one discovery and allocation transaction.
			send(0x4a, handle)
			send(0x50, nil)
			expect(0x69)
			send(0x69, jsonRequest(parentsFixture))
			if e := <-done; e != nil {
				t.Fatal(e)
			}
		})
	}
}

func TestCenterNeverAllocatesWithoutGrant(t *testing.T) {
	for _, cmd := range []uint32{0x46, 0x50, 0x69, 0x4a} {
		c, s := pipe(t)
		done := make(chan error, 1)
		go func() { _, e := allocate(c, 123, 1); done <- e }()
		b, _ := center.Encode(cmd, nil)
		if cmd == 0x46 {
			binary.LittleEndian.PutUint32(b[4:], ^uint32(0))
			binary.LittleEndian.PutUint32(b[16:], ^cmd)
		}
		if _, e := s.Write(b); e != nil {
			t.Fatal(e)
		}
		if e := <-done; e == nil || cmd == 0x46 && !errors.Is(e, errDenied) {
			t.Fatalf("command %x: %v", cmd, e)
		}
	}
}

func message(n uint64) []byte {
	b := make([]byte, 70)
	binary.LittleEndian.PutUint16(b, 1)
	binary.LittleEndian.PutUint16(b[2:], 69)
	binary.LittleEndian.PutUint32(b[8:], 1)
	binary.LittleEndian.PutUint64(b[12:], n)
	b[40] = 'P'
	b[69] = byte(n)
	return b
}

func TestGridContinuity(t *testing.T) {
	var state continuity
	if ok, e := state.accept(message(5)); !ok || e != nil {
		t.Fatal(e)
	}
	state.needOverlap = true
	if _, e := state.accept(message(6)); !errors.Is(e, errFrames) {
		t.Fatal("accepted no overlap")
	}
	for _, pos := range []int{40, 41, 57, 69} {
		b := message(5)
		b[pos]++
		if _, e := state.accept(b); !errors.Is(e, errFrames) {
			t.Fatal("conflicting replay")
		}
	}
	if ok, e := state.accept(message(5)); ok || e != nil || state.needOverlap {
		t.Fatal("replay was emitted")
	}
	if _, e := state.accept(message(7)); !errors.Is(e, errFrames) {
		t.Fatal("accepted gap")
	}
	if ok, e := state.accept(message(6)); !ok || e != nil {
		t.Fatal("missing first new frame")
	}
	for _, b := range [][]byte{nil, message(7)[:69], message(^uint64(0))} {
		if _, e := state.accept(b); e == nil {
			t.Fatal("malformed message accepted")
		}
	}
}

func TestParentReconnectRequiresMatchingOverlap(t *testing.T) {
	start := uint64(1<<32) + 7
	for _, overlap := range []bool{true, false} {
		t.Run(fmt.Sprintf("overlap=%t", overlap), func(t *testing.T) {
			end := errors.New("received final test frame")
			var emitted []uint64
			var servers []net.Conn
			var clients []net.Conn
			for i := 0; i < 2; i++ {
				c, s := pipe(t)
				clients = append(clients, c)
				servers = append(servers, s)
			}
			dialCount := 0
			src := source{s: Session{Broadcast: 99, Quality: 1}, dial: func(_ context.Context, _ netip.AddrPort) (net.Conn, func(), error) {
				if dialCount == len(clients) {
					return nil, nil, end
				}
				c := clients[dialCount]
				dialCount++
				return c, func() { _ = c.Close() }, nil
			}, renew: func(context.Context) (route, error) { return route{}, errParents }}
			done := make(chan error, 1)
			go func() {
				done <- src.run(context.Background(), route{nodes: []parent{{frame: start - 1}, {frame: start + 5}}, nodeKey: 18}, func(b []byte) error {
					n := binary.LittleEndian.Uint64(b[12:])
					emitted = append(emitted, n)
					if n == start+1 {
						return end
					}
					return nil
				})
			}()
			for i, s := range servers {
				send := func(cmd uint16, b []byte) {
					t.Helper()
					pkt, e := wire.NewPacket(cmd, 0, b)
					if err := sendPacket(s, pkt, e); err != nil {
						t.Fatal(err)
					}
				}
				expect := func(cmd uint16) []byte {
					t.Helper()
					pkt, e := wire.ReadPacket(s, wire.MaxBodyBytes)
					if e != nil || pkt.Header.Command != cmd {
						t.Fatalf("want %x: %v", cmd, e)
					}
					return pkt.Body
				}
				expect(wire.CmdBroadcastStreamRequest)
				send(wire.CmdCurrentBroadcastReply, nil)
				expect(wire.CmdBroadcastStreamFollowup)
				send(wire.CmdCurrentCacheHeader, nil)
				b := expect(wire.CmdCacheDataRequest)
				if len(b) != 16 || binary.LittleEndian.Uint64(b[4:]) != start {
					t.Fatal("wrong initial or recovery frame")
				}
				send(wire.CmdCurrentPushFrame, nil)
				expect(0xcb2b)
				if i == 0 || overlap {
					send(wire.CmdCacheDataReply, message(start))
				}
				if i == 1 {
					send(wire.CmdCacheDataReply, message(start+1))
				}
				_ = s.Close()
			}
			e := <-done
			if overlap && (!errors.Is(e, end) || len(emitted) != 2 || emitted[1] != start+1) || !overlap && (!errors.Is(e, errFrames) || len(emitted) != 1) || emitted[0] != start {
				t.Fatalf("reconnect result %v %v", emitted, e)
			}
		})
	}
}
