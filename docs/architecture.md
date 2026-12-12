# dkctl 아키텍처

dkctl은 CGO 없이 빌드하는 Go 바이너리 하나입니다. 다음 네 가지가 들어 있습니다.

| 구성 요소 | 패키지 | 역할 |
|---|---|---|
| 내장 kubectl | `internal/dispatch`, `internal/kubectlx`, `internal/shim` | `k8s.io/kubectl/pkg/cmd` v0.37.4(kubectl v1.37.4)를 upstream과 같은 순서로 실행 |
| k9s 포크 | `internal/tui`, `internal/k9scfg` | `github.com/ideyedi/dkctl-k9s`(k9s v0.60.0 + 패치 P1~P4)를 `dkctl tui`로 실행 |
| EKS 인증 | `internal/awsprof`, `internal/eksauth` | kubeconfig exec 플러그인 `dkctl eks token`. aws-sdk-go-v2로 토큰을 직접 발급 |
| 표준 설정 | `internal/standard`, `internal/catalog`, `internal/userconfig`, `internal/kubeconfig` | Git 저장소를 받아 검증하고 전용 kubeconfig와 k9s 설정을 생성 |

공통 패키지는 다음과 같습니다.

- `internal/home`: dkctl 홈 경로 계산
- `internal/fsutil`: 원자적 쓰기, 디렉터리 스왑, 파일 잠금
- `internal/logx`: stderr 전용 slog 로거
- `internal/buildinfo`: 버전과 빌드 기본값
- `internal/cli`: cobra 명령

관련 문서:

- [user-guide.md](user-guide.md)
- [standard-repo.md](standard-repo.md)
- [eks-prerequisites.md](eks-prerequisites.md)
- [k9s-fork.md](k9s-fork.md)

## 1. 실행 흐름

```
main()
 └─ dispatch.Resolve(os.Args)
     ├─ argv[0]이 kubectl(.exe)            ─┐
     ├─ os.Args[1] == "kubectl"             ├─ kubectlx.Run(args)   ← 내장 kubectl
     ├─ __complete / __completeNoDesc kubectl┘
     └─ 그 밖                               ─→ cli.Execute(args)    ← cobra 루트
                                                ├─ tui      → tui.Run → k9scmd.ExecuteArgs
                                                ├─ eks token→ eksauth.Issuer.Token
                                                ├─ config sync/apply/status → standard
                                                └─ use / clusters / login / auth / doctor / env / shim / cache / version
```

- kubectl 커맨드 객체는 kubectl 모드로 분기했을 때만 만듭니다. 생성 과정에서 kuberc 처리나 플러그인 탐색 때문에 `os.Exit`가 일어날 수 있기 때문입니다.
- `kubectl`과 `tui` 하위 명령은 `DisableFlagParsing`입니다. 인자 앞부분의 `--home`, `--log-level`은 `cli.StripGlobalFlags`가 직접 소비합니다.

### 1.1 kubectl 모드 (`kubectlx.Run`)

1. dkctl 홈을 해석합니다(`--home` → `DKCTL_HOME` → `<사용자 홈>/.dkctl`).
   - 경로에 OS 경로 목록 구분자(Unix `:`, Windows `;`)가 있으면 거부합니다. KUBECONFIG 체인이 깨지기 때문입니다.
2. argv[0]이 `kubectl`(shim 경유)이면 shim 신선도를 검사합니다(stat 2회). 오래됐으면 경고 한 줄만 출력합니다.
3. `os.Args = ["kubectl", args...]`로 바꿉니다. `SetArgs`는 쓰지 않아 kuberc 별칭 재작성이 유지됩니다.
4. `KUBECACHEDIR`가 비어 있으면 `<dkctl 홈>/cache/kube`로 설정합니다. 설정하지 않으면 kubectl과 k9s가 discovery 캐시로 `~/.kube/cache`를 만들어 사용자 디렉터리에 쓰게 됩니다.
5. KUBECONFIG 체인을 설정합니다(3절).
6. pre-run 훅으로 rw 표시를 처리합니다(6절).
7. upstream `cmd/kubectl/kubectl.go`와 같은 순서로 실행합니다.
   - `NewDefaultKubectlCommandWithArgs`에 다음 ConfigFlags를 줍니다: DeprecatedPassword, discovery burst 300, QPS 50, WarningPrinter.
   - 그 뒤 `RunNoErrOutput`, `util.CheckErr` 순입니다.
