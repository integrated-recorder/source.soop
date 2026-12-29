package media

var sampleRates = [...]uint64{96000, 88200, 64000, 48000, 44100, 32000, 24000, 22050, 16000, 12000, 11025, 8000, 7350}

type adtsFrame struct{ start, end int }
type adts struct {
	config uint32
	rate   uint64
	frames []adtsFrame
}

func parseADTS(data []byte) (adts, error) {
	var a adts
	if len(data) == 0 || len(data) > 4<<20 {
		return a, errCodec
	}
	for i := 0; i < len(data); {
		if len(a.frames) >= 8192 || len(data)-i < 7 {
			return a, errCodec
		}
		h := data[i : i+7]
		if h[0] != 0xff || h[1]&0xf6 != 0xf0 || h[2]>>6 != 1 || h[6]&3 != 0 {
			return a, errCodec
		}
		index := int((h[2] >> 2) & 15)
		channels := (h[2]&1)<<2 | h[3]>>6
		if index >= len(sampleRates) || channels == 0 {
			return a, errCodec
		}
		config := uint32(h[1]&8)<<16 | uint32(h[2]>>2)<<8 | uint32(channels)
		if len(a.frames) > 0 && a.config != config {
			return a, errCodec
		}
		a.config, a.rate = config, sampleRates[index]
		size := int(h[3]&3)<<11 | int(h[4])<<3 | int(h[5]>>5)
		header := 7
		if h[1]&1 == 0 {
			header = 9
		}
		if size < header+1 || size > len(data)-i {
			return a, errCodec
		}
		a.frames = append(a.frames, adtsFrame{i, i + size})
		i += size
	}
	return a, nil
}

// ratio rounds value * numerator / denominator without overflowing the
// intermediate multiplication.
func ratio(value, numerator, denominator uint64) (uint64, error) {
	q, r := value/denominator, value%denominator
	if q > (^uint64(0)-numerator)/numerator {
		return 0, errClock
	}
	n := q*numerator + r*numerator/denominator
	rem := r * numerator % denominator
	if rem > denominator/2 || (denominator%2 == 0 && rem == denominator/2 && n&1 != 0) {
		n++
	}
	return n, nil
}

func (m *Mux) audio(stamp uint64, data []byte) error {
	parsed, e := parseADTS(data)
	if e != nil {
		return e
	}
	if !m.haveAudio {
		m.haveAudio = true
		m.audioOrigin = stamp
		m.audioConfig = parsed.config
	} else if m.audioConfig != parsed.config {
		return errCodec
	}
	elapsed, e := ratio(m.audioSamples, 10000000, parsed.rate)
	if e != nil {
		return e
	}
	if m.audioOrigin > ^uint64(0)-elapsed {
		return errClock
	}
	expected := m.audioOrigin + elapsed
	delta := stamp
	if stamp >= expected {
		delta = stamp - expected
	} else {
		delta = expected - stamp
	}
	unit := uint64(1024*10000000) / parsed.rate
	if delta >= unit {
		return errClock
	}
	chunk := audioChunk{ts: m.audioSamples, data: data, samples: uint64(len(parsed.frames)) * 1024}
	if m.audioSamples > ^uint64(0)-chunk.samples {
		return errClock
	}
	m.audioSamples += chunk.samples
	if !m.started {
		if len(m.pending) >= 64 || len(data) > 1<<20-m.pendingBytes {
			return errStart
		}
		chunk.data = append([]byte(nil), data...)
		m.pending = append(m.pending, chunk)
		m.pendingBytes += len(data)
		return nil
	}
	return m.writeAudio(chunk)
}

func (m *Mux) writeAudio(chunk audioChunk) error {
	parsed, e := parseADTS(chunk.data)
	if e != nil {
		return e
	}
	base, e := m.clock(m.audioOrigin)
	if e != nil {
		return e
	}
	start := 0
	for start < len(parsed.frames) {
		end := start + 1
		for end < len(parsed.frames) && parsed.frames[end].end-parsed.frames[start].start <= 65527 {
			end++
		}
		offset, e := ratio(chunk.ts+uint64(start)*1024, 90000, parsed.rate)
		if e != nil || base > ^uint64(0)-offset {
			return errClock
		}
		payload := chunk.data[parsed.frames[start].start:parsed.frames[end-1].end]
		if e = m.ts.pes(false, base+offset, 0, nil, payload); e != nil {
			return e
		}
		start = end
	}
	return nil
}
