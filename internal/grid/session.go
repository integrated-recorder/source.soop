// Package grid receives a single authorized SOOP stream. The host is the
// only archive writer. No peer listener, cache directory or upload is used.
package grid

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/netip"
	"strconv"
	"time"

	"github.com/integrated-recorder/source.soop/internal/grid/center"
	"github.com/integrated-recorder/source.soop/internal/grid/gateway"
)

// Session describes one server-approved broadcast. Credentials are consumed
// separately and are never part of a source reference or a recorded URL.
type Session struct {
	Channel         string
	Broadcast       uint32
	Category        string
	Gateway, Center netip.AddrPort
	Quality         uint32
	Height          int
}

var (
	errAddress     = errors.New("invalid grid server address")
	errGateway     = errors.New("grid gateway unavailable")
	errCertificate = errors.New("grid certificate not issued")
	errCenter      = errors.New("grid center protocol error")
	errDenied      = errors.New("grid session not authorized")
	errParents     = errors.New("grid quality not assigned")
	errTransport   = errors.New("grid transport interrupted")
)

// Only use literal, public IPv4 endpoints received in the current session.
// In addition to LAN and loopback, exclude carrier, test and reserved space.
var reserved = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"), netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("192.88.99.0/24"), netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"), netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("240.0.0.0/4"),
}

func public(a netip.AddrPort) bool {
	ip := a.Addr()
	if !ip.Is4() || !ip.IsGlobalUnicast() || ip.IsPrivate() || a.Port() == 0 {
		return false
	}
	for _, p := range reserved {
		if p.Contains(ip) {
			return false
		}
	}
	return true
}

func Endpoint(host, port string) (netip.AddrPort, error) {
	ip, e := netip.ParseAddr(host)
	n, p := strconv.ParseUint(port, 10, 16)
	a := netip.AddrPortFrom(ip, uint16(n))
	if e != nil || p != nil || !public(a) {
		return netip.AddrPort{}, errAddress
	}
	return a, nil
}

func connect(ctx context.Context, a netip.AddrPort) (net.Conn, func(), error) {
	if !public(a) {
		return nil, nil, errAddress
	}
	d := net.Dialer{Timeout: 3 * time.Second}
	c, err := d.DialContext(ctx, "tcp4", a.String())
	if err != nil {
		return nil, nil, errTransport
	}
	stop := context.AfterFunc(ctx, func() { _ = c.Close() })
	return c, func() { stop(); _ = c.Close() }, nil
}

func writeFrame(c net.Conn, data []byte) error {
	defer clear(data)
	if err := c.SetWriteDeadline(time.Now().Add(2 * time.Second)); err != nil {
		return errTransport
	}
	for len(data) > 0 {
		n, err := c.Write(data)
		if err != nil || n == 0 {
			return errTransport
		}
		data = data[n:]
	}
	return nil
}

func authorize(ctx context.Context, s Session, cookie string, ticket []byte) (*center.Credentials, error) {
	defer clear(ticket)
	if !public(s.Gateway) || !public(s.Center) {
		return nil, errAddress
	}
	if len(s.Channel) == 0 || len(s.Channel) > 25 || s.Broadcast == 0 || len(cookie) == 0 || len(ticket) == 0 || len(cookie) > 4096 || len(ticket) > 4096 {
		return nil, errCertificate
	}
	guid, err := gateway.NewGUID()
	if err != nil {
		return nil, errGateway
	}
	stamp := uint32(time.Now().Unix())
	var creds *center.Credentials
	login, _ := gateway.LoginAndRequestCertificate(ctx, s.Gateway.String(),
		gateway.NativeLoginFields{GUID: guid, Cookie: cookie, BJID: s.Channel}, stamp, gateway.InitialService6Counter(stamp),
		gateway.CertTicketFields{SessionID: s.Broadcast, TicketType: 1, BJID: s.Channel, Category: s.Category, FanTicket: ticket},
		func(body []byte) {
			creds, err = center.ParseGatewayCredentials(body, guid, "log\x11\x06&\x06os\x06=\x06Linux\x12", s.Broadcast)
		})
	if !login.GatewayLoginAccepted {
		return nil, errGateway
	}
	if err != nil || creds == nil {
		return nil, errCertificate
	}
	return creds, nil
}

type route struct {
	nodes   []parent
	nodeKey uint32
}

func discover(ctx context.Context, s Session, creds *center.Credentials) (route, error) {
	c, closeConn, err := connect(ctx, s.Center)
	if err != nil {
		return route{}, err
	}
	defer closeConn()
	return exchange(c, creds, s.Quality)
}

func control(c net.Conn, cmd uint32, body []byte) error {
	wire, err := center.Encode(cmd, body)
	if err != nil {
		return errCenter
	}
	return writeFrame(c, wire)
}

