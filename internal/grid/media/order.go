package media

type sliceInfo struct {
	frame, id, lsb         uint32
	bottom, delta0, delta1 int32
	idr, ref               bool
}

type pictureTime struct {
	poc int64
	pts uint64
}

// pictureOrder tracks progressive H.264 picture order to check the Grid
// composition clock against the coded pictures. State is bounded to the
// recent reorder window.
type pictureOrder struct {
	prevMSB, prevLSB       int64
	prevFrame, frameOffset uint32
	prevRef                uint32
	initialized            bool
	times                  []pictureTime
	maxPTS                 uint64
}

func (o *pictureOrder) accept(pic picture, pts uint64) error {
	x, s := pic.slice, pic.seq
	if x.idr {
		if o.initialized && pts <= o.maxPTS {
			return errClock
		}
		o.prevMSB, o.prevLSB = 0, 0
		o.prevFrame, o.frameOffset = 0, 0
		o.times = o.times[:0]
	} else if o.initialized && !s.gaps && x.frame != (o.prevRef+1)%(1<<s.logFrame) {
		return errCodec
	}
	var poc int64
	switch s.pocType {
	case 0:
		max := int64(1) << s.logPOC
		lsb := int64(x.lsb)
		msb := o.prevMSB
		if lsb < o.prevLSB && o.prevLSB-lsb >= max/2 {
			msb += max
		} else if lsb > o.prevLSB && lsb-o.prevLSB > max/2 {
			msb -= max
		}
		poc = msb + lsb
		if bottom := poc + int64(x.bottom); bottom < poc {
			poc = bottom
		}
		if x.ref {
			o.prevMSB, o.prevLSB = msb, lsb
		}
	case 1, 2:
		offset := uint64(o.frameOffset)
		if !x.idr && o.prevFrame > x.frame {
			offset += uint64(1) << s.logFrame
		}
		if offset > 1<<30 {
			return errClock
		}
		frame := int64(offset) + int64(x.frame)
		if s.pocType == 2 {
			if !x.idr {
				poc = 2 * frame
				if !x.ref {
					poc--
				}
			}
		} else {
			if len(s.offsets) == 0 {
				frame = 0
			}
			if !x.ref && frame > 0 {
				frame--
			}
			var expected int64
			if frame > 0 && len(s.offsets) > 0 {
				cycles := (frame - 1) / int64(len(s.offsets))
				index := (frame - 1) % int64(len(s.offsets))
				var sum int64
				for _, v := range s.offsets {
					sum += int64(v)
				}
				expected = cycles * sum
				for i := int64(0); i <= index; i++ {
					expected += int64(s.offsets[i])
				}
			}
			if !x.ref {
				expected += int64(s.offsetNonRef)
			}
			poc = expected + int64(x.delta0)
			if bottom := poc + int64(s.offsetBottom) + int64(x.delta1); bottom < poc {
				poc = bottom
			}
		}
		o.prevFrame, o.frameOffset = x.frame, uint32(offset)
	default:
		return errCodec
	}
	for _, old := range o.times {
		if poc == old.poc || pts == old.pts || (poc < old.poc && pts > old.pts) || (poc > old.poc && pts < old.pts) {
			return errClock
		}
	}
	if len(o.times) == 64 {
		copy(o.times, o.times[1:])
		o.times = o.times[:63]
	}
	o.times = append(o.times, pictureTime{poc, pts})
	if x.ref {
		o.prevRef = x.frame
	}
	if !o.initialized || pts > o.maxPTS {
		o.maxPTS = pts
	}
	o.initialized = true
	return nil
}
