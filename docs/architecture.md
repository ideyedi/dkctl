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
- `--log-level`은 `DKCTL_LOG_LEVEL`로도 내보냅니다. kubectl/k9s가 실행하는 exec 플러그인(`dkctl eks token`)은 별도 프로세스이므로 이 변수로 레벨을 받습니다. `--log-level`이 없으면 로거는 `DKCTL_LOG_LEVEL`을 씁니다(명세에 없는 변수입니다. 10절).
  - 값이 `error|warn|info|debug`가 아니면 cobra 루트를 거치는 명령(`eks token`을 포함한 모든 dkctl 명령, `dkctl tui`, `dkctl --home X kubectl …`처럼 전역 플래그가 앞에 붙은 kubectl)은 `경고: DKCTL_LOG_LEVEL 값을 무시하고 기본 로그 레벨(warn)을 씁니다: …` 한 줄을 출력하고 기본값 warn으로 계속합니다. 종료 코드는 바뀌지 않습니다(exec 플러그인이 이 변수 때문에 실패하면 모든 kubectl 인증이 깨지기 때문입니다). 그리고 이 변수를 프로세스 환경에서 지웁니다. 그래서 `dkctl tui`의 k9s나 `dkctl --home X kubectl`이 실행하는 exec 플러그인은 경고를 되풀이하지 않습니다.
  - `--log-level`을 주면 이 변수는 읽지 않고(경고도 없음), 준 값으로 덮어써 자식에게 넘깁니다.
  - 조기 분기로 바로 실행되는 kubectl 모드(전역 플래그 없는 `dkctl kubectl …`, shim)는 이 변수를 읽지도 지우지도 않습니다. 그래서 잘못된 값이 그대로 exec 플러그인에 넘어가, `dkctl eks token`이 실행될 때마다(kubectl 호출마다, 401 뒤 재시도가 있으면 그 횟수만큼) 경고가 나옵니다. dkctl 밖의 kubectl, IDE, 단독 k9s가 실행하는 exec 플러그인도 같습니다.

### 1.1 kubectl 모드 (`kubectlx.Run`)

1. dkctl 홈을 해석합니다(`--home` → `DKCTL_HOME` → `<사용자 홈>/.dkctl`).
   - 맨 앞의 `~`는 사용자 홈으로 바꿉니다. `--home=~/x`나 따옴표로 감싼 `DKCTL_HOME`은 셸이 펼치지 않기 때문입니다.
   - 경로에 OS 경로 목록 구분자(Unix `:`, Windows `;`)가 있으면 거부합니다. KUBECONFIG 체인이 깨지기 때문입니다.
2. argv[0]이 `kubectl`(shim 경유)이면 shim 신선도를 검사합니다(stat 2회). 오래됐으면 경고 한 줄만 출력합니다.
3. `os.Args = ["kubectl", args...]`로 바꿉니다. `SetArgs`는 쓰지 않아 kuberc 별칭 재작성이 유지됩니다.
4. `KUBECACHEDIR`가 비어 있으면 `<dkctl 홈>/cache/kube`로 설정합니다. 설정하지 않으면 kubectl과 k9s가 discovery 캐시로 `~/.kube/cache`를 만들어 사용자 디렉터리에 쓰게 됩니다.
   - 이 디렉터리는 dkctl이 먼저 0700으로 만듭니다(client-go가 만들면 0750).
   - client-go는 캐시 파일을 0660으로 직접 chmod하므로 umask가 듣지 않습니다. 그래서 Unix에서는 kubectl을 실행하기 전(중단된 실행·플러그인·옛 빌드가 남긴 파일)과 끝난 뒤(`util.CheckErr`의 치명 오류 경로 포함) 이 트리를 0700/0600으로 줄입니다. `cache/.kube-tightened` 기록으로 바뀐 디렉터리만 다시 검사합니다. `dkctl tui`는 k9s 시작 전(이전 실행이 남긴 파일 포함), 클러스터에 연결하는 실행이면 시작 약 2.5초 뒤와 그 뒤 15초마다(`kubeCacheTightenFirst`, `kubeCacheTightenInterval`), k9s가 돌아온 뒤, 신호로 끝날 때 같은 처리를 합니다(k9s는 `:q`에서 `os.Exit`로 끝나므로 마지막 처리는 다음 실행으로 미뤄질 수 있습니다).
   - 사용자가 `KUBECACHEDIR`를 지정했으면 그 위치는 건드리지 않습니다.
   - 명세에는 이 단계가 없습니다(10절).
5. KUBECONFIG 체인을 설정합니다(3절).
   - dkctl 홈을 정할 수 없으면 오류로 끝납니다(`HOME`이 없으면 `오류: 사용자 홈 디렉터리를 찾을 수 없습니다. DKCTL_HOME을 지정하세요`). 다만 `--kubeconfig`나 passthrough이면 `경고: dkctl 홈을 쓸 수 없어 dkctl 기능(캐시 위치, rw 표시) 없이 kubectl을 실행합니다(kubectl 캐시: <경로>): <이유>` 한 줄 뒤 dkctl 기능 없이 upstream처럼 실행합니다.
   - 이 경우 4단계의 `KUBECACHEDIR`를 설정하지 않습니다. 그래서 kubectl 캐시는 upstream 규칙(`--cache-dir` → `KUBECACHEDIR` → `<사용자 홈>/.kube/cache`, 홈이 없으면 현재 디렉터리의 `.kube/cache`)을 따르고, 클러스터에 연결하는 명령이면 kubectl이 그 위치에 캐시를 만듭니다(파일 0660, 권한 정리 없음). 즉 이 경로에서는 `~/.kube/cache`(또는 현재 디렉터리)에 쓰기가 일어납니다(3절, 10절).
   - `DKCTL_KUBECONFIG_MODE`가 비어 있지도 `passthrough`도 아니면 경고 한 줄을 출력하고 체인을 씁니다.
