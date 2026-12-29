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

	"github.com/integrated-recorder/adapter-sdk-go/adaptertest"
	"github.com/integrated-recorder/adapter-sdk-go/protocol"
	"github.com/integrated-recorder/source.soop/internal/grid"
)

const liveGrid = `{"CHANNEL":{"RESULT":1,"BJID":"channel.test","BNO":"123","CATE":"00042","BPWD":"N","GRADE":"0","TITLE":"Live test","VIEWPRESET":[{"name":"hd","label":"540p"},{"name":"original","label":"1080p"},{"name":"sd","label":"360p"},{"name":"auto","label":"auto"}]}}`

const publicWatch = `{"result":1,"data":{"bj_id":"channel.test","broad_no":123,"fan_ticket":"synthetic-watch","gateway_ip":"1.2.3.4","gateway_port":123,"relay_ip":"2.3.4.5","relay_port":"456"}}`

func TestGridResolveWatchAndMetadata(t *testing.T) {
	a, _ := makeFixtureAdapter(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.Path != "/api" || r.PostFormValue("type") != "live" || r.PostFormValue("bid") != "channel.test" || r.Header.Get("Cookie") != "" || r.PostFormValue("pwd") != "" {
			t.Error("Grid tried a non-public request during resolution")
		}
		_, _ = io.WriteString(w, liveGrid)
	})
	u, _ := url.Parse(a.client.endpoints.apiURL)
	a.client.http.Jar.SetCookies(u, []*http.Cookie{{Name: "account", Value: "synthetic-session"}})
	input := raw(`{"channel":"https://play.sooplive.com/channel.test/123","transport":"grid"}`)
	secrets := map[string]string{"account_username": "synthetic-name", "account_password": "synthetic-password"}
	ctx := context.Background()
	result, e := a.Resolve(ctx, protocol.ResolveParams{Input: input, Secrets: secrets})
	if e != nil {
		t.Fatal(e)
	}
	m := result.Media
	if m.Type != "mpegts" || m.StreamRef != "grid1.original.1080.123.channel.test" || !protocol.ValidStreamRef(m.Type, m.StreamRef) || m.SessionRef != "soop:channel.test:123" || m.ManifestURL != "" || len(m.Headers) != 0 || m.RefreshPolicy != nil || len(result.State) != 0 {
		t.Fatal("expected an independent locator with no HLS or secret state")
	}
	watch, e := a.WatchCheck(ctx, protocol.WatchCheckParams{Input: raw(`{"channel":"channel.test","transport":"grid"}`), Secrets: secrets})
	if e != nil || watch.State != "live" || watch.SessionRef != m.SessionRef || watch.Media == nil || watch.Media.StreamRef != m.StreamRef || watch.Title != "Live test" || len(watch.StateMutations) != 0 {
		t.Fatal("watch and resolve diverged", e)
	}
	metadata, e := a.Metadata(ctx, protocol.MetadataParams{Current: m})
	if e != nil || metadata.Metadata.Title == nil || *metadata.Metadata.Title != "Live test" {
		t.Fatal("metadata", e)
	}
	encoded, _ := json.Marshal([]any{result, watch, metadata})
	if bytes.Contains(encoded, []byte("synthetic-")) || !bytes.Contains(encoded, []byte(protocol.PublicSourceMetadataKey)) {
		t.Fatal("secret exposure or missing public projection")
	}
	// A distinct SDK producer gets a locator with no dependency on this adapter.
	ch, p, e := parseGridRef(m.StreamRef)
	if e != nil || ch.LoginID != "channel.test" || ch.BroadcastNo != "123" || p.code != 1 || p.height != 1080 {
		t.Fatal("unpinned source")
	}
	m.SessionRef = "soop:channel.test:124"
	if _, e := a.Metadata(ctx, protocol.MetadataParams{Current: m}); !hasErrorCode(e, "invalid_media_metadata") {
		t.Fatal("foreign metadata")
	}
	if _, e := a.Refresh(ctx, protocol.RefreshParams{Current: m}); !hasErrorCode(e, "unsupported_media") {
		t.Fatal("Grid attempted HLS refresh")
	}
}

