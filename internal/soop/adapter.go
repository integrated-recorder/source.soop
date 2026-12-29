package soop

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/integrated-recorder/adapter-sdk-go/adapter"
	"github.com/integrated-recorder/adapter-sdk-go/protocol"
)

const version = "0.2.0"

type Adapter struct {
	client  *platformClient
	account gridAccountSession
}

type sourceMetadata struct {
	Channel string `json:"channel"`
	BNO     string `json:"bno"`
	Quality string `json:"quality"`
}

type inputFields struct {
	Channel        string `json:"channel"`
	Transport      string `json:"transport"`
	StreamPassword string `json:"stream_password"`
}

func NewAdapter() *Adapter { return &Adapter{client: newPlatformClient()} }

func newAdapterForTest(client *platformClient) *Adapter { return &Adapter{client: client} }

func (*Adapter) Descriptor() protocol.Descriptor {
	return protocol.Descriptor{
		ID:              "soop",
		Name:            "SOOP Live",
		Version:         version,
		ProtocolVersion: protocol.Version,
		Capabilities: []string{
			protocol.CapabilityResolve,
			protocol.CapabilityWatch,
			protocol.CapabilityMetadata,
			protocol.CapabilityRefresh,
			protocol.CapabilityMediaStream,
		},
		InputSchema: protocol.Schema{Fields: []protocol.Field{
			{Key: "channel", Control: "text", Label: "Channel", Description: "SOOP channel login ID or supported play URL", Required: true},
			{Key: "transport", Control: "select", Label: "Transport", Description: "Grid records continuous H.264/AAC. Select account only to use your configured SOOP login.", Default: json.RawMessage(`"hls"`), Options: []protocol.Option{
				{Value: "hls", Label: "HLS"}, {Value: "grid", Label: "SOOP Grid (MPEG-TS)"},
				{Value: gridAccountMode, Label: "SOOP Grid (account)"},
			}},
			{Key: "stream_password", Control: "secret", Label: "Stream password", Description: "Broadcast password only, for HLS or signed-in Grid. Grid accepts 1–12 printable ASCII characters."},
		}},
		ConfigurationSchema: protocol.Schema{Fields: []protocol.Field{
			{Key: "quality", Control: "text", Label: "Quality", Description: "best, worst, or an exact SOOP preset name or label", Default: json.RawMessage(`"best"`)},
			{Key: "account_username", Control: "secret", Label: "SOOP account username", Description: "Used by SOOP Grid (account) and HLS when login is required."},
			{Key: "account_password", Control: "secret", Label: "SOOP account password", Description: "Used by SOOP Grid (account) and HLS when login is required."},
		}},
		MediaTypes: []string{"hls", "mpegts"},
	}
}

func (a *Adapter) Resolve(ctx context.Context, p protocol.ResolveParams) (protocol.ResolveResult, error) {
	input, err := parseInput(p.Input)
	if err != nil {
		return protocol.ResolveResult{}, err
	}
	credentials, quality, err := resolveOptions(p.Configuration, p.Secrets)
	if err != nil {
		return protocol.ResolveResult{}, err
	}
	if input.Transport == "grid" || input.Transport == gridAccountMode {
		_, result, offline, err := a.resolveGrid(ctx, input, quality, credentials, p.State)
		if offline {
			return protocol.ResolveResult{}, adapter.Error("channel_offline", "SOOP channel is offline")
		}
		return result, err
	}
	info, offline, err := a.client.lookupLive(ctx, input, credentials)
	if err != nil {
		return protocol.ResolveResult{}, err
	}
	if offline {
		return protocol.ResolveResult{}, adapter.Error("channel_offline", "SOOP channel is offline")
	}
	media, _, err := a.mediaFor(ctx, info, quality, input.StreamPassword, credentials)
	if err != nil {
		return protocol.ResolveResult{}, err
	}
	return protocol.ResolveResult{Media: media, State: secretStateMutation(info, input.StreamPassword, credentials)}, nil
}

