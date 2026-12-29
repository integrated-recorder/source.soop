# SOOP Grid Core acceptance

This opt-in test records an authorized live broadcast for at least 65 seconds using the current SOOP plugin and an isolated, locally built Core v0.2.6. It creates a temporary owner and private runtime state, binds the Host to a dynamic loopback port, and removes the state and downloaded media on exit. It makes real SOOP requests. Run only where you have permission to record the selected stream.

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

Use a public channel ID or the exact HTTPS play URL, including the broadcast number to pin a specific show. The default anonymous mode accepts no SOOP credentials or stream passwords. The test uses a local build of Core commit `97b3e92c081fc5d140f5c867a1733abc79418925` and the current SOOP source. Signed Linux releases and Docker installations require separate verification.

Chrome signs in, chooses **New recording → SOOP Live → SOOP Grid (MPEG-TS)**, fills the channel and starts recording with no manual title. The test checks the submitted transport and requires Core to report `adapter_id=soop` and at least two committed `mpegts_extent` units after 65 seconds. This exceeds the research tool's one-minute capture limit.

The runner stops the recording through Core's authenticated API and verifies the original's MPEG-TS alignment, H.264/AAC tracks and full FFmpeg decode. Chrome opens the recording page, checks video frames, seeks and verifies the SHA-256 of a second authenticated download. The export listing status is diagnostic only. This test does not run a derivative export. An offline or inaccessible channel, missing tracks or a failed player fails the run.

Set `IR_SOOP_EXPECTED_RESOLUTION=2560x1440` to require this exact frame size in both the original download (ffprobe) and Chrome playback. The check works in either mode. It does not force a different quality or upscale the stream.

## Optional account mode

Set `IR_SOOP_ACCOUNT_ACCEPTANCE=1` in addition to the three variables above. This launches headed Chrome. When the terminal prints the account settings prompt, enter the authorized SOOP account username and password in the isolated Core settings page and save. The runner checks only the two configured flags and continues to **SOOP Grid (account)** automatically. Allow up to 10 minutes for this step. The browser is restricted to the local Core origin and the temporary Core state is removed on exit.

Do not put SOOP credentials in environment variables, command arguments, or files. The runner never reads the settings form values or captures the save request. Account mode requires a desktop session and Google Chrome. The same recording, full decode, playback, seek, and original checks follow.

To compare access to an age-restricted broadcast, first confirm that the SOOP listing reports grade 19 for a specific channel and show number. Set `IR_SOOP_PUBLIC_CHANNEL` to that full HTTPS play URL, `IR_SOOP_ACCOUNT_ACCEPTANCE=1` and `IR_SOOP_AGE_CHANNEL="$IR_SOOP_PUBLIC_CHANNEL"`. Before starting Core, the runner requires anonymous resolution of the same pinned show to return `authentication_required` without a media source. Anonymous rejection alone does not establish the age rating. The signed-in test must still obtain a valid session and recording. No step supplies the broadcaster's password.

## Anonymous results, 2026-12-29 UTC

Two separate public broadcasts, each started in Chrome without a manual title. The local test host ran macOS arm64, Go 1.27.1, Chrome 159.0.8154.113 and FFmpeg 9.1. The SOOP plugin used SDK v0.5.0 and the `internal` Git tree `3d9c9ffcdc28a8cf408c9fde85a60e5855ae3713`.

| Video | Committed units before stop | Original bytes | Player duration | Frames observed in Chrome | Seek |
| --- | ---: | ---: | ---: | ---: | ---: |
| 1280×720 | 32 | 34,360,572 | 66.01 s | 41 | 5.0 s |
| 1920×1080 | 31 | 69,953,296 | 66.43 s | 42 | 5.0 s |

Both runs reported `soop` and `mpegts_extent`, reached `stopped`, passed a full FFmpeg H.264/AAC decode and returned HTTP 200 for the export listing. Chrome sampled playback before and after seeking. Each original was downloaded twice and matched its corresponding digest.

- 720p SHA-256 `ba2aa934a99b4ab367b8e1dbf2ec5d475034a8f9635c764de58c9ad1ba68e6c8`
- 1080p SHA-256 `1fdcae501c64a071548e03e8f06068ec7b3549a75d455c7142dd4e9964c4c234`

Each run captures different live content. These digests identify those temporary downloads only. The checks do not establish multi-hour stability, recovery across a real network outage, or support for restricted broadcasts.

## Signed-in results, 2026-12-29 UTC

Three isolated Core v0.2.6 sessions used SDK v0.5.0, the SOOP `internal` Git tree `6b59a776cf9d1591286e7353e77933a8a2bc5832` (commit `b2f9f0a`) and Chrome 159.0.8154.113 on macOS arm64. The reproducible local adapter build (`go build -trimpath -buildvcs=false`) has SHA-256 `959bd5bcee1cf797266504f6d8d36b5e2d9014115a4d7f658950ccb9ecd4b9ce`. The operator entered the account secrets directly in each temporary Core instance. All recordings used `grid_account` without a manual title or broadcast password.

