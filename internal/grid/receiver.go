package grid

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net"
	"net/netip"
	"time"

	"github.com/integrated-recorder/source.soop/internal/grid/center"
	"github.com/integrated-recorder/source.soop/internal/grid/media"
	wire "github.com/integrated-recorder/source.soop/internal/grid/protocol"
)

var (
	errFrames = errors.New("invalid grid media sequence")
	errPeer   = errors.New("invalid grid media response")
	errHeight = errors.New("grid resolution does not match selected quality")
)

type parent struct {
	address netip.AddrPort
	frame   uint64
}

func parseParents(body []byte, quality uint32) ([]parent, error) {
	if len(body) < 4 {
		return nil, errParents
	}
	size := binary.LittleEndian.Uint32(body)
	if size == 0 || size > uint32(len(body)-4) || len(bytes.Trim(body[4+size:], "\x00")) != 0 {
		return nil, errParents
	}
	var msg struct {
		List []struct {
			IP      uint32 `json:"parent_ip"`
			Port    uint16 `json:"parent_port"`
			Quality uint32 `json:"quality"`
			Frame   uint64 `json:"cur_frame_no"`
		} `json:"list"`
	}
	if json.Unmarshal(bytes.TrimRight(body[4:4+size], "\x00"), &msg) != nil || len(msg.List) > 8 {
		return nil, errParents
	}
	var result []parent
	seen := make(map[netip.AddrPort]bool)
	for _, p := range msg.List {
		var ip [4]byte
		binary.LittleEndian.PutUint32(ip[:], p.IP)
		addr := netip.AddrPortFrom(netip.AddrFrom4(ip), p.Port<<8|p.Port>>8)
		if p.Quality == quality && p.Frame != math.MaxUint64 && public(addr) && !seen[addr] {
			seen[addr] = true
			result = append(result, parent{addr, p.Frame})
		}
	}
	if len(result) == 0 {
		return nil, errParents
	}
	return result, nil
}

// Reconnection is safe only when the cache repeats our last committed frame.
// Retain identities, never an unbounded history of the actual media.
type frameID struct {
	number uint64
	digest [32]byte
}
type continuity struct {
	have, needOverlap bool
	last              uint64
	recent            [128]frameID
}

func (c *continuity) accept(body []byte) (bool, error) {
	if len(body) < 69 || binary.LittleEndian.Uint16(body) != 1 || binary.LittleEndian.Uint16(body[2:]) != 69 {
		return false, errPeer
	}
	ext := binary.LittleEndian.Uint32(body[4:])
	size := binary.LittleEndian.Uint32(body[8:])
	if ext > 4096 || size == 0 || 69+uint64(ext)+uint64(size) != uint64(len(body)) {
		return false, errPeer
	}
	n := binary.LittleEndian.Uint64(body[12:])
	if n == math.MaxUint64 {
		return false, errFrames
	}
	// Timestamps and the elementary payload uniquely identify a media frame.
	// Per-connection delivery fields can change between two cache replies.
	h := sha256.New()
	_, _ = h.Write(body[40:49])
	_, _ = h.Write(body[57:61])
	_, _ = h.Write(body[69+ext:])
	id := frameID{number: n}
	h.Sum(id.digest[:0])
	entry := &c.recent[n%uint64(len(c.recent))]
	if c.have {
		if n <= c.last {
			if *entry != id {
				return false, errFrames
			}
			if n == c.last {
				c.needOverlap = false
			}
			return false, nil
		}
		if c.needOverlap || n != c.last+1 {
			return false, errFrames
		}
	}
	*entry = id
	c.last, c.have = n, true
	return true, nil
}

func sendPacket(conn net.Conn, p wire.Packet, err error) error {
	if err != nil {
		return errPeer
	}
	b, err := p.MarshalBinary()
	if err != nil {
		return errPeer
	}
	return writeFrame(conn, b)
}

