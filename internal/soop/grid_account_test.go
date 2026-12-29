package soop

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/integrated-recorder/adapter-sdk-go/protocol"
)

const nativeGridLive = `{"CHANNEL":{"RESULT":1,"BJID":"caster","BNO":"123","CATE":"00042","BPWD":"N","GRADE":"0","TITLE":"Current show","GWIP":"8.8.8.8","GWPT":"123","CTIP":"1.1.1.1","CTPT":456,"TK":"test-native-cookie","FTK":"test-native-ticket","VIEWPRESET":[{"name":"original","label":"1080p"}]}}`
const accountGridInput = `{"channel":"https://play.sooplive.com/caster/123","transport":"grid_account"}`

func fakeGridAccount() map[string]string {
	return map[string]string{"account_username": "sample_account", "account_password": "test-account-secret"}
}

type accountFixture struct {
	logins, checks, liveCalls int
	login, identity, live     string
	redirect                  bool
}

func newAccountFixture(t *testing.T) (*Adapter, *accountFixture) {
	t.Helper()
	f := &accountFixture{
		login: `{"RESULT":1}`, identity: `{"CHANNEL":{"LOGIN_ID":"sample_account"}}`,
		live: nativeGridLive,
	}
	a := NewAdapter()
	a.client.http.Transport = handlerTransport{handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Scheme != "https" || r.URL.RawQuery != "" || r.Header.Get("Origin") != defaultPlayURL {
			t.Error("unexpected Grid HTTP scope")
		}
		switch r.URL.String() {
		case defaultLoginURL:
			f.logins++
			if r.Method != "POST" || r.Header.Get("Cookie") != "" || r.PostFormValue("szUid") != "sample_account" ||
				r.PostFormValue("szPassword") != "test-account-secret" || r.PostFormValue("isSavePw") != "false" {
				t.Error("bad login form or non-isolated cookies")
			}
			if f.redirect {
				w.Header().Set("Location", "https://outside.invalid/redirect")
				w.WriteHeader(http.StatusTemporaryRedirect)
				return
			}
			http.SetCookie(w, &http.Cookie{Name: "AuthTicket", Value: "test-jar-cookie", Domain: ".sooplive.com", Path: "/", HttpOnly: true, Secure: true})
			_, _ = io.WriteString(w, f.login)
		case gridIdentityURL, defaultAPIURL:
			if got := r.Header.Get("Cookie"); got != "AuthTicket=test-jar-cookie" {
				t.Error("unexpected account cookie scope")
			}
			if r.URL.String() == gridIdentityURL {
				f.checks++
				if r.Method != "GET" {
					t.Error("unexpected account check")
				}
				_, _ = io.WriteString(w, f.identity)
				return
			}
			f.liveCalls++
			if r.Method != "POST" || r.PostFormValue("bid") == "" || r.PostFormValue("type") != "live" ||
				r.PostFormValue("pwd") != "" || r.PostFormValue("szPassword") != "" || r.PostFormValue("szUid") != "" {
				t.Error("unexpected credentials on live API request")
			}
			_, _ = io.WriteString(w, f.live)
		default:
			t.Error("unexpected redirect, HLS or anonymous fallback")
			w.WriteHeader(http.StatusForbidden)
		}
	})}
	u, _ := url.Parse(defaultAPIURL)
	a.client.http.Jar.SetCookies(u, []*http.Cookie{{Name: "old_hls", Value: "test-old", Domain: "sooplive.com", Path: "/"}})
	return a, f
}

