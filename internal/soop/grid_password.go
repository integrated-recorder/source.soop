package soop

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"strings"

	"github.com/integrated-recorder/adapter-sdk-go/adapter"
	"github.com/integrated-recorder/adapter-sdk-go/protocol"
)

// One private slot per canonical broadcaster, independent of the show number.
// The opaque revision in stream_ref prevents another request from replacing
// the password between resolve and the dedicated producer opening the stream.
type channelPassword struct {
	Account  string `json:"account"`
	Password string `json:"password"`
	Revision string `json:"revision"`
}

func validGridPassword(p string) bool {
	return len(p) >= 1 && len(p) <= 12 && strings.IndexFunc(p, func(r rune) bool { return r < 32 || r > 126 }) < 0
}

func validRevision(id string) bool {
	if len(id) != 32 || strings.ToLower(id) != id {
		return false
	}
	_, err := hex.DecodeString(id)
	return err == nil
}

func passwordKey(channel string) string {
	return "grid.password." + strings.ToLower(channel)
}

func savedPassword(state []protocol.StateDocument, channel, account string) (channelPassword, bool) {
	var saved channelPassword
	found := false
	for _, doc := range state {
		if doc.Resource != nil {
			continue
		}
		value, exists := doc.Secrets[passwordKey(channel)]
		if !exists {
			continue
		}
		if found || json.Unmarshal([]byte(value), &saved) != nil || saved.Account != account || !validGridPassword(saved.Password) || !validRevision(saved.Revision) {
			return channelPassword{}, false
		}
		found = true
	}
	return saved, found
}

func bindPassword(state []protocol.StateDocument, channel, account, supplied string) (string, []protocol.StateMutation, error) {
	if current, ok := savedPassword(state, channel, account); ok && (supplied == "" || current.Password == supplied) {
		return current.Revision, nil, nil
	}
	if !validGridPassword(supplied) {
		return "", nil, adapter.Error("stream_password_required", "provide the SOOP broadcast password for this channel")
	}
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return "", nil, adapter.Error("internal_error", "could not prepare private SOOP channel settings")
	}
	rev := hex.EncodeToString(nonce[:])
	encoded, err := json.Marshal(channelPassword{Account: account, Password: supplied, Revision: rev})
	if err != nil {
		return "", nil, adapter.Error("internal_error", "could not prepare private SOOP channel settings")
	}
	defer clear(encoded)
	return rev, []protocol.StateMutation{{Secrets: map[string]string{passwordKey(channel): string(encoded)}}}, nil
}
