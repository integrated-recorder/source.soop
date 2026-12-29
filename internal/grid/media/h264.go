package media

import "bytes"

type picture struct {
	picture, idr, ready bool
	prefix              []byte
	consumed            int
	spsNAL              []byte
	slice               sliceInfo
	seq                 spsInfo
}

// nalUnits returns views into one Annex-B access unit. Bound the number of
// units and reject bytes before the first start code.
func nalUnits(data []byte) ([][]byte, error) {
	var units [][]byte
	start := -1
	for i := 0; i+2 < len(data); {
		size := 0
		if i+3 < len(data) && bytes.Equal(data[i:i+4], []byte{0, 0, 0, 1}) {
			size = 4
		} else if data[i] == 0 && data[i+1] == 0 && data[i+2] == 1 {
			size = 3
		}
		if size == 0 {
			i++
			continue
		}
		if start < 0 {
			for _, v := range data[:i] {
				if v != 0 {
					return nil, errCodec
				}
			}
		} else {
			if start == i || len(units) >= 256 {
				return nil, errCodec
			}
			units = append(units, data[start:i])
		}
		start = i + size
		i = start
	}
	if start < 0 || start >= len(data) || len(units) >= 256 {
		return nil, errCodec
	}
	return append(units, data[start:]), nil
}

// rbspBits reads the bounded syntax prefix needed to identify parameter sets
// and slice references. Full SPS syntax is checked separately by parseSPS.
func rbspBits(nal []byte) (*bits, error) {
	if len(nal) < 2 {
		return nil, errCodec
	}
	limit := len(nal)
	if limit > 512 {
		limit = 512
	}
	b := make([]byte, 0, limit)
	zeros := 0
	for _, v := range nal[1:limit] {
		if zeros >= 2 && v == 3 {
			zeros = 0
			continue
		}
		b = append(b, v)
		if v == 0 {
			zeros++
		} else {
			zeros = 0
		}
	}
	return &bits{b: b}, nil
}
func (m *Mux) inspectVideo(payload []byte) (picture, error) {
	var out picture
	units, e := nalUnits(payload)
	if e != nil {
		return out, e
	}
	inSPS := make(map[uint32]bool)
	inPPS := make(map[uint32]bool)
	var active uint32
	var haveSlice bool
	for i, nal := range units {
		if len(nal) == 0 || nal[0]&0x80 != 0 {
			return out, errCodec
		}
		kind := nal[0] & 31
		if haveSlice && (kind == 6 || kind == 7 || kind == 8 || kind == 9) {
			return out, errCodec
		}
		switch kind {
		case 9:
			// An access unit can have only one delimiter at the front.
			if i != 0 || len(nal) < 2 {
				return out, errCodec
			}
		case 7:
			if haveSlice || len(nal) > 4096 {
				return out, errCodec
			}
			seq, e := parseSPS(nal[1:])
			if e != nil {
				return out, errCodec
			}
			r, e := rbspBits(nal)
			if e != nil {
				return out, e
			}
			r.get(24)
			id := r.ue()
			if r.err != nil || id > 31 {
				return out, errCodec
			}
			if old, ok := m.sps[id]; ok && !bytes.Equal(old.nal, nal) {
				return out, errCodec
			}
			m.sps[id] = sequence{bytes.Clone(nal), seq}
			inSPS[id] = true
		case 8:
			if haveSlice || len(nal) > 4096 {
				return out, errCodec
			}
			r, e := rbspBits(nal)
			if e != nil {
				return out, e
			}
			id, sps := r.ue(), r.ue()
			if r.err != nil || id > 255 || sps > 31 {
				return out, errCodec
			}
			if old, ok := m.pps[id]; ok && (old.sps != sps || !bytes.Equal(old.nal, nal)) {
				return out, errCodec
			}
			r.get(1) // entropy_coding_mode_flag
			bottom := r.get(1) != 0
			if r.err != nil || r.ue() != 0 {
				return out, errCodec
			} // slice groups unsupported
			l0, l1 := r.ue(), r.ue()
			r.get(1)
			weighted := r.get(2)
			qp, qs, chroma := r.se(), r.se(), r.se()
			r.get(3)
			if r.err != nil || l0 > 31 || l1 > 31 || weighted > 2 || qp < -62 || qp > 25 || qs < -26 || qs > 25 || chroma < -12 || chroma > 12 {
				return out, errCodec
			}
			m.pps[id] = parameter{sps: sps, nal: bytes.Clone(nal), bottom: bottom}
			inPPS[id] = true
		case 1, 5:
			r, e := rbspBits(nal)
			if e != nil {
				return out, e
			}
			firstMB, sliceType, pps := r.ue(), r.ue(), r.ue()
			if r.err != nil || sliceType > 9 || sliceType%5 >= 3 || pps > 255 || (!haveSlice && firstMB != 0) {
				return out, errCodec
			}
			idr := kind == 5
			if idr && (nal[0]&0x60 == 0 || sliceType%5 != 2) {
				return out, errCodec
			}
			if haveSlice && (active != pps || out.idr != idr) {
				return out, errCodec
			}
			haveSlice = true
			active = pps
			out.picture, out.idr = true, idr
		case 2, 3, 4, 19, 20, 21, 0:
			return out, errCodec
		}
	}
	if !haveSlice {
		return out, nil
	}
	pps, ok := m.pps[active]
	if !ok {
		return out, nil
	}
	sps, ok := m.sps[pps.sps]
	if !ok {
		return out, nil
	}
	out.ready = true
	out.seq = sps.info
	out.spsNAL = sps.nal
	var first bool
	for _, nal := range units {
		kind := nal[0] & 31
		if kind != 1 && kind != 5 {
			continue
		}
		r, e := rbspBits(nal)
		if e != nil {
			return out, e
		}
		mb := r.ue()
		r.ue()
		r.ue()
		x := sliceInfo{idr: kind == 5, ref: nal[0]&0x60 != 0}
		x.frame = r.get(int(sps.info.logFrame))
		if x.idr {
			x.id = r.ue()
			if x.id > 65535 {
				return out, errCodec
			}
		}
		switch sps.info.pocType {
		case 0:
			x.lsb = r.get(int(sps.info.logPOC))
			if pps.bottom {
				x.bottom = r.se()
			}
		case 1:
			if !sps.info.deltaZero {
				x.delta0 = r.se()
				if pps.bottom {
					x.delta1 = r.se()
				}
			}
		}
		if r.err != nil || (x.idr && x.frame != 0) {
			return out, errCodec
		}
		if first && (x != out.slice || mb == 0) {
			return out, errCodec
		}
		if !first {
			out.slice = x
			first = true
		}
	}
	// A Grid message already defines the access-unit boundary. TS consumers
	// including Chrome's native HLS demuxer need it in the elementary stream.
	// Preserve any supplied delimiter and every original coded NAL.
	insertSets := !m.started && out.idr && (!inSPS[pps.sps] || !inPPS[active])
	if units[0][0]&31 != 9 {
		out.prefix = []byte{0, 0, 0, 1, 9, 0xf0} // primary_pic_type 7
	} else if insertSets {
		out.consumed = bytes.IndexByte(payload, 1) + 1 + len(units[0])
		out.prefix = bytes.Clone(payload[:out.consumed])
	}
	if insertSets {
		out.prefix = append(out.prefix, 0, 0, 0, 1)
		out.prefix = append(out.prefix, sps.nal...)
		out.prefix = append(out.prefix, 0, 0, 0, 1)
		out.prefix = append(out.prefix, pps.nal...)
	}
	return out, nil
}