8. PluginHandler 래퍼는 플러그인 env의 `KUBECTL_PATH`를 shim 경로(`~/.dkctl/bin/kubectl`)로 바꿉니다.
   - shim을 만들 수 없으면 `KUBECTL_PATH`를 지웁니다.
   - Windows에서는 플러그인 종료 코드를 그대로 전달합니다(upstream은 1로 뭉갭니다).

### 1.2 `dkctl tui`

1. `--dkctl-k9s-dir`를 인자에서 뺍니다. 나머지 인자는 nil이 아닌 슬라이스로 k9s에 넘깁니다.
2. 표준 설정의 대화형 공통 처리를 합니다.
   - 중단된 sync를 복구합니다.
   - 마지막 sync가 7일보다 오래됐으면 안내합니다(24시간에 한 번).
   - kubeconfig의 exec command 경로를 검사합니다.
   - 표준 설정이 있는데 k9s 디렉터리가 없으면 `standard/.lock`을 잡고 apply합니다.
3. 강제 키를 보장합니다. 표준 설정이 없어도 `config.yaml`에 `k9s.skipLatestRevCheck: true`, `k9s.imageScans.enable: false`를 넣습니다.
4. 환경변수를 설정합니다.
   - `K9S_CONFIG_DIR`, `K9S_LOGS_DIR`: 사용자가 설정한 값이 있어도 덮어씁니다.
   - `KUBECACHEDIR`: 비어 있을 때만 설정합니다.
   - KUBECONFIG 체인.
   - `shim.Ensure()` 후 PATH 맨 앞에 `~/.dkctl/bin`을 넣습니다.
5. 사전 토큰 발급: 적용 컨텍스트(`--context`, 없으면 current-context)가 dkctl 소유이면 프로세스 안에서 `eksauth`로 토큰을 받습니다.
   - MFA 입력이나 SSO 안내는 여기서, TUI가 뜨기 전에 나옵니다.
   - k9s의 `info`/`version`/`help`/`completion`과 `-h`에서는 건너뜁니다.
6. `DKCTL_NONINTERACTIVE=1`을 설정합니다.
   - client-go는 exec 플러그인의 interactiveMode가 IfAvailable이고 stdin이 TTY이면 터미널 stdin을 플러그인에 넘깁니다. 그러면 tcell과 입력을 다툽니다.
   - 이 변수가 있으면 `dkctl eks token`은 프롬프트 없이 즉시 실패합니다.
7. 적용 컨텍스트가 rw이고 stderr가 TTY이면 `[rw] <context>`를 출력합니다.
8. 마지막으로 다음을 차례로 호출합니다.
   - `k9scmd.SetKubectl(<dkctl 절대 경로>, "kubectl")` (P3/P4)
   - `k9scmd.SetupLogging(args)` (P2: klog를 k9s 로그 파일로 보냄)
   - `k9scmd.ExecuteArgs("dkctl tui", args)` (P1)

k9s 포크 패치는 다음과 같습니다.

| 패치 | 공개 API | 목적 |
|---|---|---|
| P1 | `ExecuteArgs(use, args)`, `ValidateConfig(kind, data)` | `os.Args`를 읽지 않는 진입점과 k9s JSON 스키마 검증 |
| P2 | `SetupLogging(args)` | import만으로 로그 디렉터리를 만들지 않게 하고, klog를 전용 FlagSet으로 초기화 |
| P3 | `SetKubectl(bin, prefix...)` | edit/exec/attach/cp/노드 셸/apply/delete의 외부 kubectl 호출을 `dkctl kubectl`로 |
| P4 | (P3 resolver 사용) | `command: kubectl` 플러그인을 `dkctl kubectl`로 |

P5(컨텍스트별 스킨)는 필요 없습니다. v0.60.0이 컨텍스트별 `config.yaml`의 `k9s.skin`을 컨텍스트 전환 시 적용하는 것을 확인했습니다. 자세한 내용은 [k9s-fork.md](k9s-fork.md)를 봅니다.

### 1.3 EKS 토큰 (`dkctl eks token`)

kubeconfig의 각 dkctl user는 아래 exec 플러그인을 씁니다.