| Broadcast | Video | Committed units before stop | Original bytes | Player duration | Frames observed in Chrome | Seek |
| --- | --- | ---: | ---: | ---: | ---: | ---: |
| Public fishing stream | 1920×1080 | 38 | 82,988,088 | 78.73 s | 44 | 5.0 s |
| Grade-19 Sudden Attack stream | 1280×768 | 37 | 33,351,388 | 77.76 s | 59 | 5.0 s |
| Grade-19 virtual streamer | 1920×1080 | 32 | 70,417,844 | 65.78 s | 99 | 5.0 s |

For each restricted show, the SOOP listing showed grade 19, no broadcast password and no subscription requirement before and during capture. Anonymous resolution of the same channel and broadcast number returned `authentication_required` with no media. The authorized account successfully opened Grid on each pinned show. The virtual streamer run required `IR_SOOP_EXPECTED_RESOLUTION=1920x1080`. All three runs committed `mpegts_extent` units, reached `stopped`, passed full FFmpeg H.264/AAC decode and passed Chrome playback and seek. Player duration describes the stored media timeline. The frame count samples browser playback, not a full browser decode.

Two independent authenticated downloads of each original matched the following SHA-256 digests.

- Public stream `f94d746ed447471e5e0788fd2c0f65835e36fa0654fac18f3999b7d37c0940ad`
- Grade-19 Sudden Attack stream `6e0723e56f1eb1b30c3360a01e013ea7ec080a974ded1ebd0e8deae430634d2e`
- Grade-19 virtual streamer `472be9199c97854cb6a291715eba0ea70a54a97bf65ce5de2677e8636a86f674`

The temporary settings and recordings were removed after each run. Channel-specific broadcast password reuse and replacement were tested with simulated responses only. These results do not cover live password-protected shows, unattended long-running capture, paid or subscriber-only access, or Linux and Docker runtime behavior.

## High-bitrate capture, 2026-12-29 UTC

The first anonymous 2560×1440 live run committed 30 extents but failed at the manual stop request. That run did not preserve the HTTP status or the final recording state. The harness now reports both and fails if the recording ends before the stop. A second run on the same show, before the mux change, passed with 31 committed extents, 139,167,940 bytes, 66.50 s, 153 Chrome frames, a 5.0 s seek, full decode and matching original SHA-256 `279f155371e7b5ad97f61c5ba7f1b6f62d3a7f5c40318ee5e49511f0b1f47dfa`. The first failure remains unexplained.

An independent synthetic test reproduced a framing defect. Core v0.2.6 looks ahead 64 KiB for program tables and two increasing PCR samples before splitting a transport stream. A large picture can put the second sample outside this window. The updated SOOP mux adds a clock-only packet at repeated tables when there is room for a distinct tick before the next video timestamp. The compressed pictures, audio and presentation timestamps are preserved. Run `go test -count=1 -run TestPeriodicTablesBeforeLargeVideoPictures ./internal/grid/media` for the deterministic packetization regression.

The isolated comparison used nine seconds of FFmpeg `testsrc2` at 2560×1440, H.264 at 16 Mbit/s and silent AAC. A temporary harness fed the access units through the plugin mux and the resulting TS through the unmodified Core v0.2.6 reader. At 30 fps the old mux reached the 8 MiB extent limit after 8,388,560 bytes. The updated mux delivered all 19,171,300 bytes in five extents. At 60 fps the updated mux delivered all 19,103,432 bytes in five extents. Both outputs passed FFmpeg decode and compressed payload comparisons. Twelve synthetic manual stops per rate, including partial TS packets, reached `stopped` and retained a whole-packet prefix. These isolated results do not establish the cause of the first live stop failure.

Relative PTS and DTS matched the inputs for all 270 and 540 video frames respectively and all 423 audio packets per run. The change is confined to the SOOP transport mux. Other MPEG-TS producers can still exceed the Core reader's bounded lookahead.

## Live verification after the mux change

The macOS arm64 binary built from the `internal` tree `df99a266cc1a6a489aa2f9c7fe6ec893a4b5024e` has SHA-256 `12e0d73f56ec6f83e20bc4004ed880dcff0d846086eb3a080d0b68fd85a0f854`. Each run required the exact listed resolution in ffprobe and Chrome. The SOOP listings checked during the test window did not include a grade-19 1440p candidate. Testing these properties separately does not verify that combination.

| Mode | Video | Committed units before stop | Original bytes | Player duration | Frames observed in Chrome | Seek |
| --- | --- | ---: | ---: | ---: | ---: | ---: |
| Anonymous, public | 2560×1440 | 39 | 166,246,896 | 79.27 s | 172 | 5.0 s |
| Account, grade-19 virtual streamer | 1920×1080 | 33 | 72,477,760 | 67.85 s | 202 | 5.0 s |

The signed-in run pinned the same restricted broadcast as the earlier 1080p test. Anonymous access returned `authentication_required` without media. During capture the SOOP listing still reported grade 19 and the anonymous player request still returned `-6` without a ticket. Both recordings reached `stopped`, passed full FFmpeg video and audio decode, played and sought in Chrome and returned matching SHA-256 digests on two downloads per recording.

- Public 1440p `9d47e331860994f26d3495b6912b39af4707e213f8f22809040d33985b5fe07e`
- Grade-19 1080p `5e1cd817a765a20b6588daae474818887d9942123eebcfb5c57fbc745920a79c`

`TestAccountGridRechecksRestrictedOriginalAtOpen` additionally simulates a 1440p grant. It verifies that loss of age authorization or a downgrade to 1080p before opening the producer fails the request.
