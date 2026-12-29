package soop

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"testing"
	"time"

	"github.com/integrated-recorder/adapter-sdk-go/protocol"
)

// Opt in only for a pinned show independently listed as age-restricted.
// Use the same target in TestSOOPGridAcceptance with account mode enabled.
func TestGridAnonymousGate(t *testing.T) {
	channel := os.Getenv("IR_SOOP_AGE_CHANNEL")
	if channel == "" {
		t.Skip("IR_SOOP_AGE_CHANNEL is unset")
	}
	ch, err := ParseChannelInput(channel)
	if err != nil || !validGridNumber(ch.BroadcastNo) {
		t.Fatal("a pinned SOOP play URL is required for the access comparison")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	input, _ := json.Marshal(inputFields{Channel: channel, Transport: "grid"})
	r, err := NewAdapter().Resolve(ctx, protocol.ResolveParams{Input: input})
	if !hasErrorCode(err, "authentication_required") || r.Media.StreamRef != "" || r.Media.ManifestURL != "" {
		t.Fatal("anonymous access did not return an explicit login requirement")
	}
	t.Log("Anonymous Grid returned authentication_required without a media source")
}

// The default suite is offline. Use only a currently public broadcast
// for which the operator has permission. Never print session material.
func TestPublicGridLive(t *testing.T) {
	channel := os.Getenv("IR_SOOP_PUBLIC_CHANNEL")
	if channel == "" {
		t.Skip("IR_SOOP_PUBLIC_CHANNEL is unset")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	raw, err := json.Marshal(inputFields{Channel: channel, Transport: "grid"})
	if err != nil {
		t.Fatal("test input")
	}
	options := map[string]json.RawMessage{}
	if q := os.Getenv("IR_SOOP_GRID_QUALITY"); q != "" {
		options["quality"], _ = json.Marshal(q)
	}
	start := time.Now()
	result, err := NewAdapter().Resolve(ctx, protocol.ResolveParams{Input: raw, Configuration: options})
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	m := result.Media
	if m.Type != "mpegts" || m.ManifestURL != "" || m.StreamRef == "" {
		t.Fatal("expected a Grid producer")
	}
	t.Logf("public broadcast resolved in %s", time.Since(start).Round(time.Millisecond))
	r, err := NewAdapter().OpenMediaStream(ctx, protocol.MediaOpenParams{Type: m.Type, StreamRef: m.StreamRef, Configuration: options})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer r.Close()
	t.Logf("Grid session opened in %s", time.Since(start).Round(time.Millisecond))
	b := make([]byte, 188*128)
	var total int
	for total == 0 || time.Since(start) < 12*time.Second || total < 188*1024 {
		n, e := io.ReadFull(r, b)
		if e != nil {
			t.Fatalf("read after %d bytes: %v", total+n, e)
		}
		if total == 0 {
			t.Logf("first TS output in %s", time.Since(start).Round(time.Millisecond))
		}
		for i := 0; i < n; i += 188 {
			if b[i] != 0x47 {
				t.Fatalf("lost MPEG-TS sync at %d", total+i)
			}
		}
		total += n
	}
	t.Logf("received %d TS bytes in %s", total, time.Since(start).Round(time.Millisecond))
}
