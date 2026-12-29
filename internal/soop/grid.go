package soop

import (
	"context"
	"encoding/json"
	"io"
	"strconv"
	"strings"

	"github.com/integrated-recorder/adapter-sdk-go/adapter"
	"github.com/integrated-recorder/adapter-sdk-go/protocol"
	"github.com/integrated-recorder/source.soop/internal/grid"
)

var _ adapter.MediaStreamProvider = (*Adapter)(nil)

// Grid sessions survive the handoff from Control to Engine by describing
// *what* to open. All routing, access checks and tickets are acquired anew.
type gridProfile struct {
	name   string
	code   uint32
	height int
}

func validGridNumber(s string) bool {
	n, err := strconv.ParseUint(s, 10, 32)
	return err == nil && n != 0 && strconv.FormatUint(n, 10) == s
}

func gridRestricted() error {
	return adapter.Error("grid_access_restricted", "SOOP Grid requires a public broadcast without a password or account")
}

func gridMode(name string, h int) (gridProfile, bool) {
	p := gridProfile{name: name, height: h}
	switch {
	case name == "original" && h >= 144 && h <= 4320:
		p.code = 1
	case name == "hd8k" && h == 1080:
		p.code = 32
	case name == "hd4k" && h == 720:
		p.code = 2
	case name == "hd" && h == 540:
		p.code = 4
	case name == "sd" && h == 360:
		p.code = 8
	default:
		return gridProfile{}, false
	}
	return p, true
}

// A preset is only an availability hint. The stream's SPS is checked
// independently before the first byte can reach the Recorder.
func gridQuality(presets []preset, quality string) (gridProfile, error) {
	var orig gridProfile
	var options []gridProfile
	for _, p := range presets {
		label := strings.ToLower(p.Label)
		if !strings.HasSuffix(label, "p") {
			continue
		}
		h, err := strconv.Atoi(strings.TrimSuffix(label, "p"))
		if err != nil || strconv.Itoa(h)+"p" != label {
			continue
		}
		profile, ok := gridMode(p.Name, h)
		if !ok {
			continue
		}
		if profile.code == 1 {
			if orig.code != 0 && orig != profile {
				return gridProfile{}, invalidPlatformResponse()
			}
			orig = profile
		} else {
			options = append(options, profile)
		}
	}
	if orig.code == 0 {
		return gridProfile{}, invalidPlatformResponse()
	}
	match := func(p gridProfile) bool {
		return strings.EqualFold(quality, p.name) || strings.EqualFold(quality, strconv.Itoa(p.height)+"p")
	}
	if strings.EqualFold(quality, "best") || match(orig) {
		return orig, nil
	}
	lowest := orig
	for _, p := range options {
		if p.height >= orig.height || p.code == 32 && orig.height != 1440 {
			continue
		}
		if match(p) {
			return p, nil
		}
		if p.height < lowest.height {
			lowest = p
		}
	}
	if strings.EqualFold(quality, "worst") {
		return lowest, nil
	}
	return gridProfile{}, adapter.Error("invalid_configuration", "requested SOOP Grid quality is unavailable")
}

func (p gridProfile) ref(id, bno string) string {
	return "grid1." + p.name + "." + strconv.Itoa(p.height) + "." + bno + "." + id
}

func parseGridRef(ref string) (ChannelInput, gridProfile, error) {
	parts := strings.SplitN(ref, ".", 5)
	if len(parts) == 5 && parts[0] == "grid1" && validGridNumber(parts[3]) && len(parts[4]) <= 25 && validLoginID(parts[4]) {
		h, err := strconv.Atoi(parts[2])
		if p, ok := gridMode(parts[1], h); ok && err == nil && p.ref(parts[4], parts[3]) == ref {
			return ChannelInput{LoginID: parts[4], BroadcastNo: parts[3], Transport: "grid"}, p, nil
		}
	}
	return ChannelInput{}, gridProfile{}, adapter.Error("invalid_media_metadata", "invalid SOOP Grid stream reference")
}

func (a *Adapter) resolveGrid(ctx context.Context, input ChannelInput, quality string) (liveInfo, protocol.MediaSource, bool, error) {
	info, _, offline, err := a.client.gridInfo(ctx, input)
	if err != nil || offline {
		return liveInfo{}, protocol.MediaSource{}, offline, err
	}
	p, err := gridQuality(info.Presets, quality)
	if err != nil {
		return liveInfo{}, protocol.MediaSource{}, false, err
	}
	md, err := mediaMetadata(info, p.name)
	if err != nil {
		return liveInfo{}, protocol.MediaSource{}, false, invalidPlatformResponse()
	}
	return info, protocol.MediaSource{Type: "mpegts", StreamRef: p.ref(info.LoginID, info.BroadcastNo), SessionRef: sessionRef(info.LoginID, info.BroadcastNo), Metadata: md}, false, nil
}

func (a *Adapter) gridMetadata(ctx context.Context, current protocol.MediaSource) (protocol.MetadataResult, error) {
	ch, p, err := parseGridRef(current.StreamRef)
	if err != nil {
		return protocol.MetadataResult{}, err
	}
	md, err := decodeSourceMetadata(current.Metadata)
	if err != nil || md.Channel != ch.LoginID || md.BNO != ch.BroadcastNo || md.Quality != p.name || current.SessionRef != sessionRef(ch.LoginID, ch.BroadcastNo) {
		return protocol.MetadataResult{}, adapter.Error("invalid_media_metadata", "SOOP Grid session does not match its source")
	}
	info, _, offline, err := a.client.gridInfo(ctx, ch)
	if err != nil {
		return protocol.MetadataResult{}, err
	}
	if offline || info.Title == "" {
		return protocol.MetadataResult{}, platformFailure()
	}
	return protocol.MetadataResult{Metadata: protocol.StreamMetadata{Title: &info.Title}}, nil
}

func (a *Adapter) OpenMediaStream(ctx context.Context, params protocol.MediaOpenParams) (io.ReadCloser, error) {
	if params.Type != "mpegts" || params.Resource != nil {
		return nil, adapter.Error("unsupported_media", "expected a SOOP Grid stream")
	}
	ch, p, err := parseGridRef(params.StreamRef)
	if err != nil {
		return nil, err
	}
	info, category, offline, err := a.client.gridInfo(ctx, ch)
	if err != nil {
		return nil, err
	}
	if offline {
		return nil, adapter.Error("channel_offline", "SOOP channel is offline")
	}
	current, err := gridQuality(info.Presets, p.name)
	if err != nil || current != p {
		return nil, adapter.Error("grid_quality_changed", "SOOP Grid quality changed, resolve again")
	}
	n, _ := strconv.ParseUint(info.BroadcastNo, 10, 32)
	s := grid.Session{Channel: info.LoginID, Broadcast: uint32(n), Category: category, Quality: p.code, Height: p.height}
	visitor, ticket, err := a.client.watchGrid(ctx, info, &s)
	if err != nil {
		return nil, err
	}
	return grid.Open(ctx, s, visitor, ticket)
}

func publicGridAllowed(ch map[string]json.RawMessage) bool {
	if stringField(ch, "GRADE") != "0" {
		return false
	}
	for _, k := range []string{"BPWD", "SUBSCRIPTION_ONLY", "ISPAID", "PAID", "BROAD_GRADE"} {
		raw, ok := lookupRaw(ch, k)
		if !ok && k != "BPWD" {
			continue
		}
		if string(raw) == "false" {
			continue
		}
		value, ok := stringValue(raw)
		if !ok || (value != "0" && !strings.EqualFold(value, "N") && !strings.EqualFold(value, "false")) {
			return false
		}
	}
	return true
}