func TestGridOpenRechecksGrantAndTarget(t *testing.T) {
	tests := []struct{ name, reply, code string }{
		{"offline", `{"CHANNEL":{"RESULT":0}}`, "channel_offline"},
		{"login", `{"CHANNEL":{"RESULT":-6}}`, "authentication_required"},
		{"wrong_show", strings.Replace(liveGrid, `"123"`, `"124"`, 1), "broadcast_changed"},
		{"wrong_channel", strings.Replace(liveGrid, "channel.test", "another", 1), "broadcast_changed"},
		{"changed_quality", strings.Replace(liveGrid, "1080p", "720p", 1), "grid_quality_changed"},
		{"password", strings.Replace(liveGrid, `"BPWD":"N"`, `"BPWD":"Y"`, 1), "grid_access_restricted"},
		{"age", strings.Replace(liveGrid, `"GRADE":"0"`, `"GRADE":"19"`, 1), "grid_access_restricted"},
		{"unknown_access", strings.Replace(liveGrid, `"BPWD":"N",`, "", 1), "grid_access_restricted"},
		{"subscriber", strings.Replace(liveGrid, `"BPWD":"N"`, `"BPWD":"N","subscription_only":true`, 1), "grid_access_restricted"},
		{"paid", strings.Replace(liveGrid, `"BPWD":"N"`, `"BPWD":"N","ISPAID":"Y"`, 1), "grid_access_restricted"},
		{"missing_grant", strings.Replace(liveGrid, `"RESULT":1,`, "", 1), "invalid_platform_response"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			a, _ := makeFixtureAdapter(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/api" || r.PostFormValue("bno") != "123" || r.PostFormValue("type") != "live" {
					t.Error("wrong identity or fallback requested")
				}
				_, _ = io.WriteString(w, tc.reply)
			})
			ctx := context.Background()
			if reader, e := a.OpenMediaStream(ctx, protocol.MediaOpenParams{Type: "mpegts", StreamRef: "grid1.original.1080.123.channel.test"}); reader != nil || !hasErrorCode(e, tc.code) {
				t.Fatalf("open should fail with %s, got %v", tc.code, e)
			}
			if tc.name == "offline" {
				w, e := a.WatchCheck(ctx, protocol.WatchCheckParams{Input: raw(`{"channel":"https://play.sooplive.com/channel.test/123","transport":"grid"}`)})
				if e != nil || w.State != "offline" || w.Media != nil {
					t.Fatal("watch offline", e)
				}
			}
		})
	}
}

func TestGridAnonSessionIsolation(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		status     int
	}{
		{"ok", publicWatch, 200},
		{"wrong_id", strings.Replace(publicWatch, "channel.test", "wrong", 1), 200},
		{"wrong_bno", strings.Replace(publicWatch, "123", "456", 1), 200},
		{"redirect", "", 302},
		{"private_endpoint", strings.Replace(publicWatch, "1.2.3.4", "192.168.15.1", 1), 200},
		{"denied", strings.Replace(publicWatch, `"result":1`, `"result":-1`, 1), 200},
		{"malformed", `synthetic-watch`, 200},
		{"denied_http", publicWatch, 403},
		{"no_ticket", strings.Replace(publicWatch, "synthetic-watch", "", 1), 200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, _ := makeFixtureAdapter(t, func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.URL.String() == "http://fixture.invalid/play/channel.test":
					if r.Method != "GET" || r.Header.Get("Cookie") != "" {
						t.Error("inherited login cookies")
					}
					http.SetCookie(w, &http.Cookie{Name: "unrelated", Value: "synthetic-other"})
					http.SetCookie(w, &http.Cookie{Name: "_au", Value: "synthetic-visitor"})
				case r.URL.String() == publicWatchURL:
					if r.Method != "POST" || r.Header.Get("Cookie") != "_au=synthetic-visitor" || r.PostFormValue("broad_no") != "123" || r.PostFormValue("bj_id") != "channel.test" || r.PostFormValue("player_type") != "html5" {
						t.Error("unbound public Watch request")
					}
					w.Header().Set("Location", "https://external.invalid/redirect")
					w.WriteHeader(tc.status)
					_, _ = io.WriteString(w, tc.body)
				default:
					t.Error("unexpected Watch destination")
				}
			})
			play, _ := url.Parse(a.client.endpoints.playBaseURL)
			a.client.http.Jar.SetCookies(play, []*http.Cookie{{Name: "account", Value: "synthetic-login"}})
			var session grid.Session
			v, ticket, e := a.client.watchGrid(context.Background(), liveInfo{LoginID: "channel.test", BroadcastNo: "123"}, &session)
			if tc.name == "ok" {
				if e != nil || v != "synthetic-visitor" || string(ticket) != "synthetic-watch" || session.Gateway.String() != "1.2.3.4:123" || session.Center.String() != "2.3.4.5:456" {
					t.Fatal("public session not issued")
				}
			} else if e == nil || strings.Contains(e.Error(), "synthetic") || v != "" || len(ticket) != 0 {
				t.Fatal("failed watch leaked data or was accepted")
			}
		})
	}
}

