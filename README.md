# Integrated Recorder SOOP Source Plugin

**한국어** | [English](README.en.md)

SOOP live stream을 Adapter Protocol v1로 연결하는 first-party Source Plugin입니다.

> [!WARNING]
> **상태: 개발 / 실험 중. Stable Plugin Registry 배포: 아니요.**
>
> HLS는 AID 발급 경로에 따라 브라우저보다 낮은 해상도를 받을 수 있습니다. Grid는 프로그레시브 H.264와 AAC-LC를 지원합니다. 유료·구독자 전용 방송은 지원하지 않습니다.

## Core v0.2.6에서 Grid로 녹화하기

이 브랜치의 SOOP 플러그인은 [Go SDK v0.5.0](https://github.com/integrated-recorder/adapter-sdk-go/releases/tag/v0.5.0)의 `media_stream`을 사용합니다. Python이나 Streamlink를 따로 실행할 필요가 없습니다.

1. 아래 빌드 명령으로 만든 플러그인을 Core에 등록하고 **새 녹화 → SOOP Live**를 선택합니다.
2. **Channel**에 채널 ID 또는 재생 URL을 입력합니다. 방송 번호까지 입력하면 다른 방송으로 바뀔 때 시작을 거부합니다. **Transport**에서 공개 방송은 **SOOP Grid (MPEG-TS)**, 계정으로 시청할 방송은 **SOOP Grid (account)**를 선택합니다.
3. 녹화를 시작합니다. 녹화 종료 후 상세 화면에서 재생·탐색하거나 원본 TS를 내려받을 수 있습니다.

API에서는 `{"adapter_id":"soop","input":{"channel":"CHANNEL_ID","transport":"grid"}}`를 사용합니다. 전송 방식을 생략한 기존 요청과 감시 규칙은 계속 HLS를 사용합니다.

### 계정으로 시청하기

1. **소스 → SOOP Live → 설정**의 **SOOP account username**과 **SOOP account password**에 본인 계정 정보를 저장합니다. 공통 설정은 이 Recorder의 SOOP 플러그인에서 공유하므로 접근 권한을 먼저 확인하세요.
2. 즉시 녹화나 자동 녹화에서 **SOOP Grid (account)**를 선택합니다. API에서는 `transport`에 `grid_account`를 지정합니다. 익명 `grid`는 계정 설정을 사용하지 않습니다.
3. 비밀번호가 설정된 방송에서만 **Stream password**에 방송 비밀번호(인쇄 가능한 ASCII 1~12자)를 입력합니다. 계정 비밀번호와 다른 값입니다. 채널 ID별 비밀 설정에 저장되며, 같은 계정과 채널이면 다음 방송에서 비워 두어도 사용합니다. 새 값을 입력하면 해당 채널의 저장값을 교체합니다. 방송 번호를 생략해야 다음 방송까지 같은 채널을 감시할 수 있습니다.

공식 로그인 성공 후 계정 ID를 대조하고, 현재 방송의 시청 티켓을 요청합니다. 연령 제한 방송은 SOOP에서 인증 완료를 확인한 계정만 진행합니다. 추가 인증은 SOOP에서 직접 완료하세요. 수신을 열 때 방송 번호, 접근 조건과 요청 화질을 다시 확인합니다. `best`는 원본 화질입니다. 권한이 없거나 실제 해상도가 다르면 HLS로 전환하지 않고 중단합니다.

플러그인은 프로그레시브 H.264와 AAC-LC를 재인코딩 없이 MPEG-TS로 묶습니다. PAT/PMT와 필요한 경우 영상 접근 단위 구분자(AUD)를 추가합니다. Core가 이 연속 바이트열을 `mpegts_extent` 단위로 저장합니다. 상위 송신자가 바뀌면 최근 프레임과 대조해 겹친 구간을 한 번만 기록합니다. 연속성을 확인할 수 없으면 중단합니다.

## 역할과 현재 동작

이 standalone executable은 channel 조회를 Core가 호출하는 개별 요청으로 처리하며 녹화기나 polling loop를 실행하지 않습니다.

- `watch`와 `resolve`는 방송을 확인해 HLS 주소 또는 Grid 스트림 참조를 반환합니다.
- `media_stream`은 Grid 연결을 열고 SDK로 MPEG-TS를 전달합니다. 플러그인이 녹화 파일을 쓰거나 수신 포트를 열지 않습니다.
- `metadata`: 같은 broadcast number가 유지되는 동안 현재 title을 보고합니다.
- `refresh`는 HLS에서 HTTP 401/403 이후 새 AID와 manifest를 요청합니다.

Core가 watch 주기를 제어하며 recording, segment 보관, metadata timeline, VOD와 archive integrity를 소유합니다. 이 plugin은 이를 대신하지 않습니다.

## HLS 고화질 선택 제한

SOOP의 browser player에서 더 높은 화질을 선택할 수 있어도, adapter가 AID를 발급받는 경로와 egress 조건에 따라 더 낮은 화질의 manifest assignment를 받을 수 있습니다. 특정 방송의 해상도를 일반적인 제한으로 단정하지 않습니다.

실험 중 AID 발급을 다른 egress로 보냈을 때 1920×1080 stream을 받은 사례가 있었지만, 이는 가능한 경로를 보여준 관찰이지 일반적인 해결책은 아닙니다. 현재 AID 발급 egress만 분리하는 방법을 조사하고 있습니다. 모든 media segment를 proxy하는 방식은 확정된 해결책이 아닙니다. 이 품질 선택 문제가 해결되기 전까지 stable official Registry 배포 대상으로 간주하지 않습니다.

## 입력과 설정

| 항목 | 위치 | 설명 |
| --- | --- | --- |
| `channel` | 필수 입력 | SOOP login ID 또는 `play.sooplive.com`, `play.sooplive.co.kr`, `play.afreecatv.com` URL. URL의 두 번째 경로 segment에 broadcast number를 포함할 수 있습니다. |
| `transport` | 선택 입력 | `hls`(기본값), `grid`(익명), `grid_account`(계정) |
| `stream_password` | secret 입력 | HLS 또는 계정 Grid의 방송 비밀번호입니다. |
| `quality` | 설정 | 기본값은 `best`; `worst` 또는 정확한 SOOP preset 이름/label을 선택할 수 있습니다. `auto`는 제공하지 않습니다. |
| `account_username` | secret 설정 | 선택적 SOOP 계정 이름입니다. `account_password`와 함께 입력합니다. |
| `account_password` | secret 설정 | 선택적 SOOP 계정 비밀번호입니다. `account_username`과 함께 입력합니다. |

HLS에서 인증이 필요한 경우(`RESULT=-6`) adapter는 로그인 후 요청을 재시도합니다. stream 및 계정 secret은 Protocol v1 secret state mutation으로 channel/broadcast별 namespace에 저장되어 adapter process 재시작 후 refresh에 사용할 수 있습니다. 이를 media metadata나 오류 메시지에 넣지 않습니다. 공개 channel projection에는 안정적인 SOOP login ID와 확인된 title만 포함하며 refresh identity는 private metadata envelope에 유지합니다. 서명된 manifest URL은 sensitive로 표시됩니다.

플랫폼 오류, login 요구 또는 malformed response는 offline 상태가 아니라 오류입니다.

## 플랫폼 흐름과 보안

HLS는 SOOP live API에서 방송 상태를 확인하고 AID를 요청합니다. 반환된 RMD 호스트의 `broad_stream_assign.html`에서 manifest URL을 얻습니다. 동적 플랫폼 URL은 HTTPS와 SOOP/Afreeca 도메인을 요구합니다.

Grid의 익명 Watch 요청과 로그인 세션은 HLS 쿠키와 분리됩니다. 계정 모드에서는 녹화 전용 프로세스가 다시 로그인해 해당 방송의 새 티켓을 받습니다. 제어 프로세스는 같은 설정으로 최대 15분 동안 메모리에서 세션을 재사용하며 매번 계정 일치를 확인합니다. 쿠키와 발급 티켓은 저장하거나 스트림 참조와 메타데이터에 넣지 않습니다.

계정 비밀번호는 SOOP 공식 HTTPS 로그인에만 전송됩니다. 이후 Native Grid TCP에는 별도 TLS 계층이 없고 세션 관련 값이 포함됩니다. 신뢰할 수 있는 네트워크에서 사용하고, 원격으로 Recorder에 접속할 때는 HTTPS를 사용하세요.

실행 파일은 stdin에서 Protocol v1 newline-delimited JSON을 받고 stdout에는 protocol frame만 씁니다. 진단은 stderr로 보냅니다. Plugin은 native executable이며 sandbox가 없습니다.

## 개발과 검증

```sh
GOWORK=off go test -race -count=1 ./...
GOWORK=off go vet ./...
GOWORK=off go build -o integrated-recorder-adapter-soop ./cmd/integrated-recorder-adapter-soop
```

녹화 권한이 있는 공개 라이브로 수신만 확인하려면 `IR_SOOP_PUBLIC_CHANNEL=CHANNEL_ID GOWORK=off go test -count=1 -run '^TestPublicGridLive$' ./internal/soop`를 실행하세요. [Core + Chrome 실방송 시험](tests/core-grid/README.md)은 녹화 생성부터 재생, 탐색, 원본 대조까지 검증합니다.

이 저장소는 [Adapter SDK for Go](https://github.com/integrated-recorder/adapter-sdk-go)를 사용합니다. 배포 상태와 release는 [Plugin Registry](https://github.com/integrated-recorder/plugin-registry)에서 확인하세요. 현재 stable official Registry 배포는 없습니다.

## SOOP Native Grid Streamlink 플러그인

Python Streamlink 플러그인은 별도 공개 저장소인 [dltkddnr04/soop-grid-streamlink](https://github.com/dltkddnr04/soop-grid-streamlink)로 이전했습니다. 이 개인 계정 소유 저장소가 플러그인 소스, 테스트, 배포 파일 및 후속 개발의 유일한 Canonical Repository입니다. 플러그인은 Integrated Recorder 생태계에서 시작했으며, 이 저장소의 과거 이력은 원본 provenance로 보존됩니다. 현재 Experimental/Beta 상태와 설치·검증 안내는 [Canonical Repository](https://github.com/dltkddnr04/soop-grid-streamlink)를 확인하세요. Go Adapter/Core와 통합된 구성요소는 아닙니다.

Go 수신기는 [Streamlink 구현](https://github.com/dltkddnr04/soop-grid-streamlink/tree/094c6f7a201fcf52751f30a1edf94fb55c8cc402)을 참고했습니다. [기존 수신 실험](tests/grid-poc/README.md)과 공통 프레임 처리를 공유하며 실험용 도구는 제품 실행에 필요하지 않습니다.

## 생태계와 라이선스

- [Integrated Recorder Core](https://github.com/integrated-recorder/core) — recording과 canonical archive
- [Adapter SDK for Go](https://github.com/integrated-recorder/adapter-sdk-go) — Source Plugin authoring API
- [Plugin Registry](https://github.com/integrated-recorder/plugin-registry) — 승인된 release artifact index
- [source.owncast](https://github.com/integrated-recorder/source.owncast) — 별도 first-party integration

라이선스는 [LICENSE](LICENSE)를 참고하세요.