```yaml
exec:
  apiVersion: client.authentication.k8s.io/v1
  command: <dkctl 절대 경로>          # EvalSymlinks(os.Executable())
  args: [eks, token, --cluster-name, <eksName>, --region, <region>, --profile, <profile>]
  env: [{name: DKCTL_HOME, value: <해석된 홈 절대 경로>}]
  interactiveMode: IfAvailable
```

1. 토큰 캐시를 확인합니다(`cache/eks/<sha256>.json`). 만료까지 60초 이상 남았으면 그대로 씁니다.
2. 캐시가 없거나 만료가 가까우면 `config.LoadDefaultConfig(WithSharedConfigProfile(profile), WithRegion(region))`로 자격증명을 얻습니다.
   - MFA assume-role 프로필은 자격증명 파일 캐시(`cache/aws/<sha256>.json`)를 먼저 봅니다.
3. `sts.PresignClient`로 `GetCallerIdentity`를 서명합니다.
   - 헤더는 `x-k8s-aws-id: <eksName>`, `X-Amz-Expires: 60`입니다.
   - 토큰은 `k8s-aws-v1.` + base64url(URL)입니다.
   - presign 방식은 aws-iam-authenticator에서 가져왔습니다(파일 헤더와 NOTICE에 출처를 적었습니다).
4. 만료 시각은 `min(서명 시각 + 14분, 자격증명 만료 - 1분)`입니다.
   - 계산 결과가 2분 미만이면 자격증명을 강제로 갱신합니다.
   - 갱신 후에도 2분 미만이면 오류로 끝납니다.
5. stdout에는 ExecCredential JSON 하나만 씁니다. 프롬프트와 안내, 로그는 모두 stderr로 갑니다.

이 명령은 dkctl 설정 파일을 읽지 않습니다. 셸의 `AWS_PROFILE`, `AWS_ACCESS_KEY_ID`는 무시하고, `AWS_CONFIG_FILE`, `AWS_SHARED_CREDENTIALS_FILE`, `AWS_ENDPOINT_URL_STS`, `AWS_CA_BUNDLE`은 따릅니다.

SDK 동작 확인 결과는 다음과 같습니다.

- STS v2는 기본으로 리전 엔드포인트 `sts.<region>.amazonaws.com`을 씁니다.
- SDK는 `~/.aws/cli/cache`를 쓰지 않습니다. 그래서 MFA assume-role 자격증명은 dkctl이 자체 캐시에 둡니다.
- `~/.aws/sso/cache`에는 SDK가 이미 있는 `sso_session` 토큰을 갱신할 때만 씁니다. dkctl 자신은 쓰지 않습니다.

### 1.4 표준 설정 (`config sync` / `config apply`)

```
git (staging .staging-<rand>) ─→ 서명 검증 ─→ 매니페스트(sha256) ─→ .git 삭제 ─→ 검증
     ─→ [보안 확인 필요] 비교 ─→ SwapDir(current ↔ .old-<ts>) ─→ apply(같은 잠금 안)
     ─→ state.json, config.yaml(고정값) 저장 ─→ .old-* 삭제
apply: current/ 무결성 확인 ─→ kubeconfig.Generate + Write ─→ k9scfg.Render ─→ appliedAt
```

**git 호출**은 `standard` 패키지의 한 곳에서만 조립합니다.

- 위치 인자 앞에 항상 `--`를 넣습니다.
- `-c core.autocrlf=false -c protocol.ext.allow=never`를 붙이고, Windows에서는 `core.longpaths=true`도 붙입니다.
- 환경변수는 `GIT_ALLOW_PROTOCOL=https:ssh:file`, `LC_ALL=C`입니다. stdin이 터미널이 아니면 `GIT_TERMINAL_PROMPT=0`, `GCM_INTERACTIVE=never`도 설정합니다.
- 타임아웃은 clone/fetch 120초, ls-remote 15초입니다.

**서명 검증**은 `//go:embed`로 넣은 `internal/standard/trust/allowed_signers`로 합니다.

- 이 파일이 비어 있는 빌드는 검증을 건너뛰고 경고를 출력합니다.
- 테스트 바이너리(`-tags dkctltest`)에서만 `DKCTL_TEST_ALLOWED_SIGNERS`로 이 값을 바꿀 수 있습니다.
  - 빈 파일을 가리키면 검증을 끕니다. 변수가 없으면 내장 파일을 씁니다.
  - 그래서 sync 통합 테스트는 `-tags 'integration dkctltest'`로 실행합니다. 태그 없이 실행하면 이 테스트들은 건너뜁니다.