6. kubectl 루트의 `PersistentPreRunE`를 감싸, upstream 처리(kuberc, 플래그 파싱) 뒤에 pre-run 훅으로 rw 표시를 처리합니다(6절).
   - kubectl이 exec 플러그인 실행 파일이 없어 실패하고 그것이 dkctl user이면, 오류 뒤에 `dkctl config apply` 안내를 한 줄 덧붙입니다.
7. upstream `cmd/kubectl/kubectl.go`와 같은 순서로 실행합니다.
   - `NewDefaultKubectlCommandWithArgs`에 다음 ConfigFlags를 줍니다: DeprecatedPassword, discovery burst 300, QPS 50, WarningPrinter.
   - 그 뒤 `RunNoErrOutput`, `util.CheckErr` 순입니다.
8. PluginHandler 래퍼는 플러그인 env의 `KUBECTL_PATH`를 shim 경로(`~/.dkctl/bin/kubectl`)로 바꿉니다.
   - shim을 만들 수 없으면 `KUBECTL_PATH`를 지웁니다.
   - Windows에서는 플러그인 종료 코드를 그대로 전달합니다(upstream은 1로 뭉갭니다).

### 1.2 `dkctl tui`

1. `--dkctl-k9s-dir`를 인자에서 뺍니다. 나머지 인자는 nil이 아닌 슬라이스로 k9s에 넘깁니다.
   - 이 디렉터리도 dkctl이 관리합니다(강제 키, 표준 렌더링). 맨 앞의 `~`는 사용자 홈으로 바꿉니다.
   - 다음은 거부합니다(`resolveK9sDir`): 사용자 k9s 기본 디렉터리(3절의 XDG k9s 디렉터리)와 그 안, dkctl이 덮어쓰기 전의 사용자 `K9S_CONFIG_DIR`와 그 안, 여러 프로그램이 함께 쓰는 디렉터리(사용자 홈, dkctl 홈, `~/.config`, `~/.local/share`, `~/.local/state`, `~/.cache`, `~/Library/Application Support`, `~/Library/Caches`, `XDG_*_HOME`·`APPDATA`·`LOCALAPPDATA`, k9s 기본 디렉터리 각각의 상위)와 그 상위 디렉터리(`broadDirs`). dkctl 홈 안에서는 dkctl 데이터 경로(`overrides`, `standard`, `cache`, `logs`, `bin`, `kubeconfig*`, `config.yaml`, 기본 k9s 디렉터리의 하위)를 거부하고, 그 밖에는 새 디렉터리·빈 디렉터리·dkctl이 관리하던 디렉터리만 받습니다.
   - `dkctl config apply --k9s-dir`도 같은 검사(`tui.ResolveK9sDir`)와 경고를 거칩니다.
   - dkctl이 관리한 적 없는 디렉터리면 config.yaml을 다시 쓴다고 경고한 뒤 진행합니다.
   - 나머지 인자는 k9s 하위 명령(`info`, `version`, `help`, `completion`)을 포함해 모두 k9s에 넘깁니다(명세 5.1). 이 하위 명령들은 터미널·토큰·연결 확인 단계만 건너뜁니다.
   - 클러스터에 연결하는 실행(`info`/`version`/`help`/`completion`/`-h`가 아닌 경우)은 터미널을 먼저 엽니다. 열 수 없거나 Unix에서 `TERM`이 비어 있거나 `dumb`이면 k9s의 사용법 출력 없이 종료 코드 1로 끝냅니다.
   - 처음 렌더링한 뒤에는 `dkctl config apply --k9s-dir <dir>`로만 갱신합니다. 마지막 sync/apply보다 오래되었으면 2단계에서 안내합니다.
2. 표준 설정의 대화형 공통 처리를 합니다. `info`/`version`/`help`/`completion`을 포함한 모든 실행에서 합니다. 그러지 않으면 3단계의 강제 키가 k9s 디렉터리를 먼저 만들어, 다음 실행이 표준 설정을 적용하지 않게 됩니다.
   - 중단된 sync를 복구합니다.
   - 마지막 sync가 7일보다 오래됐으면 안내합니다(24시간에 한 번).
   - kubeconfig의 exec command 경로를 검사합니다.
   - 표준 설정이 있는데 k9s 디렉터리가 없으면 `standard/.lock`을 잡고 apply합니다.
   - k9s 디렉터리가 있으면 apply하지 않습니다. `overrides/k9s`가 마지막 apply 뒤에 바뀌었거나 `--dkctl-k9s-dir` 디렉터리가 오래되었으면 `dkctl config apply`(`--k9s-dir`)를 안내만 합니다.
3. 강제 키를 보장합니다. 표준 설정이 없어도 `config.yaml`에 `k9s.skipLatestRevCheck: true`, `k9s.imageScans.enable: false`를 넣습니다.
4. 환경변수를 설정합니다.
   - `K9S_CONFIG_DIR`, `K9S_LOGS_DIR`: 사용자가 설정한 값이 있어도 덮어씁니다.
   - `KUBECACHEDIR`: 비어 있을 때만 설정합니다.
   - KUBECONFIG 체인.
   - `shim.Ensure()` 후 PATH 맨 앞에 `~/.dkctl/bin`을 넣습니다.
