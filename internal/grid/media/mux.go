package media

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"errors"
	"io"
)

var (
	errMedia  = errors.New("invalid grid media")
	errClock  = errors.New("invalid grid media clock")
	errCodec  = errors.New("unsupported grid codec")
	errOutput = errors.New("grid media output failed")
	errStart  = errors.New("grid media start unavailable")
	errClosed = errors.New("grid media mux closed")
)

// Mux writes a single-program H.264/AAC MPEG-TS stream. Add must be called
// serially. The input is the Grid media body, without its outer packet header.
type Mux struct {
	output                                    *bufio.Writer
	ts                                        *transport
	started, closed, failed                   bool
	height                                    int
	activeSPS                                 []byte
	sps                                       map[uint32]sequence
	pps                                       map[uint32]parameter
	origin, lastDTS, lastPCR, lastTable       uint64
	audioOrigin, audioSamples                 uint64
	audioConfig                               uint32
	haveAudio                                 bool
	pending                                   []audioChunk
	pendingBytes, prerollFrames, prerollBytes int
	order                                     pictureOrder
	prerollTime                               uint64
	havePreroll                               bool
}

type sequence struct {
	nal  []byte
	info spsInfo
}

type parameter struct {
	sps    uint32
	nal    []byte
	bottom bool
}
type audioChunk struct {
	ts      uint64
	data    []byte
	samples uint64
}

func NewMux(w io.Writer) *Mux {
	if w == nil {
		return &Mux{failed: true}
	}
	output := bufio.NewWriterSize(w, 64<<10)
	return &Mux{output: output, ts: newTransport(output), sps: make(map[uint32]sequence), pps: make(map[uint32]parameter), failed: w == nil}
}
func (m *Mux) Started() bool { return m.started && !m.failed }

// VideoHeight returns the cropped height of the initial active SPS, or zero
// until a decodable IDR has started the stream.
func (m *Mux) VideoHeight() int {
	if !m.Started() {
		return 0
	}
	return m.height
}

// Add validates one complete media message. A failure is terminal because
// output already written to the caller cannot be rolled back.
func (m *Mux) Add(body []byte) (err error) {
	if m.closed || m.failed {
		return errClosed
	}
	defer func() {
		if err != nil {
			m.failed = true
		}
	}()
	if len(body) < 69 || binary.LittleEndian.Uint16(body) != 1 || binary.LittleEndian.Uint16(body[2:]) != 69 {
		return errMedia
	}
	ext := uint64(binary.LittleEndian.Uint32(body[4:]))
	size := uint64(binary.LittleEndian.Uint32(body[8:]))
	if ext > 4096 || size == 0 || size > 8<<20 || 69+ext+size != uint64(len(body)) {
		return errMedia
	}
	kind := body[40]
	stamp := binary.LittleEndian.Uint64(body[41:])
	composition := uint64(binary.LittleEndian.Uint32(body[57:]))
	if composition >= 1<<31 || stamp > ^uint64(0)-composition {
		return errClock
	}
	payload := body[69+ext:]
	switch kind {
	case 'I', 'P', 'B':
		err = m.video(stamp, composition, payload)
	case 'A':
		err = m.audio(stamp, payload)
	default:
		return errMedia
	}
	if err != nil {
		return err
	}
	if e := m.output.Flush(); e != nil {
		return errOutput
	}
	return nil
}

// Finish seals the mux. No buffered incomplete access units are emitted.
func (m *Mux) Finish() error {
	if m.closed {
		return errClosed
	}
	m.closed = true
	m.pending = nil
	if m.failed {
		return errMedia
	}
	if !m.started {
		return errStart
	}
	if e := m.output.Flush(); e != nil {
		m.failed = true
		return errOutput
	}
	return nil
}

