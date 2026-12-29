package soop

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/integrated-recorder/adapter-sdk-go/adapter"
	"github.com/integrated-recorder/source.soop/internal/grid"
)

const gridAccountMode = "grid_account"
const gridIdentityURL = "https://afevent2.sooplive.com/api/get_private_info.php"

// Control can check the same watch many times. Reuse only its own short-lived
// cookie jar, never a previous account's or the HLS jar. A producer starts
// with an empty session. No cookie or credential fingerprint leaves memory.
type gridAccountSession struct {
	mu     sync.Mutex
	key    [32]byte
	until  time.Time
	client *platformClient
}

func validateGridAccount(creds accountCredentials) error {
	if creds.username == "" || creds.password == "" {
		return adapter.Error("authentication_required", "configure both SOOP account secrets to use signed-in Grid")
	}
	if !validLoginID(creds.username) || len(creds.password) > 1024 || strings.ContainsRune(creds.password, 0) {
		return adapter.Error("invalid_configuration", "invalid SOOP account settings")
	}
	return nil
}

func (s *gridAccountSession) fetch(ctx context.Context, base *platformClient, ch ChannelInput, creds accountCredentials) (gridLive, bool, error) {
	if err := validateGridAccount(creds); err != nil {
		return gridLive{}, false, err
	}
	if base.endpoints.loginURL != defaultLoginURL || base.endpoints.playBaseURL != defaultPlayURL || base.endpoints.apiURL != defaultAPIURL {
		return gridLive{}, false, invalidPlatformResponse()
	}
	referer := playerReferer + ch.LoginID
	if ch.BroadcastNo != "" {
		referer += "/" + ch.BroadcastNo
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return gridLive{}, false, err
	}
	key := sha256.Sum256([]byte(creds.username + "\x00" + creds.password))
	if s.client == nil || s.key != key || !time.Now().Before(s.until) {
		s.client = nil
		client := base.anonymous()
		jar, err := cookiejar.New(nil)
		if err != nil {
			return gridLive{}, false, platformFailure()
		}
		client.http.Jar = jar
		if err := client.loginWithReferer(ctx, creds, referer); err != nil {
			return gridLive{}, false, err
		}
		s.client, s.key, s.until = client, key, time.Now().Add(15*time.Minute)
	}
	// Login RESULT alone is insufficient. Revalidate even on a cache hit.
	if err := s.client.confirmGridAccount(ctx, creds.username, referer); err != nil {
		s.client = nil
		return gridLive{}, false, err
	}
	live, offline, err := s.client.gridInfo(ctx, ch)
	if hasErrorCode(err, "authentication_required") || hasErrorCode(err, "grid_session_invalid") {
		s.client = nil
	}
	return live, offline, err
}

func (c *platformClient) confirmGridAccount(ctx context.Context, username, referer string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, gridIdentityURL, nil)
	if err != nil {
		return platformFailure()
	}
	req.Header.Set("Origin", defaultPlayURL)
	req.Header.Set("Referer", referer)
	req.Header.Set("User-Agent", stableUserAgent)
	resp, err := c.http.Do(req)
	if err != nil {
		return platformFailure()
	}
	defer resp.Body.Close()
	body, err := readBounded(resp.Body)
	defer clear(body)
	var result struct {
		Channel struct {
			LoginID string `json:"LOGIN_ID"`
		} `json:"CHANNEL"`
	}
	if err != nil || resp.StatusCode != http.StatusOK || json.Unmarshal(body, &result) != nil || result.Channel.LoginID != username {
		return adapter.Error("grid_session_invalid", "SOOP could not confirm the configured account session")
	}
	return nil
}

func gridFlag(raw json.RawMessage) (bool, bool) {
	switch string(raw) {
	case "true":
		return true, true
	case "false":
		return false, true
	}
	text, ok := stringValue(raw)
	if ok {
		switch strings.ToUpper(text) {
		case "Y", "1", "TRUE":
			return true, true
		case "N", "0", "FALSE":
			return false, true
		}
	}
	return false, false
}

func checkGridAccess(channel map[string]json.RawMessage) (bool, error) {
	protected, ok := gridFlag(channel["BPWD"])
	if !ok {
		return false, invalidPlatformResponse()
	}
	for _, name := range []string{"SUBSCRIPTION_ONLY", "PAID", "ISPAID"} {
		if raw, found := lookupRaw(channel, name); found {
			if restricted, known := gridFlag(raw); !known || restricted {
				return false, adapter.Error("grid_access_restricted", "SOOP paid and subscriber-only Grid broadcasts are unsupported")
			}
		}
	}
	for _, name := range []string{"GRADE", "BROAD_GRADE"} {
		if _, ok := lookupRaw(channel, name); !ok && name == "BROAD_GRADE" {
			continue
		}
		switch stringField(channel, name) {
		case "0":
		case "19":
			if stringField(channel, "ACHK") != "1" {
				return false, adapter.Error("age_verification_required", "SOOP must confirm age verification for this broadcast")
			}
		default:
			return false, adapter.Error("grid_access_restricted", "SOOP broadcast age policy could not be confirmed")
		}
	}
	return protected, nil
}

func validGridTicket(value string) bool {
	return len(value) > 0 && len(value) <= 4096 && strings.IndexFunc(value, func(r rune) bool { return r < 32 || r == 127 }) < 0
}

// Only the authenticated, first-party response may choose the Gateway and
// Center. Neither the account password nor the HTTP jar goes to a Grid peer.
func (c *platformClient) accountGrant(channel map[string]json.RawMessage, live *gridLive) error {
	var err error
	live.session.Gateway, err = grid.Endpoint(stringField(channel, "GWIP"), stringField(channel, "GWPT"))
	if err != nil {
		return invalidPlatformResponse()
	}
	live.session.Center, err = grid.Endpoint(stringField(channel, "CTIP"), stringField(channel, "CTPT"))
	if err != nil {
		return invalidPlatformResponse()
	}
	if tk, found := channel["TK"]; found && json.Unmarshal(tk, &live.cookie) != nil {
		return invalidPlatformResponse()
	}
	if live.cookie == "" && c.http.Jar != nil {
		target, _ := url.Parse(playerReferer)
		for _, cookie := range c.http.Jar.Cookies(target) {
			if cookie.Name == "AuthTicket" {
				if live.cookie != "" {
					return invalidPlatformResponse()
				}
				live.cookie = cookie.Value
			}
		}
	}
	var ticket string
	if !validGridTicket(live.cookie) || json.Unmarshal(channel["FTK"], &ticket) != nil || !validGridTicket(ticket) {
		return adapter.Error("grid_session_invalid", "SOOP did not grant an authenticated Grid ticket")
	}
	live.ticket = []byte(ticket)
	return nil
}