- HEAD 커밋의 서명은 SSH 서명이어야 합니다. OpenPGP·X.509 서명이나 서명 없는 커밋은 종료 코드 14로 거부합니다. 사용자 gpg 키링으로 검증되는 일이 없도록 `verify-commit`에서 gpg 프로그램 경로를 모두 막습니다.

**kubeconfig 생성**(`internal/kubeconfig`)은 dkctl 소유 항목만 다시 만듭니다.

- dkctl 소유 항목: `dkctl-` 접두사의 cluster와 user, 그리고 user가 `dkctl-`인 context.
- dkctl kubeconfig에 사용자가 추가한 항목, 각 dkctl 컨텍스트의 namespace, current-context는 보존합니다.
- current-context는 체인 어디에도 없는 이름일 때만 첫 클러스터의 ro로 바꿉니다.

**k9s 렌더링**(`internal/k9scfg`)은 다음과 같이 합니다.

- 전역 파일은 표준 위에 `overrides/k9s`를 깊게 병합합니다.
- `plugins/*.yaml`은 하나로 병합하고 `x-dkctl-os` 필터를 적용합니다.
- 스킨을 복사합니다.
- 컨텍스트별 hotkeys/aliases/plugins를 씁니다. rw 컨텍스트의 컨텍스트별 `config.yaml`에는 `k9s.skin` 키 하나만 넣습니다.
- 관리 목록은 `.dkctl-managed.json`에 남깁니다.
- 목록에서 빠진 파일은 경로 안전성을 확인한 뒤에만 지웁니다. 절대경로, `..`, 심볼릭 링크를 거치는 경로는 지우지 않고 경고합니다.
- 강제 키는 마지막에 덮어씁니다.

규칙의 자세한 내용은 [standard-repo.md](standard-repo.md)를 봅니다.

## 2. dkctl 홈 레이아웃

```
~/.dkctl/                          # DKCTL_HOME (0700)
├── config.yaml                    # UserConfig: standard.repo/ref 고정, 프로필 오버라이드
├── kubeconfig                     # 전용 kubeconfig. sync 전에도 빈 Config로 항상 존재
├── k9s/                           # K9S_CONFIG_DIR
│   ├── config.yaml, hotkeys.yaml, aliases.yaml, plugins.yaml, views.yaml
│   ├── skins/<name>.yaml
│   ├── clusters/dkctl-<cluster>/<cluster>-ro|rw/{config,hotkeys,aliases,plugins}.yaml
│   └── .dkctl-managed.json
├── overrides/k9s/                 # 개인 k9s 오버라이드(표준 위에 병합)
├── standard/
│   ├── current/                   # 표준 저장소 내용(.git 제외)
│   ├── state.json                 # formatVersion, repo(redact), ref, commit, syncedAt, appliedAt, files 매니페스트
│   ├── .stale-warned
│   └── .lock
├── cache/
│   ├── eks/<sha256>.json(.lock)   # EKS 토큰
│   ├── aws/<sha256>.json(.lock)   # MFA assume-role 임시 자격증명
│   └── kube/                      # KUBECACHEDIR (discovery/http 캐시)
├── bin/kubectl(.exe), .shim.json  # shim
└── logs/k9s/                      # K9S_LOGS_DIR
```

- 디렉터리는 0700, 파일은 0600입니다.
- Unix에서는 dkctl 홈과 `cache/`가 현재 uid 소유이고 group/other 쓰기 권한이 없어야 합니다. 아니면 경고하고 그 실행에서는 캐시를 쓰지 않습니다.
- 캐시 파일은 심볼릭 링크를 따라가지 않습니다(`Lstat`).
- state.json의 `formatVersion`이 이 바이너리가 아는 값보다 크면(다운그레이드) `config sync`를 뺀 명령이 오류로 끝납니다.

## 3. 설정 격리와 KUBECONFIG 체인

dkctl은 아래 경로에 쓰지 않습니다(D10). 통합·e2e 테스트의 불변 검사가 이를 보장합니다.

- `~/.kube/config`와 `KUBECONFIG`가 가리키는 사용자 파일
- `~/.kube/kuberc`, `~/.kube/cache`
- `~/.aws/*`
- XDG 기준 k9s 설정·데이터·상태·캐시 디렉터리

kubectl 모드, shim, `dkctl tui`, `dkctl env`는 다음 체인을 씁니다.

