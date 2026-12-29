package soop

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/integrated-recorder/adapter-sdk-go/adapter"
	"github.com/integrated-recorder/source.soop/internal/grid"
)

const publicWatchURL = "https://api.m.sooplive.co.kr/broad/a/watch"

// Never reuse the HLS client's authenticated cookie jar. No redirect or
// platform-provided URL may receive the anonymous visitor identifier.
func (c *platformClient) anonymous() *platformClient {
	hc := *c.http
	hc.Jar = nil
	hc.CheckRedirect = func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }
	return &platformClient{http: &hc, endpoints: c.endpoints}
}

type gridLive struct {
	info    liveInfo
	session grid.Session
	cookie  string
	ticket  []byte
}

func (a *Adapter) lookupGrid(ctx context.Context, ch ChannelInput, creds accountCredentials, opening bool) (gridLive, bool, error) {
	if ch.Transport == gridAccountMode {
		if opening {
			// A producer obtains its own grant and keeps no login session
			// after the HTTP bootstrap.
			var producer gridAccountSession
			return producer.fetch(ctx, a.client, ch, creds)
		}
		return a.account.fetch(ctx, a.client, ch, creds)
	}
	return a.client.anonymous().gridInfo(ctx, ch)
}

func (c *platformClient) gridInfo(ctx context.Context, ch ChannelInput) (gridLive, bool, error) {
	form := commonForm()
	form.Set("type", "live")
	form.Set("bid", ch.LoginID)
	form.Set("pwd", "")
	if ch.BroadcastNo != "" {
		form.Set("bno", ch.BroadcastNo)
	}
	reply, err := c.postPlayer(ctx, form)
	if err != nil {
		return gridLive{}, false, err
	}
	if reply.result == nil {
		return gridLive{}, false, invalidPlatformResponse()
	}
	state, err := classifyLiveReply(reply)
	if err != nil || state == "offline" {
		return gridLive{}, state == "offline", err
	}
	id := stringField(reply.channel, "BJID")
	bno := stringField(reply.channel, "BNO")
	if len(id) > 25 || !validLoginID(id) || !validGridNumber(bno) || !strings.EqualFold(id, ch.LoginID) || ch.BroadcastNo != "" && ch.BroadcastNo != bno {
		return gridLive{}, false, adapter.Error("broadcast_changed", "SOOP broadcast identity changed")
	}
	var protected bool
	if ch.Transport == gridAccountMode {
		protected, err = checkGridAccess(reply.channel)
		if err != nil {
			return gridLive{}, false, err
		}
	} else if !publicGridAllowed(reply.channel) {
		return gridLive{}, false, gridRestricted()
	}
	category := stringField(reply.channel, "CATE")
	title := stringField(reply.channel, "TITLE")
	if _, err = strconv.ParseUint(category, 10, 32); err != nil || !validTitle(title) {
		return gridLive{}, false, invalidPlatformResponse()
	}
	n, _ := strconv.ParseUint(bno, 10, 32)
	live := gridLive{
		info:    liveInfo{LoginID: id, BroadcastNo: bno, Title: title, Presets: extractPresets(reply.channel), PasswordNeeded: protected},
		session: grid.Session{Channel: id, Broadcast: uint32(n), Category: category},
	}
	if ch.Transport == gridAccountMode {
		if err = c.accountGrant(reply.channel, &live); err != nil {
			return gridLive{}, false, err
		}
	}
	return live, false, nil
}

func (c *platformClient) visitor(ctx context.Context, id string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.endpoints.playBaseURL+"/"+id, nil)
	if err != nil {
		return "", platformFailure()
	}
	req.Header.Set("User-Agent", stableUserAgent)
	req.Header.Set("Referer", playerReferer)
	resp, err := c.http.Do(req)
	if err != nil {
		return "", platformFailure()
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", platformFailure()
	}
	for _, v := range resp.Cookies() {
		if v.Name == "_au" && len(v.Value) > 0 && len(v.Value) <= 4096 && !strings.ContainsAny(v.Value, " ,;\"\\") && v.Valid() == nil {
			return v.Value, nil
		}
	}
	return "", adapter.Error("grid_visitor_unavailable", "SOOP did not issue an anonymous visitor session")
}

func (c *platformClient) watchGrid(ctx context.Context, info liveInfo, s *grid.Session) (string, []byte, error) {
	client := c.anonymous()
	visitor, err := client.visitor(ctx, info.LoginID)
	if err != nil {
		return "", nil, err
	}
	form := url.Values{"bj_id": {info.LoginID}, "broad_no": {info.BroadcastNo}, "player_type": {"html5"}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, publicWatchURL, strings.NewReader(form.Encode()))
	if err != nil {
		return "", nil, platformFailure()
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("User-Agent", stableUserAgent)
	req.Header.Set("Referer", playerReferer)
	req.Header.Set("Origin", defaultPlayURL)
	req.AddCookie(&http.Cookie{Name: "_au", Value: visitor})
	resp, err := client.http.Do(req)
	if err != nil {
		return "", nil, platformFailure()
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusUnauthorized {
		return "", nil, gridRestricted()
	}
	if resp.StatusCode != http.StatusOK {
		return "", nil, platformFailure()
	}
	body, err := readBounded(resp.Body)
	if err != nil {
		return "", nil, invalidPlatformResponse()
	}
	defer clear(body)
	var reply struct {
		Result json.RawMessage            `json:"result"`
		Data   map[string]json.RawMessage `json:"data"`
	}
	if json.Unmarshal(body, &reply) != nil {
		return "", nil, invalidPlatformResponse()
	}
	if result, ok := integerValue(reply.Result); !ok || result != 1 {
		return "", nil, gridRestricted()
	}
	data := reply.Data
	for key, want := range map[string]string{"bj_id": info.LoginID, "broad_no": info.BroadcastNo} {
		if _, ok := lookupRaw(data, key); ok && !strings.EqualFold(stringField(data, key), want) {
			return "", nil, adapter.Error("broadcast_changed", "SOOP watch session does not match the broadcast")
		}
	}
	s.Gateway, err = grid.Endpoint(stringField(data, "gateway_ip"), stringField(data, "gateway_port"))
	if err != nil {
		return "", nil, invalidPlatformResponse()
	}
	s.Center, err = grid.Endpoint(stringField(data, "relay_ip"), stringField(data, "relay_port"))
	if err != nil {
		return "", nil, invalidPlatformResponse()
	}
	var ticket string
	if json.Unmarshal(data["fan_ticket"], &ticket) != nil || !validGridTicket(ticket) {
		return "", nil, invalidPlatformResponse()
	}
	return visitor, []byte(ticket), nil
}
