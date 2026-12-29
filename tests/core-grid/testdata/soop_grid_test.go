// run.py copies this file into an isolated Core v0.2.6 source tree.
package bootstrap

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/integrated-recorder/core/internal/domain"
	"github.com/integrated-recorder/core/internal/runtimehost/httpapi"
)

type gridAuthTransport struct{ origin, csrf string }

func (a *gridAuthTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	c := r.Clone(r.Context())
	c.Header = r.Header.Clone()
	if c.Method != "GET" && c.Method != "HEAD" {
		c.Header.Set("Origin", a.origin)
		if a.csrf != "" {
			c.Header.Set("X-CSRF-Token", a.csrf)
		}
	}
	return http.DefaultTransport.RoundTrip(c)
}

func TestSOOPGridAcceptance(t *testing.T) {
	if os.Getenv("IR_SOOP_CORE_ACCEPTANCE") != "1" {
		t.Skip("explicit opt-in required")
	}
	binary, channel := os.Getenv("IR_SOOP_ADAPTER_BINARY"), os.Getenv("IR_SOOP_PUBLIC_CHANNEL")
	if binary == "" || strings.TrimSpace(channel) == "" {
		t.Fatal("adapter and public channel required")
	}
	module := findRuntimeE2EModuleRoot(t)
	root := newRuntimeE2ETempDir(t)
	bin, bundle, data, adapters := filepath.Join(root, "bin"), filepath.Join(root, "bundle"), filepath.Join(root, "data"), filepath.Join(root, "adapters")
	for _, p := range []string{bin, bundle, data, adapters} {
		if err := os.Mkdir(p, 0700); err != nil {
			t.Fatal("create isolated runtime")
		}
	}
	t.Cleanup(func() { makeRuntimeE2ETreeWritable(root) })
	flags := "-X github.com/integrated-recorder/core/internal/buildinfo.version=0.2.6 -X github.com/integrated-recorder/core/internal/buildinfo.commit=97b3e92c081fc5d140f5c867a1733abc79418925 -X github.com/integrated-recorder/core/internal/buildinfo.releaseChannel=stable -X github.com/integrated-recorder/core/internal/buildinfo.buildTime=" + os.Getenv("IR_SOOP_CORE_BUILD_TIME")
	build := func(out, pkg, ld string) {
		runBuildCommand(t, module, 4*time.Minute, "build", "-buildvcs=false", "-p", "3", "-o", out, "-ldflags", ld, pkg)
		if err := os.Chmod(out, 0555); err != nil {
			t.Fatal("make runtime executable immutable")
		}
	}
	build(filepath.Join(bundle, "control-plane"), "./cmd/control-plane", flags)
	build(filepath.Join(bundle, "recorder-engine"), "./cmd/recorder-engine", flags)
	hls := filepath.Join(bin, "integrated-recorder-adapter-hls")
	build(hls, "./cmd/adapters/hls", flags)
	storage := filepath.Join(bin, "storage.local")
	build(storage, "./cmd/storage-local", flags)
	host := filepath.Join(bin, "runtime-host")
	build(host, "./cmd/runtime-host", flags+" -X github.com/integrated-recorder/core/internal/runtimehost/bootstrap.defaultBundleDir="+bundle+" -X github.com/integrated-recorder/core/internal/runtimehost/bootstrap.defaultBundledHLSBinary="+hls)
	atomicInstallAdapter(t, adapters, "integrated-recorder-adapter-soop", binary)
	addr := reserveRuntimeAddress(t)
	base := "http://" + addr
	cmd := exec.Command(host)
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Fatal("missing FFmpeg")
	}
	cmd.Env = minimalRuntimeE2EEnv([]string{"DATA_DIR=" + data, "ADDR=" + addr, "ADAPTER_DIR=" + adapters, "IR_STORAGE_LOCAL_PLUGIN=" + storage, "IR_ALLOW_OPERATOR_PLUGINS=1", "FFMPEG_PATH=" + ffmpeg})
	cmd.Stdout, cmd.Stderr = io.Discard, io.Discard
	proc := &runtimeHostProcess{command: cmd, done: make(chan struct{})}
	if err := cmd.Start(); err != nil {
		t.Fatal("start isolated host")
	}
	go func() { proc.err = cmd.Wait(); close(proc.done) }()
	t.Cleanup(func() { stopRuntimeHostProcess(proc) })
	jar, _ := cookiejar.New(nil)
	transport := &gridAuthTransport{origin: base}
	client := &http.Client{Timeout: 30 * time.Second, Jar: jar, Transport: transport}
	ready := false
	for until := time.Now().Add(40 * time.Second); time.Now().Before(until); {
		resp, err := client.Get(base + "/api/setup/status")
		if err == nil {
			resp.Body.Close()
			if resp.StatusCode == 200 {
				ready = true
				break
			}
		}
		select {
		case <-proc.done:
			t.Fatal("host exited")
		default:
		}
		time.Sleep(200 * time.Millisecond)
	}
	if !ready {
		t.Fatal("host readiness timeout")
	}
	password := make([]byte, 24)
	if _, err := rand.Read(password); err != nil {
		t.Fatal("generate temporary password")
	}
	pass := hex.EncodeToString(password)
	var auth struct {
		Authenticated bool   `json:"authenticated"`
		CSRF          string `json:"csrf_token"`
	}
	code, err := requestRuntimeJSON(client, base, "POST", "/api/auth/bootstrap", map[string]string{"login": "owner", "password": pass}, &auth)
	if err != nil || code != 200 || !auth.Authenticated || auth.CSRF == "" {
		t.Fatal("temporary owner bootstrap failed")
	}
	transport.csrf = auth.CSRF
	for _, path := range []string{"/api/setup/begin", "/api/setup/storage-test", "/api/setup/complete"} {
		code, err = requestRuntimeJSON(client, base, "POST", path, map[string]any{}, nil)
		if err != nil || code != 200 {
			t.Fatal("isolated setup failed")
		}
	}
	var status httpapi.Status
	for until := time.Now().Add(30 * time.Second); time.Now().Before(until); {
		code, err = requestRuntimeJSON(client, base, "GET", httpapi.Endpoint, nil, &status)
		if err == nil && code == 200 && status.ActiveControl != nil && status.DefaultEngine != nil {
			break
		}
		time.Sleep(200 * time.Millisecond)
	}
	if err != nil || code != 200 || status.ActiveControl == nil || status.DefaultEngine == nil {
		t.Fatal("control or engine unavailable")
	}
	var ads []struct {
		Descriptor *struct {
			ID         string   `json:"id"`
			Version    string   `json:"version"`
			MediaTypes []string `json:"media_types"`
		} `json:"descriptor"`
	}
	code, err = requestRuntimeJSON(client, base, "GET", "/api/adapters", nil, &ads)
	if err != nil || code != 200 {
		t.Fatal("adapter discovery failed")
	}
	found := false
	for _, a := range ads {
		if a.Descriptor != nil && a.Descriptor.ID == "soop" && a.Descriptor.Version == "0.2.0" {
			for _, m := range a.Descriptor.MediaTypes {
				if m == "mpegts" {
					found = true
				}
			}
		}
	}
	if !found {
		t.Fatal("SOOP 0.2.0 MPEG-TS descriptor unavailable")
	}
	t.Log("Isolated Core 0.2.6 and SOOP plugin ready")
	chrome := func(id, checksum string) []byte {
		t.Helper()
		account := os.Getenv("IR_SOOP_ACCOUNT_ACCEPTANCE") == "1"
		timeout := 130 * time.Second
		if account && id == "" {
			timeout = 12 * time.Minute
		}
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		browser := exec.CommandContext(ctx, "node", os.Getenv("IR_SOOP_BROWSER_SCRIPT"))
		browser.Env = append(os.Environ(), "IR_BROWSER_BASE="+base, "IR_BROWSER_ID="+id, "IR_BROWSER_PASSWORD="+pass, "IR_BROWSER_SHA256="+checksum)
		browser.Stderr = io.Discard
		if account {
			// Do not pass debug, tracing, proxy, or unrelated environment
			// variables into the headed browser process.
			browser.Env = nil
			for _, key := range []string{"PATH", "HOME", "TMPDIR", "DISPLAY", "WAYLAND_DISPLAY", "XAUTHORITY", "DBUS_SESSION_BUS_ADDRESS", "XDG_RUNTIME_DIR", "LANG", "LC_ALL"} {
				if value, ok := os.LookupEnv(key); ok {
					browser.Env = append(browser.Env, key+"="+value)
				}
			}
			browser.Env = append(browser.Env,
				"IR_CORE_ROOT="+os.Getenv("IR_CORE_ROOT"),
				"IR_SOOP_ACCOUNT_ACCEPTANCE=1",
				"IR_SOOP_EXPECTED_RESOLUTION="+os.Getenv("IR_SOOP_EXPECTED_RESOLUTION"),
				"IR_SOOP_PUBLIC_CHANNEL="+channel,
				"IR_BROWSER_BASE="+base, "IR_BROWSER_ID="+id,
				"IR_BROWSER_PASSWORD="+pass, "IR_BROWSER_SHA256="+checksum)
			browser.Stderr = os.Stderr
		}
		output, e := browser.Output()
		if e != nil {
			t.Fatalf("Chrome verification failed: %s", strings.TrimSpace(string(output)))
		}
		return output
	}
	var rec domain.Recording
	if json.Unmarshal(chrome("", ""), &rec) != nil || rec.ID == "" {
		t.Fatal("recording missing after UI creation")
	}
	t.Log("Chrome created a SOOP Grid recording without a manual title")
	stopped := false
	defer func() {
		if !stopped {
			_, _ = requestRuntimeJSON(client, base, "POST", "/api/recordings/"+rec.ID+"/stop", map[string]any{}, nil)
		}
	}()
	start := time.Now()
	for {
		var detail struct {
			AdapterID string                `json:"adapter_id"`
			UnitKind  domain.UnitKind       `json:"unit_kind"`
			State     domain.RecordingState `json:"state"`
			Count     int                   `json:"segment_count"`
		}
		code, err = requestRuntimeJSON(client, base, "GET", "/api/recordings/"+rec.ID, nil, &detail)
		if err != nil || code != http.StatusOK || detail.State != domain.StateRecording {
			t.Fatalf("capture ended before manual stop (HTTP %d, error %T, state %q, units %d, elapsed %s)", code, err, detail.State, detail.Count, time.Since(start).Round(time.Millisecond))
		}
		if detail.Count >= 2 && time.Since(start) >= 65*time.Second {
			if detail.AdapterID != "soop" || detail.UnitKind != domain.UnitMPEGTS {
				t.Fatal("expected SOOP continuous MPEG-TS units")
			}
			t.Logf("Captured %d %s units through %s", detail.Count, detail.UnitKind, detail.AdapterID)
			break
		}
		if time.Since(start) > 90*time.Second {
			t.Fatal("capture did not accumulate units")
		}
		time.Sleep(time.Second)
	}
	code, err = requestRuntimeJSON(client, base, "POST", "/api/recordings/"+rec.ID+"/stop", map[string]any{}, nil)
	if err != nil || code != http.StatusOK {
		var after struct {
			State domain.RecordingState `json:"state"`
			Count int                   `json:"segment_count"`
		}
		status, readErr := requestRuntimeJSON(client, base, "GET", "/api/recordings/"+rec.ID, nil, &after)
		t.Fatalf("stop failed (HTTP %d, error %T), status check (HTTP %d, error %T, state %q, units %d)", code, err, status, readErr, after.State, after.Count)
	}
	stopped = true
	waitRuntimeRecordingState(t, client, base, rec.ID, domain.StateStopped, 45*time.Second)
	code, err = requestRuntimeJSON(client, base, "GET", "/api/recordings/"+rec.ID+"/exports", nil, nil)
	if err != nil {
		t.Fatal("cannot query optional export service")
	}
	t.Logf("Optional export listing returned HTTP %d", code)
	resp, err := client.Get(base + "/api/recordings/" + rec.ID + "/original")
	if err != nil {
		t.Fatal("original unavailable")
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatal("original download failed")
	}
	file := filepath.Join(root, "original.ts")
	out, err := os.OpenFile(file, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0600)
	if err != nil {
		t.Fatal("create temporary original")
	}
	hash := sha256.New()
	n, copyErr := io.Copy(io.MultiWriter(out, hash), resp.Body)
	closeErr := out.Close()
	if copyErr != nil || closeErr != nil || n < 188*100 || n%188 != 0 {
		t.Fatal("invalid MPEG-TS original")
	}
	probe := exec.Command("ffprobe", "-v", "error", "-show_entries", "stream=codec_name,codec_type,width,height", "-of", "json", file)
	p, err := probe.Output()
	if err != nil {
		t.Fatal("ffprobe failed")
	}
	var info struct {
		Streams []struct {
			Codec  string `json:"codec_name"`
			Type   string `json:"codec_type"`
			Width  int    `json:"width"`
			Height int    `json:"height"`
		} `json:"streams"`
	}
	if json.Unmarshal(p, &info) != nil {
		t.Fatal("invalid ffprobe output")
	}
	video, audio := false, false
	for _, s := range info.Streams {
		if s.Type == "video" && s.Codec == "h264" && s.Width > 0 && s.Height > 0 {
			video = true
			t.Logf("Original H.264 %dx%d, %d bytes", s.Width, s.Height, n)
			if want := os.Getenv("IR_SOOP_EXPECTED_RESOLUTION"); want != "" && want != fmt.Sprintf("%dx%d", s.Width, s.Height) {
				t.Fatalf("original resolution differs from requested %s", want)
			}
		}
		if s.Type == "audio" && s.Codec == "aac" {
			audio = true
		}
	}
	if !video || !audio {
		t.Fatal("original must contain H.264 and AAC")
	}
	if err := exec.Command("ffmpeg", "-v", "error", "-nostdin", "-xerror", "-i", file, "-map", "0:v:0", "-map", "0:a:0", "-f", "null", "-").Run(); err != nil {
		t.Fatal("full A/V decode failed")
	}
	t.Logf("Full A/V decode passed, original SHA-256 %x", hash.Sum(nil))
	output := chrome(rec.ID, hex.EncodeToString(hash.Sum(nil)))
	t.Logf("Chrome verification passed: %s", strings.TrimSpace(string(output)))
}