```
KUBECONFIG = ~/.dkctl/kubeconfig <구분자> (기존 KUBECONFIG 중 존재하는 파일들, 없으면 존재할 때만 ~/.kube/config)
```

- 다음 경우에는 체인을 설정하지 않습니다: `--kubeconfig`를 줬을 때, `DKCTL_KUBECONFIG_MODE=passthrough`일 때.
- 중복 항목은 한 번만 넣습니다.
- dkctl kubeconfig가 없으면 빈 Config를 O_EXCL로 먼저 만듭니다.

### kubectl config 기록 위치 (client-go clientcmd에서 확인한 실제 동작)

| 동작 | 기록되는 파일 |
|---|---|
| `use-context`(current-context 변경) | 체인에서 **처음으로 존재하는 파일**(`writeCurrentContext` → `GetDefaultFilename`) → 항상 dkctl kubeconfig. 이미 current인 컨텍스트로 바꾸면 아무것도 쓰지 않음 |
| 기존 context/cluster/user 수정(`set-context --current --namespace`, `delete-context` 등) | 그 항목이 정의된 파일(`LocationOfOrigin`). 사용자 파일의 컨텍스트면 **사용자 파일이 수정됨**(D10 예외. 사용자가 직접 실행한 kubectl의 upstream 동작) |
| 새 항목 추가(`set-context new`, `aws eks update-kubeconfig`, `kind create cluster` 등) | 체인의 첫 파일 → dkctl kubeconfig |

명세 5.5.3은 `use-context`의 기록 위치를 "current-context를 가진 첫 파일"로 적었습니다. 실제 규칙은 "처음으로 존재하는 파일"입니다. dkctl kubeconfig가 항상 존재하므로 결과는 같습니다.

`apply`는 dkctl kubeconfig에 추가된 사용자 항목과, 사용자 파일 컨텍스트를 가리키는 current-context를 그대로 둡니다.

## 4. 잠금

| 잠금 | 대기 | 잡는 쪽 |
|---|---|---|
| `standard/.lock` | sync·apply·use·tui 자동 apply는 30초. 시작 시 복구는 대기 없이 한 번만 시도 | 표준 설정 교체와 적용 |
| `<kubeconfig>.lock` | 10초 | kubeconfig 쓰기. client-go `kubectl config`와 같은 규약(O_EXCL 생성, 끝나면 삭제) |
| `cache/eks/<key>.json.lock` | 10초 | 토큰 서명. 병렬 프로세스가 한 번만 서명. 시간이 초과되면 캐시 없이 계속 |
| `cache/aws/<key>.lock` | 130초 | MFA 프롬프트. 한 프로세스만 묻고, 잠금을 얻은 뒤 캐시를 다시 확인 |

중단 복구(6.2.6) 규칙은 다음과 같습니다.

- `current/`가 없고 `.old-*`가 있으면 가장 최근 것을 되돌립니다.
- 둘 다 있으면 매니페스트와 비교합니다. 일치하면 `.old-*`를 지우고, 다르면 `.old-*`를 되돌린 뒤 apply를 권합니다.
- 24시간 지난 `.staging-*`는 지웁니다.

## 5. 캐시

- **토큰 캐시:** 만료까지 60초 이상 남았으면 재사용합니다.
- **자격증명 캐시:** `role_arn`과 `mfa_serial`이 함께 있는 프로필만 대상입니다. 만료까지 5분 이상 남았으면 재사용합니다. 정적 키와 SSO 프로필은 캐시하지 않습니다.
- **Unix:** 권한이 0600보다 넓거나, 소유자가 다르거나, 심볼릭 링크인 캐시 파일은 무시하고 지웁니다.
- **Windows:** 파일 내용 전체를 DPAPI(CurrentUser)로 암호화합니다. 복호화에 실패하면 버립니다.
- **삭제:** `dkctl cache clear`는 `cache/` 전부를 지우고, `--cluster`를 주면 그 클러스터의 ro/rw 프로필 캐시만 지웁니다.

## 6. rw 표시

- kubectl 모드와 `dkctl tui` 시작 시 다음 조건을 모두 만족하면 stderr에 `[rw] <context>` 한 줄을 씁니다.
  - 적용 컨텍스트가 dkctl rw 컨텍스트(user `dkctl-*-rw`)
  - stderr가 TTY
