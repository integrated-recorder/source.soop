# Integrated Recorder SOOP Source Plugin

[한국어](README.md) | **English**

A first-party Source Plugin that connects SOOP live streams through Adapter Protocol v1.

> [!WARNING]
> **Status: Development / Experimental. Stable Plugin Registry distribution: No.**
>
> HLS can receive a lower resolution than the browser depending on AID issuance. Grid supports progressive H.264 and AAC-LC. Paid and subscriber-only broadcasts are unsupported.

## Record with Grid on Core v0.2.6

The SOOP executable uses `media_stream` from the [Go SDK v0.5.0](https://github.com/integrated-recorder/adapter-sdk-go/releases/tag/v0.5.0). No Python or Streamlink runtime is required.

1. Build the plugin as described below, register it with Core and open **New recording → SOOP Live**.
2. Enter a channel ID or play URL in **Channel**. Choose **Transport → SOOP Grid (MPEG-TS)** for anonymous playback or **SOOP Grid (account)** for signed-in playback. Including a broadcast number pins that particular show.
3. Start the recording. After stopping, open the recording to play, seek or download the original TS.

For the API, use `{"adapter_id":"soop","input":{"channel":"CHANNEL_ID","transport":"grid"}}`. Existing requests and watch rules that omit the transport continue to use HLS.

### Signed-in Grid

1. Under **Sources → SOOP Live → Configuration**, set **SOOP account username** and **SOOP account password**. This is shared adapter configuration. Check which Recorder users can use it.
2. For manual recordings and watches, select **SOOP Grid (account)**, or set `transport` to `grid_account` in the API. Anonymous `grid` ignores SOOP account settings.
3. Only for password-protected broadcasts, enter the separate **Stream password** (1–12 printable ASCII characters). Core's secret state holds one password per channel, bound to the account. Leave it blank to reuse it on the next protected show with that account and channel. Enter a new one to replace it. Omit the broadcast number when watching a channel across shows.

After first-party login, the plugin checks the returned account identity and requests the current broadcast ticket. Age-restricted streams require SOOP to confirm verification. Complete any additional authentication with SOOP directly. The producer rechecks access, broadcast identity and quality before opening the stream. `best` selects the original. A permission failure or resolution mismatch stops the attempt without switching to HLS.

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
| `transport` | Optional input | `hls` (default), `grid` (anonymous) or `grid_account` (signed in) |
| `stream_password` | Secret input | Broadcast password for HLS or signed-in Grid. |
| `quality` | Setting | Defaults to `best`. Supports `worst` or an available preset name/label. `auto` is not selectable. |
| `account_username` | Secret setting | Optional SOOP account username. Supply it with `account_password`. |
| `account_password` | Secret setting | Optional SOOP account password. Supply it with `account_username`. |

If an account is required for HLS (`RESULT=-6`), the adapter logs in and retries. Stream and account secrets are stored through Protocol v1 secret state mutations, namespaced by channel and broadcast so refresh can recover them after the adapter process restarts. They are not added to media metadata or error messages. Media metadata opts into the public channel projection with the stable SOOP login ID and known title. Refresh identity remains in the private metadata envelope. Signed manifest URLs are marked sensitive.

Platform failures, login requirements, and malformed responses are errors, not offline status.

## Platform flow and security

HLS uses SOOP's live API, requests an AID and obtains the manifest from the returned RMD host's `broad_stream_assign.html`. Dynamic platform URLs must use HTTPS and a SOOP/Afreeca domain.

Grid's anonymous Watch and signed-in sessions are isolated from HLS. The dedicated producer signs in independently and obtains a new broadcast ticket. The control process reuses an in-memory session for up to 15 minutes with unchanged credentials and checks the account identity each time. Cookies and tickets stay out of persisted state, stream references and metadata.

The account password goes only to SOOP's HTTPS login endpoint. Native Grid TCP carries session material without an added TLS layer. Use a trusted network and use HTTPS for remote Recorder access.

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
