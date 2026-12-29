package media

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"testing"
)

func body(kind byte, ts, composition uint64, payload []byte) []byte {
	b := make([]byte, 69+len(payload))
	binary.LittleEndian.PutUint16(b, 1)
	binary.LittleEndian.PutUint16(b[2:], 69)
	binary.LittleEndian.PutUint32(b[8:], uint32(len(payload)))
	b[40] = kind
	binary.LittleEndian.PutUint64(b[41:], ts)
	binary.LittleEndian.PutUint32(b[57:], uint32(composition))
	copy(b[69:], payload)
	return b
}

func TestInvalidAndClosed(t *testing.T) {
	var output bytes.Buffer
	m := NewMux(&output)
	if e := m.Add([]byte{1}); !errors.Is(e, errMedia) {
		t.Fatal(e)
	}
	if m.Started() || output.Len() != 0 {
		t.Fatal("invalid input emitted")
	}
	if e := m.Add(nil); !errors.Is(e, errClosed) {
		t.Fatal(e)
	}
	m = NewMux(&output)
	if e := m.Finish(); !errors.Is(e, errStart) {
		t.Fatal(e)
	}
	if e := m.Finish(); !errors.Is(e, errClosed) {
		t.Fatal(e)
	}
}

func TestADTSValidation(t *testing.T) {
	// AAC-LC, 48 kHz, stereo, one raw block with a one-byte payload.
	frame := []byte{0xff, 0xf1, 0x4c, 0x80, 0x01, 0x1f, 0xfc, 0x55}
	a, e := parseADTS(append(append([]byte{}, frame...), frame...))
	if e != nil || a.rate != 48000 || len(a.frames) != 2 {
		t.Fatalf("%+v %v", a, e)
	}
	for _, bad := range [][]byte{frame[:7], append(append([]byte{}, frame...), 0), {0xff, 0xf1, 0x4c, 0x80, 0x01, 0x1f, 0xfd, 0x55}} {
		if _, e = parseADTS(bad); e == nil {
			t.Fatal("accepted malformed ADTS")
		}
	}
}

type pesUnit struct {
	order    int
	kind     byte
	dts, pts uint64
	data     []byte
}

func readStamp(b []byte) uint64 {
	return uint64((b[0]>>1)&7)<<30 | uint64(b[1])<<22 | uint64(b[2]>>1)<<15 | uint64(b[3])<<7 | uint64(b[4]>>1)
}
func readFixture(t *testing.T, data []byte) []pesUnit {
	t.Helper()
	if len(data)%188 != 0 {
		t.Fatal("invalid TS length")
	}
	type buf struct {
		order int
		b     []byte
	}
	pending := map[uint16]*buf{}
	var out []pesUnit
	finish := func(pid uint16) {
		b := pending[pid]
		if b == nil {
			return
		}
		p := b.b
		if len(p) < 14 || !bytes.Equal(p[:3], []byte{0, 0, 1}) {
			t.Fatal("invalid PES")
		}
		size := int(binary.BigEndian.Uint16(p[4:6]))
		if size != 0 {
			if size+6 > len(p) {
				t.Fatal("truncated PES")
			}
			p = p[:size+6]
		}
		end := 9 + int(p[8])
		if end > len(p) {
			t.Fatal("invalid PES header")
		}
		pts := readStamp(p[9:14])
		dts := pts
		kind := byte('A')
		if pid == 256 {
			kind = 'P'
			if p[7]&0xc0 == 0xc0 {
				dts = readStamp(p[14:19])
			}
			if bytes.Contains(p[end:], []byte{0, 0, 1, 0x65}) {
				kind = 'I'
			}
		}
		out = append(out, pesUnit{b.order, kind, dts, pts, append([]byte(nil), p[end:]...)})
		delete(pending, pid)
	}
	for i := 0; i < len(data); i += 188 {
		p := data[i : i+188]
		if p[0] != 0x47 {
			t.Fatal("sync")
		}
		pid := uint16(p[1]&31)<<8 | uint16(p[2])
		if pid != 256 && pid != 257 {
			continue
		}
		af := (p[3] >> 4) & 3
		if af&1 == 0 {
			continue
		}
		off := 4
		if af&2 != 0 {
			off += 1 + int(p[4])
		}
		if off > 188 {
			t.Fatal("adaptation")
		}
		if p[1]&0x40 != 0 {
			finish(pid)
			pending[pid] = &buf{order: i}
		}
		if pending[pid] != nil {
			pending[pid].b = append(pending[pid].b, p[off:]...)
		}
	}
	finish(256)
	finish(257)
	sort.Slice(out, func(i, j int) bool { return out[i].order < out[j].order })
	return out
}
func runTool(t *testing.T, name string, args ...string) []byte {
	t.Helper()
	cmd := exec.Command(name, args...)
	b, e := cmd.Output()
	if e != nil {
		if x, ok := e.(*exec.ExitError); ok {
			t.Fatalf("%s: %v %s", name, e, x.Stderr)
		}
		t.Fatal(e)
	}
	return b
}