- 파이프나 스크립트에서는 출력하지 않습니다. 명령을 막지는 않습니다.
- `dkctl clusters`와 `dkctl doctor`는 current-context가 rw이면 경고합니다.

## 7. 네트워크

dkctl이 여는 외부 연결은 다음뿐입니다.

- `config sync`, `config status --check-remote`: 시스템 `git`으로 표준 설정 저장소에 연결.
- `eks token`, `login`, `auth whoami`: STS(`GetCallerIdentity`, MFA 프로필의 `AssumeRole`). SSO 프로필이면 SDK가 SSO 포털에 연결합니다.
- `login`: SSO 프로필이면 `aws sso login`을 실행합니다.
- kubectl/k9s: kubeconfig에 있는 API 서버.

k9s의 외부 호출은 둘 다 강제 키로 막습니다.

- GitHub 릴리스 확인(api.github.com): `skipLatestRevCheck: true`
- 이미지 취약점 스캔과 grype DB 다운로드: `imageScans.enable: false`

grype, syft, helm 패키지는 k9s `internal/vul`, `internal/dao`, `internal/render`가 빌드 태그 없이 import합니다. 그래서 바이너리에 링크되어 있지만, 위 설정 때문에 실행되지 않습니다. 포크 패치 없이 이 의존성을 뺄 수는 없습니다.

텔레메트리, 원격 로그, 자동 업데이트는 없습니다.

## 8. 보안 규칙

- EKS 토큰 본문은 어떤 로그 레벨에서도 출력하지 않습니다. 식별이 필요하면 `eksauth.TokenFingerprint`가 만든 `k8s-aws-v1.…(len=<N>, sha256:<앞 8자>)`만 씁니다.
- 다음 값은 출력하지 않습니다.
  - SecretAccessKey, SessionToken
  - MFA 코드
  - SSO 토큰
  - 캐시 내용

  AccessKeyID는 앞 4자와 뒤 4자만 씁니다.
- URL은 `standard.RedactURL`(userinfo → `***`, 쿼리 제거)을 거친 뒤에만 출력하거나 저장합니다. 대상은 로그, `config status`, state.json, 오류 메시지입니다.
- git stderr는 `RedactGitStderr`로 줄 단위로 치환합니다.
- aws-sdk-go-v2 `ClientLogMode`는 항상 0입니다.
- 표준 설정 저장소 내용으로 엔드포인트 허용 목록(`*.eks.amazonaws.com`, `*.eks.amazonaws.com.cn`)을 넓힐 수 없습니다. `DKCTL_EXTRA_ENDPOINT_HOSTS`는 테스트용이며, 설정되어 있으면 매번 경고합니다.

## 9. 테스트 계층

| 계층 | 명령 | 내용 |
|---|---|---|
| 단위 | `go test ./...` | 디스패치, 전역 플래그, env 따옴표, 체인, 카탈로그 검증, kubeconfig 생성, 토큰 형식·만료 경계, 캐시 보호, git 오류 분류, redact, 매니페스트, k9s 병합·경로 안전성 |
| 통합 | `go test -tags 'integration dkctltest' ./test/integration/...` | 실제 바이너리 실행. kubectl 플러그인·kuberc·config 기록 위치, 가짜 STS(`AWS_ENDPOINT_URL_STS`)와 PTY MFA, 가짜 TLS API 서버로 exec 플러그인 전체 경로, 로컬 `file://` 저장소로 sync/apply/복구/서명(테스트 SSH 키), use/clusters/login(가짜 `aws`) |
| e2e | `go test -tags e2e ./test/e2e/...` | kind 클러스터(`kindest/node:v1.37.0`, 별도 kubeconfig). kubectl get/apply/delete, 완성, PTY로 k9s를 띄워 namespace 목록 확인 후 `:q` 종료 |
| 불변 검사 | `test/testenv.AssertUntouched` | 테스트마다 가짜 HOME/XDG/AWS 환경을 쓰고, 끝날 때 `~/.kube`(cache 포함), `~/.aws`, OS별 k9s 기본 디렉터리가 바뀌지 않았는지 확인 |
| 수동 | [user-guide.md의 수동 체크리스트](user-guide.md#수동-체크리스트) | Windows Terminal 렌더링, VPN split-DNS 등 |

테스트는 실제 AWS 계정, 실제 EKS, 개발 머신의 `~/.kube`·`~/.aws`·`~/.dkctl`을 쓰지 않습니다.