func TestGridInvalidInputAndReferences(t *testing.T) {
	a, _ := makeFixtureAdapter(t, func(http.ResponseWriter, *http.Request) { t.Error("invalid input made a request") })
	for _, input := range []string{
		`{"channel":"test","transport":"invalid"}`,
		`{"channel":"test","transport":"grid","stream_password":"synthetic"}`,
		`{"channel":"https://play.sooplive.com/test/4294967296","transport":"grid"}`,
		`{"channel":"abcdefghijklmnopqrstuvwxyz","transport":"grid"}`,
	} {
		if _, e := a.Resolve(context.Background(), protocol.ResolveParams{Input: raw(input)}); e == nil {
			t.Fatal("malformed input accepted")
		}
	}
	for _, ref := range []string{"grid1.original.720.001.test", "grid1.sd.1080.1.test", "grid1.original.720.1.a/b", "https://external.invalid", "grid1.hd.540.1.", "grid1.hd.540.1...", "grid1.hd.0540.1.test", "grid1.auto.720.1.test"} {
		if _, e := a.OpenMediaStream(context.Background(), protocol.MediaOpenParams{Type: "mpegts", StreamRef: ref}); e == nil {
			t.Fatal("invalid reference accepted")
		}
	}
	input := raw(`{"input":{"channel":"test","transport":"grid","stream_password":"synthetic-secret"}}`)
	responses, err := adaptertest.ServeRoundTrip(context.Background(), a, protocol.Request{ProtocolVersion: protocol.Version, ID: "one", Method: protocol.MethodResolve, Params: input})
	encoded, _ := json.Marshal(responses)
	if err != nil || len(responses) < 1 || responses[0].Error == nil || bytes.Contains(encoded, []byte("synthetic")) {
		t.Fatal("invalid input was echoed")
	}
}

func TestGridQualityNoSilentFallback(t *testing.T) {
	choices := []preset{{"auto", "auto"}, {"hd", "540p"}, {"original", "1440p"}, {"hd8k", "1080p"}, {"sd", "360p"}, {"hd4k", "720p"}}
	for name, code := range map[string]uint32{"best": 1, "original": 1, "1440p": 1, "1080p": 32, "720p": 2, "hd": 4, "worst": 8, "sd": 8} {
		profile, e := gridQuality(choices, name)
		if e != nil || profile.code != code {
			t.Errorf("invalid mode %s", name)
		}
	}
	for _, bad := range []string{"auto", "2160p", "480p", ""} {
		if _, e := gridQuality(choices, bad); e == nil {
			t.Errorf("invalid quality %s", bad)
		}
	}
	choices[2].Label = "1080p"
	if _, e := gridQuality(choices, "hd8k"); e == nil {
		t.Fatal("1080p profile on non-1440p source")
	}
	if _, e := gridQuality(append(choices, preset{"original", "720p"}), "best"); e == nil {
		t.Fatal("ambiguous original")
	}
}