// Exercise the mux against locally generated H.264 with B pictures and AAC.
// No network or external media is used.
func TestSyntheticPlayback(t *testing.T) {
	for _, tool := range []string{"ffmpeg", "ffprobe"} {
		if _, e := exec.LookPath(tool); e != nil {
			t.Skip(tool + " unavailable")
		}
	}
	encoders := runTool(t, "ffmpeg", "-hide_banner", "-encoders")
	if !bytes.Contains(encoders, []byte("libx264")) || !bytes.Contains(encoders, []byte(" aac ")) {
		t.Skip("required synthetic encoders unavailable")
	}
	dir := t.TempDir()
	input, output := filepath.Join(dir, "input.ts"), filepath.Join(dir, "output.ts")
	runTool(t, "ffmpeg", "-hide_banner", "-loglevel", "error", "-f", "lavfi", "-i", "testsrc2=size=320x180:rate=30", "-f", "lavfi", "-i", "sine=frequency=440:sample_rate=48000", "-t", "5", "-c:v", "libx264", "-preset", "veryfast", "-x264-params", "keyint=30:min-keyint=30:scenecut=0:bframes=2:repeat-headers=1", "-c:a", "aac", "-f", "mpegts", input)
	data, e := os.ReadFile(input)
	if e != nil {
		t.Fatal(e)
	}
	units := readFixture(t, data)
	f, e := os.Create(output)
	if e != nil {
		t.Fatal(e)
	}
	m := NewMux(f)
	var reordered bool
	// Queue the first audio message before the IDR and provide the initial
	// parameter sets in a separate message. Both must survive startup.
	firstAudio := -1
	for i, u := range units {
		if u.kind == 'A' {
			firstAudio = i
			break
		}
	}
	if firstAudio < 0 {
		t.Fatal("no audio fixture")
	}
	a := units[firstAudio]
	if e = m.Add(body('A', a.dts*1000/9, 0, a.data)); e != nil {
		t.Fatal(e)
	}
	if m.Started() || m.VideoHeight() != 0 {
		t.Fatal("started before IDR")
	}
	split := false
	videoUnits := 0
	for i, u := range units {
		if i == firstAudio {
			continue
		}
		// Live SOOP may omit every AUD. Mix messages with/without one
		// to verify insertion and preservation through the same stream.
		if u.kind != 'A' {
			videoUnits++
			if videoUnits%2 == 0 {
				nals, err := nalUnits(u.data)
				if err != nil || nals[0][0]&31 != 9 {
					t.Fatal("fixture has no leading AUD")
				}
				u.data = u.data[bytes.IndexByte(u.data, 1)+1+len(nals[0]):]
			}
		}
		if u.kind != 'A' && !split {
			nals, e := nalUnits(u.data)
			if e != nil {
				t.Fatal(e)
			}
			var params, rest []byte
			for _, n := range nals {
				if n[0]&31 == 7 || n[0]&31 == 8 {
					params = append(params, 0, 0, 0, 1)
					params = append(params, n...)
				} else {
					rest = append(rest, 0, 0, 0, 1)
					rest = append(rest, n...)
				}
			}
			if len(params) == 0 || len(rest) == 0 {
				t.Fatal("missing parameter sets")
			}
			if e = m.Add(body('I', u.dts*1000/9, 0, params)); e != nil {
				t.Fatal(e)
			}
			if m.Started() {
				t.Fatal("started on parameter sets")
			}
			u.data = rest
			split = true
		}
		if u.kind != 'A' && u.pts != u.dts {
			reordered = true
		}
		ts := u.dts * 1000 / 9 // 90 kHz to 100 ns
		comp := (u.pts - u.dts) * 1000 / 9
		if e = m.Add(body(u.kind, ts, comp, u.data)); e != nil {
			t.Fatalf("unit %d kind %c: %v", u.order, u.kind, e)
		}
	}
	if !reordered || !m.Started() || m.VideoHeight() != 180 {
		t.Fatal("fixture did not start with reordered video")
	}
	if e = m.Finish(); e != nil {
		t.Fatal(e)
	}
	if e = f.Close(); e != nil {
		t.Fatal(e)
	}
	outBytes, e := os.ReadFile(output)
	if e != nil {
		t.Fatal(e)
	}
	checkTransport(t, outBytes)
	checkPayloads(t, units, readFixture(t, outBytes))
	runTool(t, "ffmpeg", "-nostdin", "-v", "error", "-xerror", "-i", output, "-map", "0:v:0", "-map", "0:a:0", "-f", "null", "-")
	type packet struct {
		StreamIndex int `json:"stream_index"`
		PTS, DTS    int64
	}
	var probe struct {
		Packets []packet `json:"packets"`
	}
	raw := runTool(t, "ffprobe", "-v", "error", "-show_packets", "-show_entries", "packet=stream_index,pts,dts", "-of", "json", output)
	if e = json.Unmarshal(raw, &probe); e != nil {
		t.Fatal(e)
	}
	counts := map[int]int{}
	last := map[int]int64{}
	reorder := false
	for _, p := range probe.Packets {
		if prev, ok := last[p.StreamIndex]; ok && p.DTS <= prev {
			t.Fatalf("nonmonotonic DTS %+v", p)
		}
		last[p.StreamIndex] = p.DTS
		if p.PTS != p.DTS {
			reorder = true
		}
		counts[p.StreamIndex]++
	}
	if counts[0] != 150 || counts[1] < 200 || !reorder {
		t.Fatalf("unexpected packet counts %v reorder %v", counts, reorder)
	}
}

