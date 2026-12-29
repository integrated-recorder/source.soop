package media

// MPEG-TS packetization for Annex-B H.264 and ADTS AAC.
// PES timestamps come from the Grid media header's 100 ns clock; compressed
// payload bytes are copied unchanged. A playable export starts at SPS + IDR;
// timestamp and payload handling are performed by Mux.
import (
	"encoding/binary"

	"io"
)

type transport struct {
	w  io.Writer
	cc map[uint16]byte
}

func newTransport(w io.Writer) *transport { return &transport{w: w, cc: make(map[uint16]byte)} }
func crcMPEG(b []byte) uint32 {
	crc := uint32(0xffffffff)
	for _, v := range b {
		crc ^= uint32(v) << 24
		for i := 0; i < 8; i++ {
			if crc&0x80000000 != 0 {
				crc = crc<<1 ^ 0x04c11db7
			} else {
				crc <<= 1
			}
		}
	}
	return crc
}
func (m *transport) section(pid uint16, data []byte) error {
	b := append([]byte(nil), data...)
	var sum [4]byte
	binary.BigEndian.PutUint32(sum[:], crcMPEG(b))
	b = append(b, sum[:]...)
	b = append([]byte{0}, b...)
	return m.packetize(pid, b, true, nil)
}
func (m *transport) tables() error {
	if e := m.section(0, []byte{0, 0xb0, 0x0d, 0, 1, 0xc1, 0, 0, 0, 1, 0xf0, 0}); e != nil {
		return e
	}
	return m.section(0x1000, []byte{2, 0xb0, 0x17, 0, 1, 0xc1, 0, 0, 0xe1, 0, 0xf0, 0, 0x1b, 0xe1, 0, 0xf0, 0, 0x0f, 0xe1, 1, 0xf0, 0})
}
func (m *transport) packetize(pid uint16, data []byte, start bool, pcr *uint64) error {
	for len(data) > 0 {
		var b [188]byte
		for i := range b {
			b[i] = 0xff
		}
		b[0] = 0x47
		b[1] = byte(pid>>8) & 0x1f
		if start {
			b[1] |= 0x40
		}
		b[2] = byte(pid)
		b[3] = 0x10 | m.cc[pid]
		m.cc[pid] = (m.cc[pid] + 1) & 15
		capacity := 184
		adapt := 0
		if pcr != nil {
			capacity = 176
			adapt = 8
		}
		n := len(data)
		if n > capacity {
			n = capacity
		}
		if n < capacity {
			adapt = 184 - n
		}
		pos := 4
		if adapt > 0 {
			b[3] |= 0x20
			b[pos] = byte(adapt - 1)
			if adapt >= 2 {
				b[pos+1] = 0
			}
			if pcr != nil {
				b[pos+1] = 0x10
				v := *pcr & ((1 << 33) - 1)
				b[pos+2] = byte(v >> 25)
				b[pos+3] = byte(v >> 17)
				b[pos+4] = byte(v >> 9)
				b[pos+5] = byte(v >> 1)
				b[pos+6] = byte(v<<7) | 0x7e
				b[pos+7] = 0
			}
			pos += adapt
		}
		copy(b[pos:], data[:n])
		if n, e := m.w.Write(b[:]); e != nil || n != len(b) {
			return errOutput
		}
		data = data[n:]
		start = false
		pcr = nil
	}
	return nil
}
func timestampBytes(v uint64, prefix byte) [5]byte {
	v &= (1 << 33) - 1
	return [5]byte{prefix<<4 | byte((v>>29)&0x0e) | 1, byte(v >> 22), byte(v>>14)&0xfe | 1, byte(v >> 7), byte(v<<1) | 1}
}

// Adaptation-only packets retain the previous payload continuity counter.
func (m *transport) pcrOnly(v uint64) error {
	var b [188]byte
	for i := range b {
		b[i] = 0xff
	}
	b[0], b[1], b[2] = 0x47, 1, 0
	b[3] = 0x20 | ((m.cc[0x100] + 15) & 15)
	b[4], b[5] = 183, 0x10
	v &= (1 << 33) - 1
	b[6], b[7], b[8], b[9], b[10], b[11] = byte(v>>25), byte(v>>17), byte(v>>9), byte(v>>1), byte(v<<7)|0x7e, 0
	if n, e := m.w.Write(b[:]); e != nil || n != len(b) {
		return errOutput
	}
	return nil
}
func (m *transport) pes(video bool, pts, dts uint64, prefix, payload []byte) error {
	var h []byte
	pid := uint16(0x100)
	var pcr *uint64
	if video {
		h = []byte{0, 0, 1, 0xe0, 0, 0, 0x80, 0xc0, 10}
		p, d := timestampBytes(pts, 3), timestampBytes(dts, 1)
		h = append(h, p[:]...)
		h = append(h, d[:]...)
		pcr = &dts
	} else {
		pid = 0x101
		length := len(payload) + 8
		if length > 65535 {
			return errMedia
		}
		h = []byte{0, 0, 1, 0xc0, byte(length >> 8), byte(length), 0x80, 0x80, 5}
		p := timestampBytes(pts, 2)
		h = append(h, p[:]...)
	}
	h = append(h, prefix...)
	h = append(h, payload...)
	return m.packetize(pid, h, true, pcr)
}