// One connection, one cache request followed by the server's live push.
// A parent is not trusted to supply complete, ordered, or valid media.
func receive(conn net.Conn, s Session, nodeKey uint32, p parent, state *continuity, add func([]byte) error) error {
	write := func(p wire.Packet, e error) error { return sendPacket(conn, p, e) }
	if err := write(wire.BroadcastStreamRequest{BroadcastID: s.Broadcast, NodeKey: nodeKey, Quality: s.Quality}.Packet()); err != nil {
		return err
	}
	first := p.frame + 1
	state.needOverlap = state.have
	if state.have {
		first = state.last
	}
	var acknowledged, live bool
	packets, requests := 0, 0
	until := time.Now().Add(5 * time.Second)
	for {
		if time.Now().After(until) || conn.SetReadDeadline(until) != nil {
			return errTransport
		}
		f, err := wire.ReadPacket(conn, wire.MaxBodyBytes)
		if err != nil {
			var netErr net.Error
			if errors.As(err, &netErr) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
				return errTransport
			}
			return errPeer
		}
		packets++
		if packets > 8192 {
			return errPeer
		}
		switch f.Header.Command {
		case wire.CmdCurrentBroadcastReply, wire.CmdBroadcastStreamAck:
			if acknowledged {
				return errPeer
			}
			acknowledged = true
			err = write(wire.BroadcastStreamFollowup{Value: s.Quality}.Packet())
		case wire.CmdCurrentCacheHeader:
			if !acknowledged || requests >= 45 {
				return errPeer
			}
			requests++
			status := uint32(6)
			if requests == 1 {
				status = math.MaxUint32
			}
			err = write(wire.CacheDataRequest{StatusQuality: s.Quality, LastFrameNew: uint32(first), LastFramePrior: uint32(first >> 32), ConnectStatus: status}.Packet())
		case wire.CmdCurrentPushFrame:
			if !live {
				live = true
				err = write(wire.NewPacket(0xcb2b, 0, nil))
			}
		case wire.CmdCacheDataReply:
			if !acknowledged || requests == 0 {
				return errPeer
			}
			ok, acceptErr := state.accept(f.Body)
			if acceptErr != nil {
				return acceptErr
			}
			if ok {
				if err = add(f.Body); err != nil {
					return err
				}
				first = state.last + 1
				packets = 0
				until = time.Now().Add(5 * time.Second)
			}
		}
		if err != nil {
			return err
		}
	}
}

type reader struct {
	*io.PipeReader
	cancel context.CancelFunc
	done   chan struct{}
}

func (r *reader) Close() error {
	r.cancel()
	err := r.PipeReader.Close()
	<-r.done
	return err
}

type source struct {
	s     Session
	state continuity
	dial  func(context.Context, netip.AddrPort) (net.Conn, func(), error)
	renew func(context.Context) (route, error)
}

// The mux and its clocks survive a parent change. Only transport interruptions
// are retried. A malformed reply, an access denial or missing overlap is final.
func (src *source) run(ctx context.Context, r route, add func([]byte) error) error {
	attempts := 0
	renewed := false
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		if attempts >= 8 {
			return errTransport
		}
		if len(r.nodes) == 0 {
			if renewed {
				return errTransport
			}
			renewed = true
			retry, stop := context.WithTimeout(ctx, 5*time.Second)
			next, err := src.renew(retry)
			stop()
			if err != nil {
				return err
			}
			r = next
			continue
		}
		p := r.nodes[0]
		r.nodes = r.nodes[1:]
		attempts++
		conn, release, err := src.dial(ctx, p.address)
		if err == nil {
			had, last := src.state.have, src.state.last
			err = receive(conn, src.s, r.nodeKey, p, &src.state, add)
			release()
			if src.state.have && (!had || src.state.last != last) {
				attempts = 0
				renewed = false
			}
		}
		if err != errTransport {
			return err
		}
	}
}

// Hold the first decodable units until the SPS confirms the advertised
// resolution. After that, writes block on SDK reads instead of queuing media.
type startGate struct {
	io.Writer
	pending bytes.Buffer
	live    bool
}

func (g *startGate) Write(b []byte) (int, error) {
	if g.live {
		return g.Writer.Write(b)
	}
	if g.pending.Len()+len(b) > 16<<20 {
		return 0, errPeer
	}
	return g.pending.Write(b)
}

func startReceiver(parent context.Context, s Session, creds *center.Credentials, first route) io.ReadCloser {
	ctx, cancel := context.WithCancel(parent)
	input, output := io.Pipe()
	result := &reader{input, cancel, make(chan struct{})}
	go func() {
		defer close(result.done)
		defer cancel()
		defer creds.Close()
		// A consumer can stop while we are blocked writing a partial unit.
		stop := context.AfterFunc(ctx, func() { _ = output.CloseWithError(ctx.Err()) })
		defer stop()
		gate := &startGate{Writer: output}
		mux := media.NewMux(gate)
		src := source{s: s, dial: connect, renew: func(ctx context.Context) (route, error) { return discover(ctx, s, creds) }}
		err := src.run(ctx, first, func(b []byte) error {
			if err := mux.Add(b); err != nil {
				return err
			}
			if mux.Started() && !gate.live {
				if s.Height > 0 && mux.VideoHeight() != s.Height {
					return errHeight
				}
				gate.live = true
				if _, e := gate.pending.WriteTo(output); e != nil {
					return e
				}
				gate.pending = bytes.Buffer{}
			}
			return nil
		})
		if final := mux.Finish(); err == nil {
			err = final
		}
		_ = output.CloseWithError(err)
	}()
	return result
}