func checkPayloads(t *testing.T, src, dst []pesUnit) {
	t.Helper()
	// Compare the compressed A/V without depending on PES grouping. The
	// delimiter is transport framing, never part of a coded picture.
	parse := func(units []pesUnit, check bool) ([][]byte, []byte) {
		var video [][]byte
		var audio []byte
		for _, u := range units {
			if u.kind == 'A' {
				audio = append(audio, u.data...)
				continue
			}
			nals, err := nalUnits(u.data)
			if err != nil {
				t.Fatal(err)
			}
			if check && nals[0][0]&31 != 9 {
				t.Fatal("missing leading H.264 AUD")
			}
			for i, n := range nals {
				if n[0]&31 == 9 {
					if i != 0 {
						t.Fatal("duplicate or misplaced H.264 AUD")
					}
					continue
				}
				video = append(video, n)
			}
		}
		return video, audio
	}
	inVideo, inAudio := parse(src, false)
	outVideo, outAudio := parse(dst, true)
	if len(inVideo) != len(outVideo) || !bytes.Equal(inAudio, outAudio) {
		t.Fatal("changed video NAL count or AAC bytes")
	}
	for i, nal := range inVideo {
		if !bytes.Equal(nal, outVideo[i]) {
			t.Fatalf("changed H.264 NAL %d", i)
		}
	}
}