func TestAccountGridSessionLifecycle(t *testing.T) {
	a, f := newAccountFixture(t)
	ctx := context.Background()
	secrets := fakeGridAccount()
	r, err := a.Resolve(ctx, protocol.ResolveParams{Input: raw(accountGridInput), Secrets: secrets})
	if err != nil || len(r.State) != 0 || r.Media.StreamRef != "grid2.original.1080.123.caster" || r.Media.ManifestURL != "" {
		t.Fatal("signed-in resolve failed", err)
	}
	w, err := a.WatchCheck(ctx, protocol.WatchCheckParams{Input: raw(accountGridInput), Secrets: secrets})
	if err != nil || w.State != "live" || w.Media == nil || w.Media.StreamRef != r.Media.StreamRef || w.Title != "Current show" {
		t.Fatal("watch did not use the same transport", err)
	}
	m, err := a.Metadata(ctx, protocol.MetadataParams{Current: r.Media, Secrets: secrets})
	if err != nil || m.Metadata.Title == nil || *m.Metadata.Title != w.Title || f.logins != 1 || f.checks != 3 || f.liveCalls != 3 {
		t.Fatal("control did not re-confirm the session", err)
	}
	encoded, _ := json.Marshal([]any{r, w, m})
	for _, value := range []string{"test-", "sample_account", "8.8.8.8", "1.1.1.1"} {
		if bytes.Contains(encoded, []byte(value)) {
			t.Fatal("private bootstrap material in protocol result")
		}
	}
	ch, _, err := parseGridRef(r.Media.StreamRef)
	if err != nil || ch.Transport != gridAccountMode {
		t.Fatal("invalid signed-in locator")
	}
	creds, _, _ := resolveOptions(nil, secrets)
	live, offline, err := a.lookupGrid(ctx, ch, creds, true)
	if err != nil || offline || f.logins != 2 || f.checks != 4 || live.cookie != "test-native-cookie" ||
		string(live.ticket) != "test-native-ticket" || live.session.Center.String() != "1.1.1.1:456" || live.session.Gateway.String() != "8.8.8.8:123" {
		t.Fatal("producer did not acquire a separate ticket", err)
	}
	f.live = strings.Replace(nativeGridLive, `"TK":"test-native-cookie",`, "", 1)
	live, _, err = a.lookupGrid(ctx, ch, creds, true)
	if err != nil || live.cookie != "test-jar-cookie" {
		t.Fatal("scoped AuthTicket fallback failed", err)
	}
	f.identity = `{"CHANNEL":{"LOGIN_ID":""}}`
	if _, e := a.Metadata(ctx, protocol.MetadataParams{Current: r.Media, Secrets: secrets}); !hasErrorCode(e, "grid_session_invalid") {
		t.Fatal("expired session accepted")
	}
	f.identity = `{"CHANNEL":{"LOGIN_ID":"sample_account"}}`
	if _, e := a.Resolve(ctx, protocol.ResolveParams{Input: raw(accountGridInput), Secrets: secrets}); e != nil || f.logins != 4 {
		t.Fatal("revoked session retained or valid subsequent login rejected")
	}
}

func TestAccountGridRechecksRestrictedOriginalAtOpen(t *testing.T) {
	a, f := newAccountFixture(t)
	ctx, secrets := context.Background(), fakeGridAccount()
	restricted := strings.Replace(nativeGridLive, `"GRADE":"0"`, `"GRADE":"19","ACHK":"1"`, 1)
	f.live = strings.Replace(restricted, `"label":"1080p"}`, `"label":"1440p"},{"name":"hd8k","label":"1080p"}`, 1)
	r, err := a.Resolve(ctx, protocol.ResolveParams{Input: raw(accountGridInput), Secrets: secrets})
	if err != nil || r.Media.StreamRef != "grid2.original.1440.123.caster" {
		t.Fatal("authorized original was not selected", err)
	}
	open := protocol.MediaOpenParams{Type: "mpegts", StreamRef: r.Media.StreamRef, Secrets: secrets}
	f.live = strings.Replace(f.live, `"ACHK":"1"`, `"ACHK":"0"`, 1)
	if _, err := a.OpenMediaStream(ctx, open); !hasErrorCode(err, "age_verification_required") {
		t.Fatal("opening must recheck age authorization", err)
	}
	f.live = restricted
	if _, err := a.OpenMediaStream(ctx, open); !hasErrorCode(err, "grid_quality_changed") {
		t.Fatal("opening must not silently accept a lower resolution", err)
	}
}

func TestAccountGridAccessFailures(t *testing.T) {
	for _, tc := range []struct{ name, from, to, code string }{
		{"redirect", "", "", "authentication_required"},
		{"login-refused", "", "", "authentication_required"},
		{"wrong-account", "", "", "grid_session_invalid"},
		{"offline", nativeGridLive, `{"CHANNEL":{"RESULT":0}}`, "channel_offline"},
		{"age-denied", `"GRADE":"0"`, `"GRADE":"19","ACHK":0`, "age_verification_required"},
		{"age-unconfirmed", `"GRADE":"0"`, `"GRADE":19`, "age_verification_required"},
		{"no-access", `"RESULT":1`, `"RESULT":-6`, "authentication_required"},
		{"wrong-broadcast", `"BNO":"123"`, `"BNO":"124"`, "broadcast_changed"},
		{"wrong-channel", `"BJID":"caster"`, `"BJID":"other"`, "broadcast_changed"},
		{"bad-ticket", `"FTK":"test-native-ticket"`, `"FTK":""`, "grid_session_invalid"},
		{"bad-cookie", `"TK":"test-native-cookie"`, `"TK":"test-\u0000secret"`, "grid_session_invalid"},
		{"private-gateway", "8.8.8.8", "127.0.0.1", "invalid_platform_response"},
		{"missing-flag", `"BPWD":"N",`, "", "invalid_platform_response"},
		{"subscriber", `"BPWD":"N"`, `"BPWD":"N","SUBSCRIPTION_ONLY":"Y"`, "grid_access_restricted"},
		{"password-missing", `"BPWD":"N"`, `"BPWD":"Y"`, "stream_password_required"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, f := newAccountFixture(t)
			switch tc.name {
			case "login-refused":
				f.login = `{"RESULT":-1,"message":"test-account-secret"}`
			case "redirect":
				f.redirect = true
			case "wrong-account":
				f.identity = `{"CHANNEL":{"LOGIN_ID":"test-other"}}`
			default:
				f.live = strings.Replace(nativeGridLive, tc.from, tc.to, 1)
			}
			r, err := a.Resolve(context.Background(), protocol.ResolveParams{Input: raw(accountGridInput), Secrets: fakeGridAccount()})
			if !hasErrorCode(err, tc.code) || len(r.State) != 0 || r.Media.StreamRef != "" || strings.Contains(err.Error(), "test-") {
				t.Fatal("expected sanitized rejection", tc.code, err)
			}
			if (tc.name == "wrong-account" || tc.name == "redirect" || tc.name == "login-refused") && f.liveCalls != 0 {
				t.Fatal("live call before confirming login")
			}
		})
	}
}