5. 사전 확인: k9s의 `info`/`version`/`help`/`completion`과 `-h`에서는 건너뜁니다.
   - `--context`로 준 컨텍스트가 체인(또는 `--kubeconfig` 파일)에 없으면 사용 가능한 이름을 보여 주고 종료 코드 1로 끝냅니다.
   - 적용 컨텍스트(`--context`, 없으면 current-context)가 dkctl 소유이면 프로세스 안에서 `eksauth`로 토큰을 받습니다. MFA 입력이나 SSO 안내는 여기서, TUI가 뜨기 전에 나옵니다.
   - 적용 컨텍스트가 rw이고 stderr가 TTY이면 `[rw] <context>`를 출력합니다.
   - stderr가 TTY이면 `클러스터에 연결 중: <context> (<server>)…`를 출력합니다. API 서버가 응답하지 않으면 아래 확인과 k9s의 대기 때문에 화면이 한동안 바뀌지 않으므로, 멈춘 것처럼 보이지 않게 하기 위함입니다.
   - dkctl 소유 컨텍스트면 5초 제한(`tuiProbeTimeout`)으로 `GET /version`을 보냅니다. 401/403이면 `dkctl auth whoami`와 access entry를 안내하고 k9s를 띄우지 않고 종료합니다. presign은 로컬 서명이라 서버가 토큰을 받아들이는지는 이렇게만 알 수 있습니다. 연결 실패는 k9s가 처리하도록 그대로 둡니다.
   - 응답하지 않는 서버에서 측정한 k9s의 폴백(`Context: n/a`) 시간은 약 21초, k9s `--request-timeout 5s`를 주면 약 13초였습니다. 이 옵션은 k9s 쪽 대기를 줄일 뿐 상한을 정하지 않고, 위 5초 확인에는 영향이 없습니다. 그래서 dkctl 소유 컨텍스트는 여기에 최대 5초가 더해집니다.
6. `DKCTL_NONINTERACTIVE=1`을 설정합니다.
   - client-go는 exec 플러그인의 interactiveMode가 IfAvailable이고 stdin이 TTY이면 터미널 stdin을 플러그인에 넘깁니다. 그러면 tcell과 입력을 다툽니다.
   - 이 변수가 있으면 `dkctl eks token`은 프롬프트 없이 즉시 실패합니다.
   - `DKCTL_EXEC_LOG=<dkctl 홈>/logs/k9s/exec-credential.log`도 설정합니다. exec 플러그인의 stderr는 k9s 화면(alternate screen)에 그대로 찍혀 표를 깨뜨리므로, `dkctl eks token`은 이 변수가 있고 stderr 터미널이 전체 화면 프로그램의 모드(Unix: 비canonical, Windows: 줄 입력 꺼짐)이면 오류와 로그를 이 파일에만 씁니다(`eksauth.ScreenOwnsTerminal`). k9s가 시작한 edit/exec/셸 플러그인처럼 터미널이 보통 줄 모드이면 stderr와 이 파일 둘 다에 씁니다. 그래서 명세 6.1.4(오류는 stderr)를 벗어나는 경우는 k9s 화면이 떠 있는 동안뿐입니다.
7. 마지막으로 다음을 차례로 호출합니다.
   - `k9scmd.SetKubectl(<dkctl 절대 경로>, "kubectl")` (P3/P4)
   - `k9scmd.SetupLogging(args)` (P2: klog를 k9s 로그 파일로 보냄)
   - `k9scmd.ExecuteArgs("dkctl tui", args)` (P1)
8. k9s가 오류로 끝나면 k9s 로그 경로(dkctl 소유 컨텍스트면 `exec-credential.log`와 `dkctl auth whoami` 안내도)를 출력하고 종료 코드 1로 끝냅니다.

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

exec 인자는 명세 6.1.3 그대로입니다. 로그인이 필요하다는 오류(MFA 비대화형, SSO 만료, 자격증명 유효시간 부족)에서만 `dkctl login <cluster>` 안내를 채우려고 동기화된 카탈로그(`standard/current`와 `config.yaml`의 프로필 오버라이드)를 읽습니다. EKS 이름·리전이 같고 ro 또는 rw 프로필이 `--profile`과 같은 클러스터를 찾으면 그 이름(rw면 `--rw`)을 넣고, 없으면 명세 문구의 `<cluster>`를 그대로 둡니다. 토큰 발급 경로는 dkctl 설정을 읽지 않습니다. 숨은 플래그 `--dkctl-cluster`, `--dkctl-rw`는 개발 중 빌드가 kubeconfig에 쓴 적이 있어 받아들이기만 하며(값이 있으면 안내에 씀), 다음 `dkctl config apply`가 인자를 명세 형태로 되돌립니다.

`--log-level` 대신 `DKCTL_LOG_LEVEL`로도 로그 레벨을 받습니다(1절). `DKCTL_EXEC_LOG`가 있으면 오류를 그 파일에도 씁니다(1.2절 6단계).

토큰을 발급하는 경로(캐시 확인, 자격증명, 서명, 출력)는 dkctl 설정 파일을 읽지 않습니다. 설정 파일을 읽는 것은 위의 로그인 안내용 카탈로그 조회뿐이며, 오류 메시지를 만들 때만 실행됩니다. 명세 6.1.4의 "이 명령은 dkctl 설정 파일을 읽지 않는다"와 다른 점입니다(10절). 셸의 `AWS_PROFILE`, `AWS_ACCESS_KEY_ID`는 무시하고, `AWS_CONFIG_FILE`, `AWS_SHARED_CREDENTIALS_FILE`, `AWS_ENDPOINT_URL_STS`, `AWS_CA_BUNDLE`은 따릅니다.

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
- 타임아웃은 clone/fetch 120초, ls-remote 15초, 그 밖의 로컬 git 명령 60초입니다.
- `config sync` 중 Ctrl-C(SIGINT)나 SIGTERM을 받으면 git을 취소하고 staging 디렉터리를 지운 뒤 기존 설정을 유지합니다.
- `--log-level debug`이면 git 명령(URL은 `RedactURL`), 잠금 대기, apply가 쓴 파일을 로그로 남깁니다.

