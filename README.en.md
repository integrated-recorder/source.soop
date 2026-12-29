# Integrated Recorder SOOP Source Plugin

[한국어](README.md) | **English**

A first-party Source Plugin that connects SOOP live streams through Adapter Protocol v1.

> [!WARNING]
> **Status: Development / Experimental. Stable Plugin Registry distribution: No.**
>
> HLS can receive a lower resolution than the browser depending on AID issuance. Grid supports public H.264/AAC broadcasts only.

## Record with Grid on Core v0.2.6

The SOOP executable uses `media_stream` from the [Go SDK v0.5.0](https://github.com/integrated-recorder/adapter-sdk-go/releases/tag/v0.5.0). No Python or Streamlink runtime is required.

1. Build the plugin as described below, register it with Core and open **New recording → SOOP Live**.
2. Enter a channel ID or play URL in **Channel**. Choose **Transport → SOOP Grid (MPEG-TS)**. Including the broadcast number pins that particular show.
3. Start the recording. After stopping, open the recording to play, seek or download the original TS.

For the API, use `{"adapter_id":"soop","input":{"channel":"CHANNEL_ID","transport":"grid"}}`. Existing requests and watch rules that omit the transport continue to use HLS.

Grid uses anonymous public access only. The plugin rechecks access, broadcast identity and quality when opening the stream. `best` selects the original. A permission failure or a resolution mismatch stops the attempt without switching to HLS.

The receiver muxes progressive H.264 and AAC-LC into MPEG-TS without re-encoding. It supplies PAT/PMT and inserts access unit delimiters when missing. Core stores the continuous stream as `mpegts_extent` units. On a parent change, the receiver compares recent frames to avoid writing repeated content and interrupts capture if continuity cannot be established.

## Role and current capabilities

Core initiates channel checks and owns the watch schedule.

- `watch` and `resolve` check the broadcast and return an HLS URL or Grid stream reference.
- `media_stream` opens a Grid connection and delivers MPEG-TS through the SDK. The receiver does not open a listening port or write recording files.
- `metadata` reports the title while the broadcast number still matches.
- `refresh` requests a new AID and HLS manifest after HTTP 401/403.

Core manages recording, storage, the metadata timeline, VOD and archive integrity.

## HLS quality limitation

Even when the browser player can select a higher quality, the adapter may receive a lower-quality manifest assignment depending on the AID issuance route and egress conditions. A resolution observed on one broadcast is not presented as a general limit.

An experiment using a different egress for AID issuance returned a 1920×1080 stream. This shows a possible route, not a general fix. Work is underway to investigate separating AID-issuance egress. Proxying every media segment is not an established solution. Until quality selection is resolved, this plugin is not considered ready for stable official Registry distribution.

## Inputs and settings

| Field | Location | Description |
| --- | --- | --- |
| `channel` | Required input | SOOP login ID or a `play.sooplive.com`, `play.sooplive.co.kr`, or `play.afreecatv.com` URL. A URL may include a broadcast number as its second path segment. |
| `transport` | Optional input | `hls` (default) or `grid` |
| `stream_password` | Secret input | Optional password for a protected HLS broadcast. |
| `quality` | Setting | Defaults to `best`. Supports `worst` or an available preset name/label. `auto` is not selectable. |
| `account_username` | Secret setting | Optional SOOP account username. Supply it with `account_password`. |
| `account_password` | Secret setting | Optional SOOP account password. Supply it with `account_username`. |

If an account is required for HLS (`RESULT=-6`), the adapter logs in and retries. Stream and account secrets are stored through Protocol v1 secret state mutations, namespaced by channel and broadcast so refresh can recover them after the adapter process restarts. They are not added to media metadata or error messages. Media metadata opts into the public channel projection with the stable SOOP login ID and known title. Refresh identity remains in the private metadata envelope. Signed manifest URLs are marked sensitive.

Platform failures, login requirements, and malformed responses are errors, not offline status.

## Platform flow and security

HLS uses SOOP's live API, requests an AID and obtains the manifest from the returned RMD host's `broad_stream_assign.html`. Dynamic platform URLs must use HTTPS and a SOOP/Afreeca domain.

Grid uses a separate anonymous watch request isolated from HLS login sessions. Access tickets stay out of stream references and metadata. Reception requires outbound TCP connections.

The executable reads Protocol v1 newline-delimited JSON from stdin and writes protocol frames only to stdout; diagnostics go to stderr. The plugin is a native executable and is not sandboxed.

## Development and verification

```sh
GOWORK=off go test -race -count=1 ./...
GOWORK=off go vet ./...
GOWORK=off go build -o integrated-recorder-adapter-soop ./cmd/integrated-recorder-adapter-soop
```

For a public broadcast you have permission to record, run `IR_SOOP_PUBLIC_CHANNEL=CHANNEL_ID GOWORK=off go test -count=1 -run '^TestPublicGridLive$' ./internal/soop` to check reception. The [Core + Chrome acceptance test](tests/core-grid/README.md) also checks recording, playback, seeking and original integrity.

This repository uses the [Adapter SDK for Go](https://github.com/integrated-recorder/adapter-sdk-go). See the [Plugin Registry](https://github.com/integrated-recorder/plugin-registry) for distribution status and releases. There is no stable official Registry distribution at this time.

## SOOP Native Grid Streamlink plugin

The Python Streamlink plugin has moved to the public personal repository [dltkddnr04/soop-grid-streamlink](https://github.com/dltkddnr04/soop-grid-streamlink). That repository is the sole Canonical Repository for plugin source, tests, distributions, and future development. The project began in the Integrated Recorder ecosystem; this repository's prior history remains as provenance. Check the [Canonical Repository](https://github.com/dltkddnr04/soop-grid-streamlink) for its current Experimental/Beta status, installation, and validation guidance. It is not integrated into the Go Adapter or Core.

The Go receiver follows the [Streamlink reference](https://github.com/dltkddnr04/soop-grid-streamlink/tree/094c6f7a201fcf52751f30a1edf94fb55c8cc402) and shares wire handling with the [research tools](tests/grid-poc/README.md). Those tools are not runtime dependencies.

## Ecosystem and license

- [Integrated Recorder Core](https://github.com/integrated-recorder/core) — recording and canonical archives
- [Adapter SDK for Go](https://github.com/integrated-recorder/adapter-sdk-go) — Source Plugin authoring API
- [Plugin Registry](https://github.com/integrated-recorder/plugin-registry) — approved release artifact index
- [source.owncast](https://github.com/integrated-recorder/source.owncast) — a separate first-party integration

See [LICENSE](LICENSE) for the license.