func TestPeriodicTablesBeforeLargeVideoPictures(t *testing.T) {
	var out bytes.Buffer
	m := NewMux(&out)
	if err := m.ts.tables(); err != nil {
		t.Fatal(err)
	}
	m.lastTable = 90000
	// 16 Mbit/s at 30 fps can put more than 64 KiB between two video
	// headers. Exercise only the TS packetizer, using opaque PES payloads.
	payload := bytes.Repeat([]byte{0x55}, 72<<10)
	for i := uint64(0); i <= 31; i++ {
		dts := 90000 + 3000*i
		if err := m.writeVideo(dts, dts, nil, payload); err != nil {
			t.Fatal(err)
		}
	}
	if err := m.output.Flush(); err != nil {
		t.Fatal(err)
	}
	data := out.Bytes()
	checkTransport(t, data)
	// Core v0.2.6 validates two increasing PCR samples within its
	// bounded lookahead before it splits at a repeated PAT.
	const lookahead = 64 << 10
	for off := 188; off+lookahead <= len(data); off += 188 {
		if data[off+1]&0x5f != 0x40 || data[off+2] != 0 {
			continue
		}
		clocks := 0
		for pos := off; pos+188 <= off+lookahead; pos += 188 {
			p := data[pos : pos+188]
			if p[1]&31 == 1 && p[2] == 0 && p[3]&0x20 != 0 && p[4] >= 7 && p[5]&0x10 != 0 {
				clocks++
			}
		}
		if clocks < 2 {
			t.Fatalf("periodic PAT at %d only exposes %d PCR samples", off, clocks)
		}
	}
	units := readFixture(t, data)
	if len(units) != 32 {
		t.Fatal("unexpected picture count")
	}
	for i, u := range units {
		if u.dts != 90000+uint64(i)*3000 || u.pts != u.dts || !bytes.Equal(u.data, payload) {
			t.Fatalf("changed picture or timestamp at index %d", i)
		}
	}
}

func TestPictureOrder(t *testing.T) {
	seq := spsInfo{logFrame: 4, pocType: 0, logPOC: 4}
	mk := func(frame, lsb uint32, idr, ref bool) picture {
		return picture{seq: seq, slice: sliceInfo{frame: frame, lsb: lsb, idr: idr, ref: ref}}
	}
	var o pictureOrder
	for _, p := range []struct {
		pic picture
		pts uint64
	}{
		{mk(0, 0, true, true), 90000},
		{mk(1, 6, false, true), 99000},
		{mk(2, 2, false, false), 93000},
		{mk(2, 4, false, false), 96000},
	} {
		if e := o.accept(p.pic, p.pts); e != nil {
			t.Fatal(e)
		}
	}
	if e := o.accept(mk(2, 2, false, false), 100000); !errors.Is(e, errClock) {
		t.Fatal("accepted conflicting picture order", e)
	}
	if e := o.accept(mk(4, 8, false, true), 102000); !errors.Is(e, errCodec) {
		t.Fatal("accepted frame gap", e)
	}
}

func checkTransport(t *testing.T, data []byte) {
	t.Helper()
	if len(data)%188 != 0 {
		t.Fatal("partial TS")
	}
	cc := map[uint16]byte{}
	var lastPCR uint64
	var havePCR bool
	var pats int
	for i := 0; i < len(data); i += 188 {
		p := data[i : i+188]
		if p[0] != 0x47 || p[1]&0x80 != 0 || p[3]&0xc0 != 0 {
			t.Fatal("invalid TS header")
		}
		pid := uint16(p[1]&31)<<8 | uint16(p[2])
		af := (p[3] >> 4) & 3
		counter := p[3] & 15
		if af&1 != 0 {
			if old, ok := cc[pid]; ok && counter != (old+1)&15 {
				t.Fatal("continuity", pid, counter, old)
			}
			cc[pid] = counter
		}
		pos := 4
		if af&2 != 0 {
			pos += 1 + int(p[4])
			if pos > 188 {
				t.Fatal("adaptation length")
			}
			if p[4] >= 7 && p[5]&0x10 != 0 {
				v := uint64(p[6])<<25 | uint64(p[7])<<17 | uint64(p[8])<<9 | uint64(p[9])<<1 | uint64(p[10]>>7)
				if havePCR && (v <= lastPCR || v-lastPCR > 9000) {
					t.Fatal("PCR cadence", v, lastPCR)
				}
				lastPCR, havePCR = v, true
			}
		}
		if (pid == 0 || pid == 0x1000) && p[1]&0x40 != 0 {
			if pos >= 188 {
				t.Fatal("missing PSI")
			}
			pos += 1 + int(p[pos])
			if pos+3 > 188 {
				t.Fatal("PSI header")
			}
			n := 3 + (int(p[pos+1]&15)<<8 | int(p[pos+2]))
			if pos+n > 188 || crcMPEG(p[pos:pos+n]) != 0 {
				t.Fatal("PSI CRC")
			}
			if pid == 0 {
				pats++
			}
		}
	}
	if !havePCR || pats < 3 {
		t.Fatal("missing periodic clock or tables")
	}
}