**서명 검증**은 `//go:embed`로 넣은 `internal/standard/trust/allowed_signers`로 합니다.

- 이 파일이 비어 있는 빌드는 검증을 건너뛰고 경고를 출력합니다.
- 테스트 바이너리(`-tags dkctltest`)에서만 `DKCTL_TEST_ALLOWED_SIGNERS`로 이 값을 바꿀 수 있습니다.
  - 빈 파일을 가리키면 검증을 끕니다. 변수가 없으면 내장 파일을 씁니다.
  - 그래서 sync 통합 테스트는 `-tags 'integration dkctltest'`로 실행합니다. 태그 없이 실행하면 이 테스트들은 건너뜁니다.
- HEAD 커밋의 서명은 SSH 서명이어야 합니다. OpenPGP·X.509 서명이나 서명 없는 커밋은 종료 코드 14로 거부합니다. 사용자 gpg 키링으로 검증되는 일이 없도록 `verify-commit`에서 gpg 프로그램 경로를 모두 막습니다.

**kubeconfig 생성**(`internal/kubeconfig`)은 dkctl 소유 항목만 다시 만듭니다.

- dkctl 소유 항목: `dkctl-` 접두사의 cluster와 user, 그리고 user가 `dkctl-`인 context.
- 다시 만드는 context는 `<cluster>-ro`, `<cluster>-rw`뿐입니다. user가 `dkctl-`인 다른 이름의 context는 지우고 stderr에 이름과 함께 경고합니다.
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
├── kubeconfig.lock                # kubeconfig를 쓰는 동안만 존재(client-go 규약)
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
│   ├── .lock
│   └── .staging-*, .verify-*, .old-* # sync 중에만 존재(중단되면 복구가 정리)
├── cache/
│   ├── eks/<sha256>.json(.lock)   # EKS 토큰
│   ├── aws/<sha256>.{json,lock}   # MFA assume-role 임시 자격증명과 MFA 잠금
│   ├── kube/                      # KUBECACHEDIR (discovery/http 캐시)
│   └── .kube-tightened            # kube/ 권한 정리 기록(바뀐 디렉터리만 다시 검사)
├── bin/kubectl(.exe), .shim.json  # shim
└── logs/k9s/                      # K9S_LOGS_DIR (k9s.log, exec-credential.log)
```

- 디렉터리는 0700, 파일은 0600입니다. client-go가 0660으로 만드는 `cache/kube` 파일은 kubectl 실행 전후와 `dkctl tui` 실행 중·전후에 줄입니다(1.1절 4단계).
- Unix에서는 dkctl 홈과 `cache/`가 현재 uid 소유이고 group/other 쓰기 권한이 없어야 합니다. 아니면 경고하고 그 실행에서는 캐시를 쓰지 않습니다.
  - 이 경우 대부분의 명령이 실행할 때마다 `경고: dkctl 홈이 안전하지 않습니다…`를 출력합니다. 다른 사용자가 kubeconfig의 exec 명령이나 k9s 플러그인을 바꿀 수 있기 때문입니다.
  - `dkctl doctor`는 이를 FAIL로, group/other 읽기 권한(예: 옛 빌드의 0750)과 `standard/current`의 group/other 쓰기 권한을 WARN으로 보여 줍니다.
- 캐시 파일은 심볼릭 링크를 따라가지 않습니다(`Lstat`).
- state.json의 `formatVersion`이 이 바이너리가 아는 값보다 크면(다운그레이드) `config sync`를 뺀 명령이 오류로 끝납니다.

## 3. 설정 격리와 KUBECONFIG 체인

dkctl은 아래 경로에 쓰지 않습니다(D10). 통합·e2e 테스트의 불변 검사가 이를 보장합니다.

- `~/.kube/config`와 `KUBECONFIG`가 가리키는 사용자 파일
- `~/.kube/kuberc`, `~/.kube/cache`
- `~/.aws/*`
- XDG 기준 k9s 설정·데이터·상태·캐시 디렉터리

`~/.kube/cache`는 dkctl이 `KUBECACHEDIR`를 `<dkctl 홈>/cache/kube`로 돌려서 지킵니다(1.1절 4단계). 예외가 하나 있습니다. dkctl 홈을 정할 수 없어 `--kubeconfig`/passthrough로 upstream처럼 실행하는 경우(1.1절 5단계)에는 내장 kubectl이 upstream 위치(`~/.kube/cache`, `HOME`이 없으면 현재 디렉터리의 `.kube/cache`)에 캐시를 씁니다. 실행할 때 경고에 그 경로가 나옵니다(10절).

D10의 예외는 하나뿐입니다. 사용자가 내장 kubectl의 `kubectl config ...`로 사용자 파일에 정의된 항목을 고치면 upstream 규칙대로 그 파일에 기록됩니다(아래 표).

kuberc도 dkctl 코드는 읽기만 합니다. 다만 kuberc 동작은 upstream과 같아야 하므로(명세 1.2), 사용자가 직접 `dkctl kubectl kuberc set ...`을 실행하면 내장 kubectl이 `$KUBERC`(없으면 `~/.kube/kuberc`)에 씁니다. 이것은 D10 예외를 하나 더 두는 것이 아닙니다. `kubectl config`와 마찬가지로 사용자가 직접 실행한 upstream kubectl 명령의 결과이며 dkctl의 쓰기가 아닙니다. dkctl은 이 명령을 실행하지 않고, 사용자가 실행하지 않는 한 kuberc는 바뀌지 않습니다. 명세 5.5.2의 불변 대상 목록에 이 경우를 적을지는 질문으로 남아 있습니다.

kubectl 모드, shim, `dkctl tui`, `dkctl env`는 다음 체인을 씁니다.

```
KUBECONFIG = ~/.dkctl/kubeconfig <구분자> (기존 KUBECONFIG 중 존재하는 파일들, 없으면 존재할 때만 ~/.kube/config)
```

- 다음 경우에는 체인을 설정하지 않습니다: `--kubeconfig`를 줬을 때, `DKCTL_KUBECONFIG_MODE=passthrough`일 때.
  - passthrough는 상속한 `KUBECONFIG`를 그대로 씁니다. `dkctl env`를 적용한 셸에서는 이미 dkctl kubeconfig가 들어 있으므로 dkctl 컨텍스트가 그대로 보입니다. 이때는 `KUBECONFIG`도 바꾸거나(`KUBECONFIG=~/.kube/config DKCTL_KUBECONFIG_MODE=passthrough dkctl kubectl ...`) `--kubeconfig`를 줍니다.
- 중복 항목은 한 번만 넣습니다.
- dkctl kubeconfig가 없으면 빈 Config를 O_EXCL로 먼저 만듭니다.

### kubectl config 기록 위치 (client-go clientcmd에서 확인한 실제 동작)

| 동작 | 기록되는 파일 |
|---|---|
| `use-context`(current-context 변경) | 체인에서 **처음으로 존재하는 파일**(`writeCurrentContext` → `GetDefaultFilename`) → 항상 dkctl kubeconfig. 이미 current인 컨텍스트로 바꾸면 아무것도 쓰지 않음 |
| 기존 context/cluster/user 수정(`set-context --current --namespace`, `delete-context` 등) | 그 항목이 정의된 파일(`LocationOfOrigin`). 사용자 파일의 컨텍스트면 **사용자 파일이 수정됨**(D10 예외. 사용자가 직접 실행한 kubectl의 upstream 동작) |
| 새 항목 추가(`set-context new`, `aws eks update-kubeconfig`, `kind create cluster` 등) | 체인의 첫 파일 → dkctl kubeconfig |
| 사용자 파일에 정의된 컨텍스트를 `rename-context` | 항목은 사용자 파일에서 바뀜. 체인(병합 결과)의 current-context가 그 이름일 때만 새 이름을 current-context로 체인의 첫 파일(dkctl kubeconfig)에 기록함. 사용자 파일의 current-context는 그대로이므로, 그것이 옛 이름이면 체인 밖 kubectl이 `context was not found`로 실패함. `kubectl --kubeconfig ~/.kube/config config use-context <새 이름>`으로 고침(upstream clientcmd 동작) |
| 사용자 파일에 정의된 컨텍스트를 `delete-context` | 항목은 사용자 파일에서 지워짐(메시지에는 `deleted context <name> from <dkctl kubeconfig>`처럼 첫 파일이 나옴). current-context는 어디에도 새로 쓰지 않음. sync/`dkctl use` 뒤의 보통 상태(dkctl kubeconfig가 자체 current-context를 가짐)에서는 체인이 그대로 동작하고, 사용자 파일이 지운 이름을 가리키면 체인 밖 kubectl만 실패함. 체인의 current-context가 그 이름이었으면(dkctl kubeconfig의 값이 그 이름이거나 비어 있음) kubectl이 `removed your active context` 경고를 내고 체인 안에서도 `context was not found`로 실패함. 단일 파일 kubectl과 같은 upstream 동작이며, 다른 컨텍스트를 `use-context`로 골라 고침(사용자 파일이 가리켰다면 `--kubeconfig ~/.kube/config`로 사용자 파일도). 다음 apply는 남은 이름을 첫 클러스터의 `-ro`로 바꿈 |
| (참고) `kubectl kuberc set` | `$KUBERC`, 없으면 `~/.kube/kuberc`. 사용자가 직접 실행한 upstream kubectl의 동작(위 설명). D10 예외 목록에 들지 않음 |

명세 5.5.3은 `use-context`의 기록 위치를 "current-context를 가진 첫 파일, 없으면 체인의 첫 파일"로 적었습니다. client-go의 실제 규칙은 "처음으로 존재하는 파일"입니다(10절). dkctl kubeconfig가 항상 존재하고 체인 맨 앞에 있으므로, 사용자 파일에만 current-context가 있는 경우에도 기록 위치는 dkctl kubeconfig입니다.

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
- `.staging-*`와 서명 검증용 `.verify-*`는 나이와 관계없이 지웁니다. 복구는 `standard/.lock`을 잡은 채로 하므로, 이때 남아 있는 것은 모두 중단된 sync의 것입니다(명세 6.2.6은 24시간 지난 `.staging-*`만 요구하며, 이보다 넓게 지웁니다. 10절).

## 5. 캐시

- **토큰 캐시:** 만료까지 60초 이상 남았으면 재사용합니다.
- **자격증명 캐시:** `role_arn`과 `mfa_serial`이 함께 있는 프로필만 대상입니다. 만료까지 5분 이상 남았으면 재사용합니다. 정적 키와 SSO 프로필은 캐시하지 않습니다.
- **Unix:** 권한이 0600보다 넓거나, 소유자가 다르거나, 심볼릭 링크인 캐시 파일은 무시하고 지웁니다.
- **Windows:** 파일 내용 전체를 DPAPI(CurrentUser)로 암호화합니다. 복호화에 실패하면 버립니다.
- **삭제:** `dkctl cache clear`는 `cache/` 전부를 지우고, `--cluster`를 주면 그 클러스터의 ro/rw 프로필 캐시만 지웁니다. 빈 `--cluster` 값은 전부 지우기로 해석하지 않고 종료 코드 1로 거부합니다.

## 6. rw 표시

- kubectl 모드와 `dkctl tui` 시작 시 다음 조건을 모두 만족하면 stderr에 `[rw] <context>` 한 줄을 씁니다.
  - 적용되는 user가 dkctl rw user(`dkctl-*-rw`)
  - stderr가 TTY
- kubectl 모드에서는 이 검사를 kubectl 루트의 `PersistentPreRunE`에서 upstream 처리 뒤에 합니다. 그래서 kuberc 별칭·기본값과 플래그 파싱이 끝난 실제 `--context`/`--user`로 판단합니다.
  - user는 `--user`, 없으면 적용 컨텍스트의 user입니다. `--user`를 줬으면 `[rw] <context> (user <user>)`로 씁니다.
  - 셸 완성(`__complete`)에서는 하지 않습니다.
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
| 불변 검사 | `test/testenv.AssertUntouched` | 테스트마다 가짜 HOME/XDG/AWS 환경을 쓰고, 끝날 때 `~/.kube`(cache 포함), `~/.aws`, OS별 k9s 기본 디렉터리가 바뀌지 않았는지 확인. 사용자가 직접 실행하는 `kubectl config`(D10 예외)를 검사하는 테스트는 그 사용자 kubeconfig만, 사용자가 직접 실행하는 `kubectl kuberc set`을 검사하는 테스트는 kuberc만 제외 |
| 수동 | [user-guide.md의 수동 체크리스트](user-guide.md#수동-체크리스트) | Windows Terminal 렌더링, VPN split-DNS 등 |

테스트는 실제 AWS 계정, 실제 EKS, 개발 머신의 `~/.kube`·`~/.aws`·`~/.dkctl`을 쓰지 않습니다.

## 10. 명세와 다른 점

명세(개발 지시서) 12.1에 따라, 구현이 명세의 문구와 다르게 동작하는 곳을 여기에 모읍니다. 각 항목은 명세 절 번호, 실제 동작, 이유 순입니다.
명세가 정하지 않은 부분을 채운 추가 동작은 아래 "명세에 없는 추가 동작"에 따로 적었습니다.

### 10.1 명세 문구와 다르게 동작하는 것

1. **`dkctl env --shell powershell`의 PATH 변수 이름(5.5.3)**
   - 명세: `$env:Path = '...' + [IO.Path]::PathSeparator + $env:Path`
   - 실제: Windows에서는 명세 그대로 `$env:Path`를 출력합니다. macOS·Linux에서는 `$env:PATH = '...' + [IO.Path]::PathSeparator + $env:PATH`를 출력합니다.
   - 이유: macOS·Linux의 pwsh는 환경 변수 이름의 대소문자를 구분합니다. 거기서 `$env:Path`는 PATH와 다른 빈 변수라 PATH가 바뀌지 않습니다.
2. **`dkctl eks token`이 dkctl 설정 파일을 읽는 경우(6.1.4)**
   - 명세: 이 명령은 dkctl 설정 파일을 읽지 않는다.
   - 실제: 토큰 발급 경로는 읽지 않습니다. 로그인이 필요하다는 오류(비대화형 MFA, SSO 만료, 자격증명 유효시간 부족)의 메시지를 만들 때만, `dkctl login <cluster>` 안내에 클러스터 이름을 넣으려고 동기화된 카탈로그(`standard/current`)와 `config.yaml`의 프로필 오버라이드를 읽습니다(1.3절). 맞는 클러스터가 없으면 명세 문구의 `<cluster>`를 그대로 둡니다.
   - 이유: 명세 6.1.3의 exec 인자(`--cluster-name`, `--region`, `--profile`)에는 dkctl 클러스터 이름이 없습니다. 그래서 명세 문구만으로는 사용자가 어떤 명령을 실행해야 하는지 알 수 없습니다. 조회는 실패 경로에서만 하므로 토큰 발급 속도에는 영향이 없습니다.
3. **`dkctl eks token`의 숨은 플래그(6.1.3, 6.1.4)**
   - 명세: 플래그는 `--cluster-name`, `--region`, `--profile` 세 개다.
   - 실제: 숨은 플래그 `--dkctl-cluster`, `--dkctl-rw`도 받습니다. 값은 오류 안내에만 씁니다. `dkctl config apply`는 명세 형태의 인자만 씁니다.
   - 이유: 개발 중 빌드가 이 플래그를 kubeconfig에 쓴 적이 있어, 그 kubeconfig가 다음 apply 전까지 계속 동작하게 하기 위함입니다.
4. **k9s 화면이 떠 있을 때 `dkctl eks token`의 오류 출력(6.1.4)**
   - 명세: 오류는 모두 stderr에 쓴다.
   - 실제: `dkctl tui`가 설정한 `DKCTL_EXEC_LOG`가 있고 stderr 터미널을 전체 화면 프로그램이 잡고 있으면(1.2절 6단계) 오류와 로그를 그 파일(`<dkctl 홈>/logs/k9s/exec-credential.log`)에만 씁니다. `DKCTL_EXEC_LOG`가 있지만 그런 화면이 없으면 stderr와 파일 둘 다에 씁니다. `DKCTL_EXEC_LOG`가 없으면 명세대로 stderr에만 씁니다.
   - 이유: exec 플러그인의 stderr가 k9s 화면 위에 그대로 찍혀 표를 깨뜨립니다.
5. **`dkctl login` 자체의 비대화형 MFA 오류(6.1.4)**
   - 명세: `MFA 입력이 필요하지만 대화형 터미널이 아닙니다. 먼저 'dkctl login <cluster>'를 실행하세요.`
   - 실제: kubectl/k9s가 실행한 `dkctl eks token`, `auth whoami`, `tui`의 사전 토큰 발급은 명세 문구를 씁니다. `dkctl login`을 터미널 없이 실행했을 때만 `MFA 입력이 필요하지만 대화형 터미널이 아닙니다. 터미널(TTY)에서 직접 실행하세요.`를 씁니다. `DKCTL_NONINTERACTIVE=1` 때문이면 `…아닙니다(DKCTL_NONINTERACTIVE=1). 이 변수를 해제하고 터미널(TTY)에서 직접 실행하세요.`입니다.
   - 이유: 실행 중인 명령을 다시 실행하라는 안내는 해결이 되지 않습니다.
6. **SSO 오류 메시지의 `--profile` 값(6.1.4)**
   - 명세: `'aws sso login --profile <p>'`
   - 실제: `<p>`에는 `source_profile` 체인을 따라간 SSO 루트 프로필을 넣습니다. 요청 프로필이 SSO 프로필이면 같은 값입니다.
   - 이유: `aws sso login --profile`은 SSO 설정이 있는 프로필에서만 동작합니다(6.1.8의 `dkctl login`과 같은 규칙).
7. **사용법 오류의 `기존 설정 유지` 줄(6.2.2)**
   - 명세: `config sync`의 모든 실패 메시지 끝에 `기존 설정 유지: <이전 commit 앞 12자리>`(또는 `기존 설정 없음`)를 붙인다. `--unpin`을 `--repo`/`--ref`와 함께 쓰면 사용 오류다.
   - 실제: 명령줄 사용법 오류(알 수 없는 플래그, 받지 않는 인자, `--unpin`과 `--repo`/`--ref`를 함께 쓴 경우)는 이 줄 없이 `오류: …` 한 줄로 끝납니다(종료 코드 1). 짧은 SHA, `-`로 시작하는 값, 없는 ref처럼 값이 잘못된 경우와 sync가 시작된 뒤의 실패에는 붙습니다.
   - 이유: 사용법 오류는 다른 명령과 같은 형식으로, 표준 설정 상태를 읽기 전에 끝납니다. 이 경우에도 설정은 바뀌지 않습니다.
8. **`kubectl config use-context`의 기록 위치(5.5.3 표)**
   - 명세: current-context를 가진 첫 파일, 없으면 체인의 첫 파일.
   - 실제(client-go `ModifyConfig` 확인 결과): 체인에서 처음으로 존재하는 파일입니다(3절). dkctl kubeconfig가 항상 존재하고 체인 맨 앞에 있으므로 항상 dkctl kubeconfig에 기록됩니다. 사용자 파일에만 current-context가 있어도 마찬가지입니다.
   - 이유: upstream 동작입니다. 명세가 착수 시 확인해 적으라고 한 항목입니다.
9. **dkctl 홈을 정할 수 없을 때의 내장 kubectl(D9, D10, 5.5.2)**
   - 명세(D9): "dkctl이 쓰는 파일은 전부 이 아래에만 둔다." 홈을 정할 수 없는 경우는 따로 정하지 않았다.
   - 실제: 기본은 오류로 끝납니다. `--kubeconfig`나 `DKCTL_KUBECONFIG_MODE=passthrough`이면 경고 한 줄 뒤 dkctl 기능 없이 upstream처럼 실행합니다(1.1절 5단계). 이때는 `KUBECACHEDIR`를 설정하지 않아, kubectl이 discovery/HTTP 캐시를 `<사용자 홈>/.kube/cache`(`HOME`이 없으면 현재 디렉터리의 `.kube/cache`)에 upstream 권한(0660)으로 만듭니다. 경고에 그 경로가 나옵니다.
   - 이유: CI처럼 `HOME`이 없는 환경에서도 `--kubeconfig`로 kubectl을 쓸 수 있어야 합니다. 캐시 위치를 돌려놓을 dkctl 홈이 없으므로 upstream 규칙을 따릅니다.
   - D9과 다르므로 질문으로 남아 있습니다. 대안은 이 경우에도 오류로 끝내거나 캐시를 임시 디렉터리에 두는 것입니다.
10. **k9s v0.60.0 기준 커밋(4.2)**
    - 명세: `git rev-parse v0.60.0^{commit}`이 `8ba95809922e8a15e0c85dd6137d7f8b2a7d175c`와 같은지 확인한다.
    - 실제: `8ba95809…`는 주석 달린 태그 `v0.60.0`의 **태그 객체** SHA(`git rev-parse v0.60.0`)입니다. `v0.60.0^{commit}`은 `04f008ac9822ce10cac1483a45e372ae75a6208d`이며, 포크 브랜치 `dkctl/v0.60.0`은 이 커밋에서 만들었습니다([k9s-fork.md](k9s-fork.md)).
    - 이유: 명세의 값이 커밋이 아닌 태그 객체였습니다. upstream 태그 자체는 같습니다.
11. **중단 복구의 staging 삭제(6.2.6)**
    - 명세: 수정 시각이 24시간보다 오래된 `.staging-*`를 지운다.
    - 실제: 복구는 `standard/.lock`을 잡은 채로 하므로, 그때 남아 있는 `.staging-*`와 서명 검증용 `.verify-*`는 나이와 관계없이 모두 지웁니다(4절).
    - 이유: 잠금을 잡은 동안에는 진행 중인 sync가 있을 수 없으므로 남은 디렉터리는 모두 중단된 sync의 것입니다. 명세 규칙의 상위 집합입니다.
12. **kubectl 모드의 rw 표시 시점(5.2.1, 6.1.7)**
    - 명세: 조기 분기 직후, kubectl 커맨드를 만들기 전에 검사한다.
    - 실제: kubectl 루트의 `PersistentPreRunE`에서 upstream 처리(kuberc, 플래그 파싱) 뒤에 검사합니다(6절). `--user`로 rw user를 지정하면 `[rw] <context> (user <user>)`로 표시하고, 셸 완성에서는 표시하지 않습니다.
    - 이유: kuberc 별칭·기본값과 `--context`/`--user`를 적용한 실제 컨텍스트로 판단해야 정확합니다.
13. **사용자가 실행한 `kubectl kuberc set`(D10, 5.5.2)**
    - 명세: D10의 예외는 `kubectl config`로 사용자 파일의 항목을 고치는 경우 하나다. `~/.kube/kuberc`는 불변 대상이다.
    - 실제: dkctl 코드는 kuberc에 쓰지 않습니다. 다만 사용자가 직접 `dkctl kubectl kuberc set ...`을 실행하면 내장 kubectl이 upstream대로 `$KUBERC`(없으면 `~/.kube/kuberc`)에 씁니다(3절).
    - 이유: kuberc 동작은 upstream과 같아야 합니다(1.2). 불변 대상 목록에 이 경우를 적을지는 질문으로 남아 있습니다.

### 10.2 명세에 없는 추가 동작

명세와 충돌하지 않지만 명세에 없는 동작입니다.

- **`KUBECACHEDIR` 기본값(5.2.1, 5.5.1):** kubectl 모드와 `dkctl tui`는 `KUBECACHEDIR`가 비어 있으면 `<dkctl 홈>/cache/kube`로 설정하고, Unix에서 이 트리를 0700/0600으로 줄입니다(1.1절 4단계). 설정하지 않으면 kubectl·k9s가 `~/.kube/cache`에 써서 5.5.2를 어기고, client-go가 파일을 0660으로 만들어 5.5.1의 권한 규칙을 어깁니다. `dkctl env`는 이 변수를 출력하지 않으므로, `dkctl env`만 적용한 셸의 외부 kubectl은 자기 기본 위치(`~/.kube/cache`)를 씁니다.
- **dkctl 홈 레이아웃(5.5.1):** `cache/kube/`, `cache/.kube-tightened`, `logs/k9s/exec-credential.log`, `kubeconfig.lock`(쓰는 동안만), `standard/.verify-*`(서명 검증 중에만)가 더 있습니다(2절).
- **환경변수 `DKCTL_LOG_LEVEL`(5.1):** `--log-level`을 exec 플러그인 같은 자식 프로세스에 전하는 변수입니다. 잘못된 값의 처리는 1절에 있습니다.
- **환경변수 `DKCTL_EXEC_LOG`(6.3):** `dkctl tui`가 설정합니다(위 4번).
- **`dkctl config apply --k9s-dir <dir>`(5.1):** `dkctl tui --dkctl-k9s-dir`로 쓰는 디렉터리를 다시 렌더링합니다. 두 옵션 모두 사용자 k9s 디렉터리와 공유 디렉터리를 거부합니다(1.2절 1단계).
- **`--home`/`DKCTL_HOME` 해석(5.1, D9):** 맨 앞의 `~`를 사용자 홈으로 바꾸고, OS 경로 목록 구분자(`:`/`;`)가 들어간 경로는 거부합니다(1.1절 1단계).
- **`dkctl tui` 사전 확인(6.3):** 클러스터에 연결하는 실행은 TTY가 필요하고, Unix에서 `TERM`이 비었거나 `dumb`이면 거부합니다. `--context`가 kubeconfig에 없으면 사용 가능한 이름을 보여 주고 끝냅니다. dkctl 소유 컨텍스트는 `GET /version`으로 5초 동안 인증을 확인해 401/403이면 k9s를 띄우지 않습니다(1.2절 5단계). k9s가 이런 오류에서 사용법 전체를 출력하거나 오래 멈춰 있기 때문입니다.
- **서명 검증(6.2.2 5번):** `gpg.ssh.program`(`ssh-keygen` 절대 경로), 빈 `gpg.ssh.revocationFile`, `gpg.minTrustLevel=fully`를 `-c`로 고정하고 gpg 프로그램 경로를 막습니다. SSH가 아닌 서명(OpenPGP, X.509)은 종료 코드 14로 거부합니다(1.4절). 사용자 git 설정이나 `GIT_CONFIG_*`가 검증 결과를 바꾸지 못하게 하기 위함입니다.
- **`[보안 확인 필요]` 범위(6.2.2 8번):** 명세 항목에 더해 클러스터 삭제, 플러그인·핫키의 `pipes`, `inputs` 기본값, `background`, `confirm`, `dangerous`, `k9s.shellPod` 변경도 보여 줍니다([standard-repo.md](standard-repo.md)).
- **git 호출(6.2.2 4번):** clone/fetch/ls-remote 밖의 로컬 git 명령에도 60초 타임아웃을 두고, sync 중 SIGINT/SIGTERM을 받으면 git을 멈추고 staging을 지웁니다(1.4절).
- **오류 형식:** dkctl 오류는 모두 stderr에 `오류: ` 접두사를 붙여 출력합니다. 명세에 적힌 문구는 그 뒤에 그대로 나옵니다. `config.yaml`에 고정된 repo/ref로 실패하면 sync 오류 뒤에 고정 해제 안내가 붙고, 자격증명 유효시간 부족 오류는 SSO·MFA가 아닌 프로필이면 자격증명 공급원을 확인하라는 둘째 줄이 붙습니다.
- **`config status --check-remote`(6.2.4):** 원격을 확인할 수 없을 때 이유를 알면 `remote: 원격 확인 불가 (<이유>)`처럼 괄호로 덧붙입니다.