func (a *Adapter) WatchCheck(ctx context.Context, p protocol.WatchCheckParams) (protocol.WatchCheckResult, error) {
	input, err := parseInput(p.Input)
	if err != nil {
		return protocol.WatchCheckResult{}, err
	}
	credentials, quality, err := resolveOptions(p.Configuration, p.Secrets)
	if err != nil {
		return protocol.WatchCheckResult{}, err
	}
	if input.Transport == "grid" || input.Transport == gridAccountMode {
		title, resolved, offline, err := a.resolveGrid(ctx, input, quality, credentials, p.State)
		if err != nil {
			return protocol.WatchCheckResult{}, err
		}
		if offline {
			return protocol.WatchCheckResult{State: "offline"}, nil
		}
		return protocol.WatchCheckResult{State: "live", SessionRef: resolved.Media.SessionRef, Title: title, Media: &resolved.Media, StateMutations: resolved.State}, nil
	}
	info, offline, err := a.client.lookupLive(ctx, input, credentials)
	if err != nil {
		return protocol.WatchCheckResult{}, err
	}
	if offline {
		return protocol.WatchCheckResult{State: "offline"}, nil
	}
	media, _, err := a.mediaFor(ctx, info, quality, input.StreamPassword, credentials)
	if err != nil {
		return protocol.WatchCheckResult{}, err
	}
	result := protocol.WatchCheckResult{
		State:      "live",
		SessionRef: sessionRef(info.LoginID, info.BroadcastNo),
		Media:      &media,
	}
	if info.Title != "" {
		result.Title = info.Title
	}
	result.StateMutations = secretStateMutation(info, input.StreamPassword, credentials)
	return result, nil
}

func (a *Adapter) Metadata(ctx context.Context, p protocol.MetadataParams) (protocol.MetadataResult, error) {
	if p.Current.Type == "mpegts" {
		return a.gridMetadata(ctx, p)
	}
	if p.Current.Type != "hls" {
		return protocol.MetadataResult{}, adapter.Error("unsupported_media", "metadata is available for HLS and SOOP Grid media")
	}
	metadata, err := decodeSourceMetadata(p.Current.Metadata)
	if err != nil {
		return protocol.MetadataResult{}, err
	}
	credentials, _, err := resolveOptions(p.Configuration, p.Secrets)
	if err != nil {
		return protocol.MetadataResult{}, err
	}
	info, offline, err := a.client.lookupLive(ctx, ChannelInput{LoginID: metadata.Channel, BroadcastNo: metadata.BNO}, credentials)
	if err != nil {
		return protocol.MetadataResult{}, err
	}
	if offline {
		return protocol.MetadataResult{}, platformFailure()
	}
	if info.BroadcastNo != metadata.BNO {
		return protocol.MetadataResult{}, adapter.Error("broadcast_changed", "SOOP broadcast identity changed")
	}
	if info.Title == "" {
		return protocol.MetadataResult{}, platformFailure()
	}
	title := info.Title
	return protocol.MetadataResult{Metadata: protocol.StreamMetadata{Title: &title}}, nil
}

func (a *Adapter) Refresh(ctx context.Context, p protocol.RefreshParams) (protocol.RefreshResult, error) {
	if p.Current.Type != "hls" {
		return protocol.RefreshResult{}, adapter.Error("unsupported_media", "refresh is available for HLS media")
	}
	metadata, err := decodeSourceMetadata(p.Current.Metadata)
	if err != nil {
		return protocol.RefreshResult{}, err
	}
	if p.Current.SessionRef != "" && p.Current.SessionRef != sessionRef(metadata.Channel, metadata.BNO) {
		return protocol.RefreshResult{}, adapter.Error("invalid_media_metadata", "SOOP source identity does not match its session")
	}
	streamPassword, credentials, err := recoverRefreshSecrets(p.State, metadata)
	if err != nil {
		return protocol.RefreshResult{}, err
	}
	info, offline, err := a.client.lookupLive(ctx, ChannelInput{LoginID: metadata.Channel, BroadcastNo: metadata.BNO}, credentials)
	if err != nil {
		if hasErrorCode(err, "authentication_required") && credentials.username == "" {
			return protocol.RefreshResult{}, missingRefreshState()
		}
		return protocol.RefreshResult{}, err
	}
	if offline {
		return protocol.RefreshResult{}, platformFailure()
	}
	if info.BroadcastNo != metadata.BNO {
		return protocol.RefreshResult{}, adapter.Error("broadcast_changed", "SOOP broadcast identity changed")
	}
	if info.PasswordNeeded && streamPassword == "" {
		return protocol.RefreshResult{}, missingRefreshState()
	}
	media, _, err := a.mediaFor(ctx, info, metadata.Quality, streamPassword, credentials)
	if err != nil {
		if hasErrorCode(err, "stream_password_required") {
			return protocol.RefreshResult{}, missingRefreshState()
		}
		return protocol.RefreshResult{}, err
	}
	media.SessionRef = p.Current.SessionRef
	media.RefreshPolicy = p.Current.RefreshPolicy
	return protocol.RefreshResult{Media: media}, nil
}