func scale(delta uint64) (uint64, error) {
	// 100 ns -> 90 kHz, rounded to nearest, ties to even.
	q, r := delta/1000, delta%1000
	if q > (^uint64(0)-10)/9 {
		return 0, errClock
	}
	v := q*9 + r*9/1000
	rem := r * 9 % 1000
	if rem > 500 || rem == 500 && v&1 != 0 {
		v++
	}
	return v, nil
}
func (m *Mux) clock(t uint64) (uint64, error) {
	if t >= m.origin {
		v, e := scale(t - m.origin)
		if e != nil || v > ^uint64(0)-90000 {
			return 0, errClock
		}
		return v + 90000, nil
	}
	v, e := scale(m.origin - t)
	if e != nil || v > 90000 {
		return 0, errClock
	}
	return 90000 - v, nil
}

func (m *Mux) video(stamp, composition uint64, payload []byte) error {
	info, e := m.inspectVideo(payload)
	if e != nil {
		return e
	}
	if !info.picture {
		if m.started {
			return errCodec
		}
		return m.preroll(stamp, len(payload))
	}
	if !m.started {
		if !info.idr || !info.ready {
			return m.preroll(stamp, len(payload))
		}
		m.origin = stamp
		if m.haveAudio && m.audioOrigin < m.origin {
			m.origin = m.audioOrigin
		}
		d, e := m.clock(stamp)
		if e != nil {
			return e
		}
		p, e := m.clock(stamp + composition)
		if e != nil || p < d || p-d >= 1<<32 {
			return errClock
		}
		if e = m.order.accept(info, p); e != nil {
			return e
		}
		if e = m.ts.tables(); e != nil {
			return e
		}
		m.started = true
		m.height = int(info.seq.Height)
		m.activeSPS = info.spsNAL
		m.lastTable = d
		if e = m.writeVideo(d, p, info.prefix, payload[info.consumed:]); e != nil {
			return e
		}
		m.lastDTS = d
		for _, a := range m.pending {
			if e = m.writeAudio(a); e != nil {
				return e
			}
		}
		m.pending = nil
		m.pendingBytes = 0
		return nil
	}
	if !info.ready || int(info.seq.Height) != m.height || !bytes.Equal(m.activeSPS, info.spsNAL) {
		return errCodec
	}
	d, e := m.clock(stamp)
	if e != nil || d <= m.lastDTS {
		return errClock
	}
	p, e := m.clock(stamp + composition)
	if e != nil || p < d || p-d >= 1<<32 {
		return errClock
	}
	if e = m.order.accept(info, p); e != nil {
		return e
	}
	if e = m.writeVideo(d, p, info.prefix, payload); e != nil {
		return e
	}
	m.lastDTS = d
	return nil
}

func (m *Mux) preroll(stamp uint64, size int) error {
	if !m.havePreroll {
		m.prerollTime = stamp
		m.havePreroll = true
	}
	m.prerollFrames++
	m.prerollBytes += size
	delta := stamp
	if delta >= m.prerollTime {
		delta -= m.prerollTime
	} else {
		delta = m.prerollTime - delta
	}
	if m.prerollFrames > 600 || m.prerollBytes > 32<<20 || delta > 100000000 {
		return errStart
	}
	return nil
}

func (m *Mux) writeVideo(d, p uint64, prefix, payload []byte) error {
	last := m.lastPCR
	if last != 0 {
		if d <= last || d-last > 180000 {
			return errClock
		}
		for d-last > 9000 {
			last += 9000
			if e := m.ts.pcrOnly(last); e != nil {
				return e
			}
		}
	}
	if d-m.lastTable >= 45000 {
		if e := m.ts.tables(); e != nil {
			return e
		}
		// A large picture can place the next PCR beyond the reader's
		// lookahead. Sample the transport clock one 90 kHz tick before
		// the PES clock so this boundary is verifiable without reading
		// the whole picture. Never repeat a clock or change PTS/DTS.
		if last != 0 && d-last > 1 {
			if e := m.ts.pcrOnly(d - 1); e != nil {
				return e
			}
		}
		m.lastTable = d
	}
	if e := m.ts.pes(true, p, d, prefix, payload); e != nil {
		return e
	}
	m.lastPCR = d
	return nil
}
