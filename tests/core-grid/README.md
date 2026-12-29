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

Two new isolated Core v0.2.6 sessions used SDK v0.5.0, the SOOP `internal` Git tree `6b59a776cf9d1591286e7353e77933a8a2bc5832` and Chrome 159.0.8154.113 on macOS arm64. The reproducible local adapter build (`go build -trimpath -buildvcs=false`) has SHA-256 `959bd5bcee1cf797266504f6d8d36b5e2d9014115a4d7f658950ccb9ecd4b9ce`. The operator entered the account secrets directly in each temporary Core instance. Both recordings used `grid_account` without a manual title or broadcast password.

| Broadcast | Video | Committed units before stop | Original bytes | Player duration | Frames observed in Chrome | Seek |
| --- | --- | ---: | ---: | ---: | ---: | ---: |
| Public fishing stream | 1920×1080 | 38 | 82,988,088 | 78.73 s | 44 | 5.0 s |
| Grade-19 Sudden Attack stream | 1280×768 | 37 | 33,351,388 | 77.76 s | 59 | 5.0 s |

The SOOP listing showed grade 19, no broadcast password and no subscription requirement for the second show before and during the test. Anonymous resolution of that same channel and broadcast number returned `authentication_required` with no media. The authorized account successfully opened Grid on the pinned show. Both runs committed `mpegts_extent` units, reached `stopped`, passed full FFmpeg H.264/AAC decode and passed Chrome playback and seek. Player duration describes the stored media timeline. The frame count samples browser playback, not a full browser decode.

Two independent authenticated downloads of each original matched the following SHA-256 digests.

- Public stream `f94d746ed447471e5e0788fd2c0f65835e36fa0654fac18f3999b7d37c0940ad`
- Grade-19 stream `6e0723e56f1eb1b30c3360a01e013ea7ec080a974ded1ebd0e8deae430634d2e`

The temporary settings and recordings were removed after each run. Channel-specific broadcast password reuse and replacement were tested with simulated responses only. These results do not cover live password-protected shows, unattended long-running capture, paid or subscriber-only access, or Linux and Docker runtime behavior.