func (a *Adapter) mediaFor(ctx context.Context, info liveInfo, quality, streamPassword string, credentials accountCredentials) (protocol.MediaSource, string, error) {
	manifestURL, chosenLabel, err := a.client.resolveManifest(ctx, info, quality, streamPassword, credentials)
	if err != nil {
		return protocol.MediaSource{}, "", err
	}
	metadata, err := mediaMetadata(info, chosenLabel)
	if err != nil {
		return protocol.MediaSource{}, "", adapter.Error("internal_error", "SOOP media could not be prepared")
	}
	media := protocol.MediaSource{
		Type:        "hls",
		ManifestURL: manifestURL,
		Headers: map[string]string{
			"Referer":    playerReferer,
			"Origin":     "https://play.sooplive.com",
			"User-Agent": stableUserAgent,
		},
		RequestPolicy: &protocol.RequestPolicy{HeaderForwarding: &protocol.HeaderForwardingPolicy{Mode: protocol.HeaderForwardingSameOrigin}},
		SessionRef:    sessionRef(info.LoginID, info.BroadcastNo),
		Metadata:      metadata,
		ArchivePolicy: &protocol.ArchivePolicy{SourceURI: "sensitive"},
		RefreshPolicy: &protocol.RefreshPolicy{OnHTTPStatus: []int{401, 403}},
	}
	return media, chosenLabel, nil
}

func mediaMetadata(info liveInfo, chosenLabel string) (json.RawMessage, error) {
	metadata, err := json.Marshal(sourceMetadata{Channel: info.LoginID, BNO: info.BroadcastNo, Quality: chosenLabel})
	if err != nil {
		return nil, adapter.Error("internal_error", "SOOP media could not be prepared")
	}
	publicTitle := strings.TrimSpace(info.Title)
	if !validPublicSourceText(publicTitle, 4<<10) {
		publicTitle = ""
	}
	return protocol.WithPublicSourceMetadata(metadata, protocol.PublicSourceMetadata{ChannelID: info.LoginID, Title: publicTitle})
}