func reply(c net.Conn) (center.Frame, error) {
	if err := c.SetReadDeadline(time.Now().Add(3 * time.Second)); err != nil {
		return center.Frame{}, errTransport
	}
	f, err := center.Read(c)
	if err != nil {
		return center.Frame{}, errCenter
	}
	if f.Result < 0 {
		clear(f.Body)
		return center.Frame{}, errDenied
	}
	return f, nil
}

func jsonRequest(body string) []byte {
	b := make([]byte, 4+len(body))
	binary.LittleEndian.PutUint32(b, uint32(len(body)))
	copy(b[4:], body)
	return b
}

// A join acknowledgement and handle may arrive in either order. Do not
// contact any parent until both arrived and discovery was requested.
func exchange(c net.Conn, creds *center.Credentials, quality uint32) (route, error) {
	if err := control(c, 2, []byte{0}); err != nil {
		return route{}, err
	}
	f, err := reply(c)
	if err != nil {
		return route{}, err
	}
	clear(f.Body)
	if f.Command != 2 || len(f.Body) < 8 {
		return route{}, errCenter
	}
	start := time.Now()
	if err = control(c, 3, nil); err != nil {
		return route{}, err
	}
	for i := 0; i < 4; i++ {
		f, err = reply(c)
		if err != nil {
			return route{}, err
		}
		if f.Command == 3 {
			break
		}
		clear(f.Body)
	}
	if f.Command != 3 || len(f.Body) < 8 {
		return route{}, errCenter
	}
	key := binary.LittleEndian.Uint32(f.Body[4:])
	clear(f.Body)
	config := make([]byte, 8)
	binary.LittleEndian.PutUint16(config, 4)
	binary.LittleEndian.PutUint16(config[2:], uint16(time.Since(start).Milliseconds()/2))
	auth, err := center.AuthBody(creds, 1)
	if err != nil {
		return route{}, errCertificate
	}
	defer clear(auth)
	join, err := center.JoinForQuality(creds, quality)
	if err != nil {
		return route{}, errCertificate
	}
	defer clear(join)
	for _, m := range []struct {
		cmd  uint32
		body []byte
	}{{0x3e, config}, {0x14, make([]byte, 12)}, {0x2a, auth}, {0x46, join}} {
		if err = control(c, m.cmd, m.body); err != nil {
			return route{}, err
		}
	}
	return allocate(c, key, quality)
}

func allocate(c net.Conn, key, quality uint32) (route, error) {
	var handle []byte
	var joined, requested, allocated bool
	for i := 0; i < 24; i++ {
		f, err := reply(c)
		if err != nil {
			return route{}, err
		}
		switch f.Command {
		case 0x4a:
			if len(f.Body) < 52 {
				return route{}, errCenter
			}
			// A busy center may send another handle notification between
			// JOIN and the discovery reply. Never replace the in-flight
			// request or trigger a second allocation.
			if !requested {
				if handle == nil {
					handle = make([]byte, 4)
					defer clear(handle)
				}
				copy(handle, f.Body[:4])
			}
		case 0x46:
			joined = true
		case 0x50:
			if !requested || allocated {
				return route{}, errCenter
			}
			allocated = true
			request := jsonRequest(`{"list":[{"alloc_type":1,"parent_ip":0,"parent_port":0,"quality":` + strconv.FormatUint(uint64(quality), 10) + `}]}`)
			if err = control(c, 0x69, request); err != nil {
				return route{}, err
			}
		case 0x69:
			if !allocated {
				return route{}, errCenter
			}
			nodes, err := parseParents(f.Body, quality)
			clear(f.Body)
			if err != nil {
				return route{}, err
			}
			return route{nodes, key}, nil
		}
		clear(f.Body)
		if joined && handle != nil && !requested {
			requested = true
			if err = control(c, 0x71, jsonRequest(`{"broad_no":0,"relay_port":0,"reverse_port":0}`)); err != nil {
				return route{}, err
			}
			if err = control(c, 0x50, handle); err != nil {
				return route{}, err
			}
		}
	}
	return route{}, errCenter
}

// Open consumes the short-lived ticket. Only the issued Grid
// credentials survive the initial exchange, for bounded parent rediscovery.
func Open(ctx context.Context, s Session, cookie string, ticket []byte, streamPassword string) (io.ReadCloser, error) {
	setup, cancel := context.WithTimeout(ctx, 9*time.Second)
	defer cancel()
	creds, err := authorize(setup, s, cookie, ticket)
	if err != nil {
		return nil, err
	}
	if streamPassword != "" {
		if err := creds.SetStreamPassword(streamPassword); err != nil {
			creds.Close()
			return nil, errDenied
		}
	}
	first, err := discover(setup, s, creds)
	if err != nil {
		creds.Close()
		return nil, err
	}
	return startReceiver(ctx, s, creds, first), nil
}
