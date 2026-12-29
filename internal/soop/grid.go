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
	return adapter.Error("grid_access_restricted", "anonymous SOOP Grid requires a public broadcast; choose SOOP Grid (account) for authorized account access")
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
	if len(parts) == 5 && validGridNumber(parts[3]) && len(parts[4]) <= 25 && validLoginID(parts[4]) {
		h, err := strconv.Atoi(parts[2])
		if p, ok := gridMode(parts[1], h); ok && err == nil && strconv.Itoa(h) == parts[2] {
			ch := ChannelInput{LoginID: parts[4], BroadcastNo: parts[3], Transport: gridAccountMode}
			switch {
			case parts[0] == "grid1":
				ch.Transport = "grid"
			case parts[0] == "grid2":
			case strings.HasPrefix(parts[0], "grid2p") && validRevision(parts[0][6:]):
				ch.gridSlot = parts[0][6:]
			default:
				return ChannelInput{}, gridProfile{}, adapter.Error("invalid_media_metadata", "invalid SOOP Grid access mode")
			}
			return ch, p, nil
		}
	}
	return ChannelInput{}, gridProfile{}, adapter.Error("invalid_media_metadata", "invalid SOOP Grid stream reference")
}

func (a *Adapter) resolveGrid(ctx context.Context, input ChannelInput, quality string, creds accountCredentials, state []protocol.StateDocument) (string, protocol.ResolveResult, bool, error) {
	live, offline, err := a.lookupGrid(ctx, input, creds, false)
	if err != nil || offline {
		return "", protocol.ResolveResult{}, offline, err
	}
	defer clear(live.ticket)
	info := live.info
	p, err := gridQuality(info.Presets, quality)
	if err != nil {
		return "", protocol.ResolveResult{}, false, err
	}
	md, err := mediaMetadata(info, p.name)
	if err != nil {
		return "", protocol.ResolveResult{}, false, invalidPlatformResponse()
	}
	ref := p.ref(info.LoginID, info.BroadcastNo)
	var mutations []protocol.StateMutation
	if input.Transport == gridAccountMode {
		mode := "grid2"
		if info.PasswordNeeded {
			var revision string
			revision, mutations, err = bindPassword(state, info.LoginID, creds.username, input.StreamPassword)
			if err != nil {
				return "", protocol.ResolveResult{}, false, err
			}
			mode += "p" + revision
		} else if input.StreamPassword != "" {
			return "", protocol.ResolveResult{}, false, adapter.Error("invalid_input", "this SOOP broadcast does not require a broadcast password")
		}
		ref = mode + strings.TrimPrefix(ref, "grid1")
	}
	media := protocol.MediaSource{Type: "mpegts", StreamRef: ref, SessionRef: sessionRef(info.LoginID, info.BroadcastNo), Metadata: md}
	return info.Title, protocol.ResolveResult{Media: media, State: mutations}, false, nil
}

func (a *Adapter) gridMetadata(ctx context.Context, params protocol.MetadataParams) (protocol.MetadataResult, error) {
	current := params.Current
	ch, p, err := parseGridRef(current.StreamRef)
	if err != nil {
		return protocol.MetadataResult{}, err
	}
	md, err := decodeSourceMetadata(current.Metadata)
	if err != nil || md.Channel != ch.LoginID || md.BNO != ch.BroadcastNo || md.Quality != p.name || current.SessionRef != sessionRef(ch.LoginID, ch.BroadcastNo) {
		return protocol.MetadataResult{}, adapter.Error("invalid_media_metadata", "SOOP Grid session does not match its source")
	}
	creds, _, err := resolveOptions(params.Configuration, params.Secrets)
	if err != nil {
		return protocol.MetadataResult{}, err
	}
	live, offline, err := a.lookupGrid(ctx, ch, creds, false)
	if err != nil {
		return protocol.MetadataResult{}, err
	}
	defer clear(live.ticket)
	if offline || live.info.Title == "" || live.info.PasswordNeeded != (ch.gridSlot != "") {
		return protocol.MetadataResult{}, platformFailure()
	}
	return protocol.MetadataResult{Metadata: protocol.StreamMetadata{Title: &live.info.Title}}, nil
}

func (a *Adapter) OpenMediaStream(ctx context.Context, params protocol.MediaOpenParams) (io.ReadCloser, error) {
	if params.Type != "mpegts" || params.Resource != nil {
		return nil, adapter.Error("unsupported_media", "expected a SOOP Grid stream")
	}
	ch, p, err := parseGridRef(params.StreamRef)
	if err != nil {
		return nil, err
	}
	creds, _, err := resolveOptions(params.Configuration, params.Secrets)
	if err != nil {
		return nil, err
	}
	if ch.gridSlot != "" {
		saved, ok := savedPassword(params.State, ch.LoginID, creds.username)
		if !ok || saved.Revision != ch.gridSlot {
			return nil, adapter.Error("stream_password_required", "SOOP channel password settings changed; resolve the channel again")
		}
		ch.StreamPassword = saved.Password
	}
	live, offline, err := a.lookupGrid(ctx, ch, creds, true)
	if err != nil {
		return nil, err
	}
	defer clear(live.ticket)
	if offline {
		return nil, adapter.Error("channel_offline", "SOOP channel is offline")
	}
	if live.info.PasswordNeeded != (ch.StreamPassword != "") {
		return nil, adapter.Error("stream_password_required", "SOOP channel protection changed; resolve the channel again")
	}
	current, err := gridQuality(live.info.Presets, p.name)
	if err != nil || current != p {
		return nil, adapter.Error("grid_quality_changed", "SOOP Grid quality changed, resolve again")
	}
	live.session.Quality, live.session.Height = p.code, p.height
	if ch.Transport == "grid" {
		live.cookie, live.ticket, err = a.client.watchGrid(ctx, live.info, &live.session)
		if err != nil {
			return nil, err
		}
	}
	return grid.Open(ctx, live.session, live.cookie, live.ticket, ch.StreamPassword)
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