func validPublicSourceText(value string, maximum int) bool {
	if len(value) > maximum || !utf8.ValidString(value) || strings.Contains(value, "://") || strings.ContainsAny(value, "\u202a\u202b\u202c\u202d\u202e\u2066\u2067\u2068\u2069") {
		return false
	}
	for _, r := range value {
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}

func parseInput(raw json.RawMessage) (ChannelInput, error) {
	var fields inputFields
	if err := protocol.DecodeObject(raw, &fields); err != nil {
		return ChannelInput{}, adapter.Error("invalid_input", "input must contain a valid SOOP channel")
	}
	channel, err := ParseChannelInput(fields.Channel)
	if err != nil {
		return ChannelInput{}, adapter.Error("invalid_input", "input must contain a valid SOOP channel")
	}
	switch fields.Transport {
	case "", "hls":
	case "grid", gridAccountMode:
		if fields.Transport == "grid" && fields.StreamPassword != "" {
			return ChannelInput{}, gridRestricted()
		}
		if fields.StreamPassword != "" && !validGridPassword(fields.StreamPassword) {
			return ChannelInput{}, adapter.Error("invalid_input", "SOOP Grid broadcast passwords require 1–12 printable ASCII characters")
		}
		if len(channel.LoginID) > 25 || channel.BroadcastNo != "" && !validGridNumber(channel.BroadcastNo) {
			return ChannelInput{}, adapter.Error("invalid_input", "invalid SOOP Grid channel or broadcast number")
		}
		channel.Transport = fields.Transport
	default:
		return ChannelInput{}, adapter.Error("invalid_input", "transport must be hls, grid or grid_account")
	}
	channel.StreamPassword = fields.StreamPassword
	return channel, nil
}

func resolveOptions(configuration map[string]json.RawMessage, secrets map[string]string) (accountCredentials, string, error) {
	quality := "best"
	if raw, ok := configuration["quality"]; ok {
		var value string
		if err := json.Unmarshal(raw, &value); err != nil {
			return accountCredentials{}, "", adapter.Error("invalid_configuration", "quality must be text")
		}
		quality = strings.TrimSpace(value)
		if quality == "" {
			return accountCredentials{}, "", adapter.Error("invalid_configuration", "quality must be best, worst, or a SOOP preset")
		}
	}
	credentials := accountCredentials{username: strings.TrimSpace(secrets["account_username"]), password: secrets["account_password"]}
	if (credentials.username == "") != (credentials.password == "") {
		return accountCredentials{}, "", adapter.Error("invalid_configuration", "provide both SOOP account credentials or leave both empty")
	}
	return credentials, quality, nil
}

func decodeSourceMetadata(raw json.RawMessage) (sourceMetadata, error) {
	var metadata sourceMetadata
	if err := protocol.DecodeObject(raw, &metadata); err != nil || !validLoginID(metadata.Channel) || !validBroadcastNumber(metadata.BNO) || strings.TrimSpace(metadata.Quality) == "" {
		return sourceMetadata{}, adapter.Error("invalid_media_metadata", "SOOP source metadata is invalid")
	}
	metadata.BNO = normalizeBroadcastNumber(metadata.BNO)
	return metadata, nil
}

func sessionRef(channel, bno string) string { return "soop:" + channel + ":" + bno }

func secretStateMutation(info liveInfo, streamPassword string, credentials accountCredentials) []protocol.StateMutation {
	secrets := make(map[string]string, 3)
	keyPrefix := "soop:" + info.LoginID + ":" + info.BroadcastNo + ":"
	if streamPassword != "" {
		secrets[keyPrefix+"stream_password"] = streamPassword
	}
	if credentials.username != "" && credentials.password != "" {
		secrets[keyPrefix+"account_username"] = credentials.username
		secrets[keyPrefix+"account_password"] = credentials.password
	}
	if len(secrets) == 0 {
		return nil
	}
	return []protocol.StateMutation{{Secrets: secrets}}
}

func recoverRefreshSecrets(state []protocol.StateDocument, metadata sourceMetadata) (string, accountCredentials, error) {
	prefix := "soop:" + metadata.Channel + ":" + metadata.BNO + ":"
	var password string
	var credentials accountCredentials
	for _, document := range state {
		if document.Resource != nil {
			continue
		}
		if value := document.Secrets[prefix+"stream_password"]; value != "" {
			password = value
		}
		if value := document.Secrets[prefix+"account_username"]; value != "" {
			credentials.username = value
		}
		if value := document.Secrets[prefix+"account_password"]; value != "" {
			credentials.password = value
		}
	}
	if (credentials.username == "") != (credentials.password == "") {
		return "", accountCredentials{}, missingRefreshState()
	}
	return password, credentials, nil
}

func missingRefreshState() error {
	return adapter.Error("refresh_state_missing", "SOOP refresh credentials are unavailable; resolve the channel again with its current credentials")
}

func hasErrorCode(err error, code string) bool {
	var operation *adapter.OperationError
	return errors.As(err, &operation) && operation.Code == code
}
