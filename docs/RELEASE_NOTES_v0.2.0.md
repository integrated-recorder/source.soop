## SOOP Live v0.2.0

Linux amd64와 arm64용 공식 소스 플러그인입니다. Grid 녹화에는 **Core v0.2.6 이상**이 필요합니다.

- **SOOP Grid (MPEG-TS)**로 공개 방송을 녹화할 수 있습니다. 기존 HLS와 자동 녹화의 기본 전송 방식은 유지됩니다.
- **SOOP Grid (account)**는 SOOP 공식 로그인 후 계정과 방송 시청 권한을 확인합니다. 계정 설정은 이 Recorder의 SOOP 플러그인에서 공유합니다. 방송 비밀번호는 같은 계정과 채널에서만 재사용합니다.
- 원본 영상과 음성을 다시 인코딩하지 않습니다. 고비트레이트 영상에서도 Core가 저장 경계를 찾을 수 있도록 전송 시계 정보를 보강했습니다.

## 설치

Registry 반영 후 **플러그인 → Registry 새로고침 → SOOP Live → 설치**를 선택하세요. 계정이 필요하면 **소스 → SOOP Live → 설정**에 직접 입력한 뒤 새 녹화에서 **SOOP Grid (account)**를 선택하세요. 원격 설정 시 HTTPS를 사용하세요.

## 검증과 제한 사항

- [Core v0.2.6 실방송 시험](https://github.com/integrated-recorder/source.soop/blob/v0.2.0/tests/core-grid/README.md)에서 일반 1440p와 시청 권한이 있는 계정의 19세 제한 1080p 녹화, Chrome 재생·탐색, 전체 디코딩과 원본 해시 일치를 확인했습니다. 실방송 시험은 macOS arm64에서 진행했습니다.
- 첫 일반 1440p 시험의 중지 요청 실패 원인은 미확정입니다. 이후 같은 방송의 재시험은 통과했습니다. 19세 제한 1440p, 실제 방송 비밀번호, 장시간 연속 녹화는 별도 검증이 필요합니다.
- Grid는 프로그레시브 H.264와 AAC-LC를 지원합니다. 유료·구독자 전용 방송은 지원하지 않습니다. HLS는 플랫폼이 더 낮은 화질을 배정할 수 있습니다.
- 계정 비밀번호는 SOOP의 HTTPS 로그인에만 사용합니다. 이후 Grid TCP 연결은 별도 TLS 없이 세션 데이터를 전송하므로 신뢰할 수 있는 네트워크에서 사용하세요.

## 파일 확인

다운로드 디렉터리에서 `sha256sum -c SHA256SUMS`로 두 파일을 확인하거나 `gh attestation verify <다운로드한 파일> --repo integrated-recorder/source.soop`로 개별 실행 파일의 빌드 출처를 확인하세요.