func TestAccountGridChannelPasswordScope(t *testing.T) {
	a, f := newAccountFixture(t)
	f.live = strings.Replace(nativeGridLive, `"BPWD":"N"`, `"BPWD":"Y"`, 1)
	f.live = strings.Replace(f.live, `"GRADE":"0"`, `"GRADE":"19","ACHK":"1"`, 1)
	ctx, secrets := context.Background(), fakeGridAccount()
	in := raw(`{"channel":"caster","transport":"grid_account","stream_password":"test-show1"}`)
	r, err := a.Resolve(ctx, protocol.ResolveParams{Input: in, Secrets: secrets})
	if err != nil || len(r.State) != 1 || !strings.HasPrefix(r.Media.StreamRef, "grid2p") {
		t.Fatal("protected channel resolution", err)
	}
	change := r.State[0]
	if len(change.Secrets) != 1 || len(change.Values) != 0 || !protocol.IsValidIdentifier(passwordKey("caster")) {
		t.Fatal("invalid secret slot")
	}
	data, _ := json.Marshal(r.Media)
	if bytes.Contains(data, []byte("test-")) || bytes.Contains(data, []byte("sample_account")) ||
		strings.Contains(change.Secrets[passwordKey("caster")], "test-account-secret") {
		t.Fatal("private data exposed to media or copied login password")
	}
	state := []protocol.StateDocument{{Secrets: change.Secrets}}
	old, _, _ := parseGridRef(r.Media.StreamRef)
	// Different broadcast, same channel. Watch should neither require
	// retyping the password nor write another secret.
	f.live = strings.Replace(f.live, `"BNO":"123"`, `"BNO":"124"`, 1)
	w, err := a.WatchCheck(ctx, protocol.WatchCheckParams{Input: raw(`{"channel":"caster","transport":"grid_account"}`), Secrets: secrets, State: state})
	if err != nil || w.Media == nil || len(w.StateMutations) != 0 {
		t.Fatal("channel reuse", err)
	}
	next, _, err := parseGridRef(w.Media.StreamRef)
	if err != nil || old.gridSlot == "" || old.gridSlot != next.gridSlot || next.BroadcastNo != "124" || w.SessionRef == r.Media.SessionRef {
		t.Fatal("wrong binding across shows")
	}
	// A reference is still pinned to a single broadcast even though the
	// channel setting is reusable. Never connect to a replacement show.
	if _, err := a.OpenMediaStream(ctx, protocol.MediaOpenParams{Type: "mpegts", StreamRef: r.Media.StreamRef, Secrets: secrets, State: state}); !hasErrorCode(err, "broadcast_changed") {
		t.Fatal("old reference followed the channel to a later show", err)
	}
	for _, tc := range []struct{ channel, account string }{{"other", "sample_account"}, {"caster", "other_account"}} {
		if _, ok := savedPassword(state, tc.channel, tc.account); ok {
			t.Fatal("cross-account or cross-channel password")
		}
	}
	newRev, changes, err := bindPassword(state, "caster", "sample_account", "test-show2")
	if err != nil || len(changes) != 1 || newRev == old.gridSlot {
		t.Fatal("rotation failed")
	}
	logins := f.logins
	for _, docs := range [][]protocol.StateDocument{nil, {{Secrets: changes[0].Secrets}}, {state[0], state[0]}} {
		_, err = a.OpenMediaStream(ctx, protocol.MediaOpenParams{Type: "mpegts", StreamRef: r.Media.StreamRef, Secrets: secrets, State: docs})
		if !hasErrorCode(err, "stream_password_required") || f.logins != logins {
			t.Fatal("absent, replaced or ambiguous binding used")
		}
	}
	f.live = nativeGridLive
	if _, err := a.OpenMediaStream(ctx, protocol.MediaOpenParams{Type: "mpegts", StreamRef: r.Media.StreamRef, Secrets: secrets, State: state}); !hasErrorCode(err, "stream_password_required") {
		t.Fatal("protection changed after resolution", err)
	}
	open, err := a.Resolve(ctx, protocol.ResolveParams{Input: raw(accountGridInput), Secrets: secrets, State: state})
	if err != nil || !strings.HasPrefix(open.Media.StreamRef, "grid2.") || len(open.State) != 0 {
		t.Fatal("saved password leaked into unprotected show")
	}
}
