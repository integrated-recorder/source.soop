# SOOP Grid Core acceptance

This opt-in test records an authorized public live broadcast for at least 65 seconds using the current SOOP plugin and an isolated, locally built Core v0.2.6. It creates a temporary owner and private runtime state, binds the Host to a dynamic loopback port, and removes the state and downloaded media on exit. It makes real SOOP requests. Run only where you have permission to record the selected stream.

## Requirements

- Python 3, Git, tar, Go 1.26 or newer, Node.js with npm, Google Chrome, FFmpeg and ffprobe.
- A local Core repository containing the official `v0.2.6` tag. The runner checks its commit, exports a temporary copy, and runs `npm ci` and `npm run build` there as in the release workflow. The original checkout is left untouched.
- The SOOP module must use the released Adapter SDK v0.5.0 without a replacement. Go dependencies must be available to the build.

## Run

From the SOOP repository root, set the following variables in your shell and run the script.

```sh
export IR_CORE_ROOT=/absolute/path/to/core
export IR_SOOP_PUBLIC_CHANNEL=PUBLIC_CHANNEL_ID
export IR_SOOP_CORE_ACCEPTANCE=1
python3 tests/core-grid/run.py
```

Use a public channel ID or the exact HTTPS play URL, including the broadcast number to pin a specific show. No SOOP credentials or stream passwords are accepted. The test uses a local build of Core commit `97b3e92c081fc5d140f5c867a1733abc79418925` and the current SOOP source. Signed Linux releases and Docker installations require separate verification.

Chrome signs in, chooses **New recording → SOOP Live → SOOP Grid (MPEG-TS)**, fills the channel and starts recording with no manual title. The test checks the submitted transport and requires Core to report `adapter_id=soop` and at least two committed `mpegts_extent` units after 65 seconds. This exceeds the research tool's one-minute capture limit.

The runner stops the recording through Core's authenticated API and verifies the original's MPEG-TS alignment, H.264/AAC tracks and full FFmpeg decode. Chrome opens the recording page, checks video frames, seeks and verifies the SHA-256 of a second authenticated download. The export listing status is diagnostic only. This test does not run a derivative export. An offline or inaccessible channel, missing tracks or a failed player fails the run.

## Live results, 2026-12-29 UTC

Two separate public broadcasts, each started in Chrome without a manual title. The local test host ran macOS arm64, Go 1.27.1, Chrome 159.0.8154.113 and FFmpeg 9.1. The SOOP plugin used SDK v0.5.0 and the `internal` Git tree `3d9c9ffcdc28a8cf408c9fde85a60e5855ae3713`.

| Video | Committed units before stop | Original bytes | Player duration | Frames observed in Chrome | Seek |
| --- | ---: | ---: | ---: | ---: | ---: |
| 1280×720 | 32 | 34,360,572 | 66.01 s | 41 | 5.0 s |
| 1920×1080 | 31 | 69,953,296 | 66.43 s | 42 | 5.0 s |

Both runs reported `soop` and `mpegts_extent`, reached `stopped`, passed a full FFmpeg H.264/AAC decode and returned HTTP 200 for the export listing. Chrome sampled playback before and after seeking. Each original was downloaded twice and matched its corresponding digest.

- 720p SHA-256 `ba2aa934a99b4ab367b8e1dbf2ec5d475034a8f9635c764de58c9ad1ba68e6c8`
- 1080p SHA-256 `1fdcae501c64a071548e03e8f06068ec7b3549a75d455c7142dd4e9964c4c234`

Each run captures different live content. These digests identify those temporary downloads only. The checks do not establish multi-hour stability, recovery across a real network outage, or support for restricted broadcasts.
