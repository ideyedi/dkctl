# dkctl 사용자 가이드

dkctl은 내장 kubectl, k9s(`dkctl tui`), AWS 프로필 권한 분리, 표준 설정 배포를 하나로 묶은 단일 바이너리입니다.
dkctl은 자기 홈(`~/.dkctl`)에만 씁니다. 사용자의 `~/.kube/config`, `~/.aws/*`, 기존 k9s 설정은 읽기만 합니다.

목차:

1. [설치](#1-설치)
2. [셸 설정](#2-셸-설정-dkctl-env)
3. [처음 설정하기](#3-처음-설정하기)
4. [일상 사용](#4-일상-사용)
5. [k9s (`dkctl tui`)](#5-k9s-dkctl-tui)
6. [kubectl config 기록 위치](#6-kubectl-config-기록-위치)
7. [표준 설정 고정과 상태](#7-표준-설정-고정과-상태)
8. [진단 (`dkctl doctor`)](#8-진단-dkctl-doctor)
9. [업그레이드·다운그레이드·제거](#9-업그레이드다운그레이드제거)
10. [문제 해결](#10-문제-해결)
11. [수동 체크리스트](#수동-체크리스트)

관련 문서:

- [표준 설정 저장소](standard-repo.md)
- [EKS 사전 조건](eks-prerequisites.md)
- [아키텍처](architecture.md)
- [k9s 포크](k9s-fork.md)

## 1. 설치

정식 릴리스는 없습니다. 바이너리는 다음 둘 중 하나로 받습니다.

1. **GitHub Actions 아티팩트**
   - `https://github.com/ideyedi/dkctl/actions`에서 `main` 브랜치의 CI 실행 → `snapshot` 아티팩트를 받습니다.
   - GitHub 로그인이 필요하고, 보존 기간은 14일입니다.
   - 브라우저로 받은 파일은 **바깥 zip**입니다. 먼저 이것을 풀면 안에 다음이 있습니다.
     - `dkctl_<version>_<os>_<arch>.tar.gz` (Windows는 `.zip`)
     - `dkctl_<version>_checksums.txt`
2. **소스 빌드**: Go(go.mod의 toolchain)와 git이 필요합니다.
   ```bash
   git clone https://github.com/ideyedi/dkctl.git && cd dkctl
   GOPRIVATE='github.com/ideyedi/*' make build     # bin/dkctl
   ```

### 체크섬 검증

바이너리에는 코드 서명과 macOS 공증이 없습니다. 반드시 체크섬을 먼저 확인합니다.

```bash
A=dkctl_<version>_<os>_<arch>.tar.gz
# Linux
grep " $A\$" dkctl_*_checksums.txt | sha256sum -c -
# macOS
grep " $A\$" dkctl_*_checksums.txt | shasum -a 256 -c -
```

`<archive>: OK`가 나와야 합니다.

```powershell
# Windows: 출력된 해시가 checksums.txt의 해당 줄과 같은지 비교
Get-FileHash .\dkctl_<version>_windows_amd64.zip -Algorithm SHA256
Select-String -Path .\dkctl_*_checksums.txt -Pattern windows_amd64
```

### 압축 해제와 배치

```bash
tar xzf dkctl_<version>_<os>_<arch>.tar.gz
mkdir -p ~/.local/bin && mv dkctl ~/.local/bin/
dkctl version
```

- **macOS:** 브라우저로 받은 파일에는 quarantine 속성이 붙어 실행이 막힙니다. 체크섬을 확인한 뒤 해제합니다.
  ```bash
  xattr -d com.apple.quarantine ~/.local/bin/dkctl
  ```
- **Windows:** zip을 풀고 `dkctl.exe`를 PATH의 디렉터리에 둡니다. 처음 실행할 때 SmartScreen이 "Windows의 PC 보호" 경고를 띄우면, 체크섬을 확인한 뒤 **추가 정보 → 실행**을 누릅니다.
  - 터미널은 Windows Terminal을 권장합니다.
  - mintty/Git Bash와 ConEmu에서는 `dkctl tui` 표시가 깨질 수 있습니다.

아카이브에는 `LICENSE`, `NOTICE`, `README.md`, `THIRD_PARTY_LICENSES/`가 함께 들어 있습니다.

## 2. 셸 설정 (`dkctl env`)

`dkctl env`는 KUBECONFIG 체인(`~/.dkctl/kubeconfig`가 맨 앞)과 `~/.dkctl/bin`(kubectl shim) PATH 추가 구문을 셸별로 출력합니다.
셸 rc에 넣으면 IDE, Lens, 셸의 다른 도구도 dkctl 컨텍스트를 볼 수 있습니다.

```bash
# bash / zsh (~/.bashrc, ~/.zshrc)
eval "$(dkctl env)"

# fish (~/.config/fish/config.fish)
dkctl env --shell fish | source
```

```powershell
# PowerShell ($PROFILE)
dkctl env | Invoke-Expression
```

- `--shell`을 생략하면 OS 기본값을 씁니다. Windows는 powershell, 그 밖에는 `$SHELL` 기준입니다.
- **cmd.exe는 지원하지 않습니다**(`--shell cmd`는 오류). PowerShell을 쓰세요.
- Windows의 Git Bash에서 `--shell bash`를 쓰면 KUBECONFIG는 Windows 경로 그대로, PATH는 `/c/...` 형식으로 나옵니다.
- kubectl shim을 쓰려면 먼저 `dkctl shim install`을 실행합니다. 그러면 `~/.dkctl/bin/kubectl`이 생겨 `kubectl ...`이 dkctl 내장 kubectl로 동작합니다.
- 셸 완성: `dkctl completion bash|zsh|fish|powershell`. kubectl 하위 완성도 함께 동작합니다.

`dkctl env`를 쓰지 않아도 `dkctl kubectl ...`과 `dkctl tui`는 실행할 때마다 체인을 스스로 설정합니다.

## 3. 처음 설정하기

```bash
dkctl config sync               # 표준 설정 받기 → ~/.dkctl/kubeconfig, ~/.dkctl/k9s 생성
dkctl auth profiles             # 필요한 AWS 프로필이 ~/.aws/config에 있는지 점검
dkctl auth profiles --example   # 없는 프로필은 이 예시를 보고 ~/.aws/config에 직접 추가
dkctl login <cluster>           # SSO면 aws sso login 실행, MFA 프로필이면 코드 입력
dkctl use <cluster>             # current-context = <cluster>-ro
dkctl kubectl get pods -A
dkctl tui
```

- dkctl은 `~/.aws/config`를 만들거나 고치지 않습니다.
- SSO 프로필로 로그인하려면 AWS CLI v2(`aws`)가 필요합니다.
- 개인 프로필 이름이 카탈로그와 다르면 `~/.dkctl/config.yaml`에서 바꿉니다. 바꾼 뒤 `dkctl config apply`를 실행합니다.

```yaml
apiVersion: dkctl/v1
kind: UserConfig
standard:
  repo: ""
  ref: ""
profiles:
  <cluster>:
    ro: <my-ro-profile>
    rw: <my-rw-profile>
```

**오프라인 설치.** 네트워크나 VPN 밖이라 표준 설정 저장소에 접근할 수 없으면, 저장소 사본(USB 등으로 받은 git 저장소)으로 동기화합니다.

```bash
dkctl config sync --repo /path/to/dkctl-config     # file:// URL도 됩니다
```

이 repo 값은 고정값으로 저장됩니다. 나중에 네트워크가 되면 `dkctl config sync --unpin`으로 기본 저장소로 돌아갑니다.

**표준 설정이 없을 때.**

- `dkctl kubectl`은 사용자 kubeconfig로 그대로 동작합니다.
- `dkctl tui`는 빈 설정으로 실행되고 sync를 안내합니다.
- `use`, `clusters`, `login`은 sync를 안내하고 종료 코드 1로 끝납니다.

## 4. 일상 사용

컨텍스트 이름은 `<cluster>-ro`(읽기전용)와 `<cluster>-rw`(쓰기)입니다.

```bash
dkctl clusters                         # NAME REGION ACCOUNT RO-PROFILE RW-PROFILE CURRENT
dkctl use <cluster>                    # 읽기전용으로 전환
dkctl use <cluster> --rw               # 쓰기 컨텍스트로 전환(stderr에 [주의] 안내)
dkctl kubectl --context <cluster>-rw rollout restart deploy/<name> -n <ns>   # 일회성 쓰기
dkctl use <cluster>                    # 읽기전용으로 복귀
dkctl auth whoami --context <cluster>-rw
```

- **rw 상태는 유지됩니다.** `dkctl use --rw`는 kubeconfig의 current-context를 바꾸므로 모든 터미널과 이후 세션에 남습니다. `config sync`/`apply`도 rw를 ro로 되돌리지 않습니다.
  - `dkctl clusters`와 `dkctl doctor`가 `[주의] 쓰기 권한 컨텍스트 유지 중: <cluster>-rw`로 알려 줍니다.
  - 작업이 끝나면 `dkctl use <cluster>`로 돌아오세요.
- **`[rw] <context>` 표시:** kubectl/`dkctl tui`의 적용 컨텍스트가 dkctl rw 컨텍스트이면 stderr에 한 줄 표시합니다. stderr가 터미널일 때만 표시하므로, 파이프나 스크립트 출력에는 나오지 않습니다. 표시일 뿐 명령을 막지는 않습니다.
- **셸 프롬프트:** dkctl에는 prompt 명령이 없습니다. 현재 컨텍스트를 프롬프트에 넣으려면 다음처럼 합니다.
  ```bash
  # bash
  PS1='[$(kubectl config current-context 2>/dev/null)] \w \$ '
  # zsh
  setopt PROMPT_SUBST; PROMPT='[$(kubectl config current-context 2>/dev/null)] %~ %# '
  ```
  `dkctl env`를 적용해 kubectl이 dkctl 체인을 보는 셸에서 씁니다. 명령마다 kubeconfig를 읽으므로 느리면 빼세요.
- **토큰과 캐시:**
  - EKS 토큰은 약 14분간 캐시됩니다.
  - MFA assume-role 임시 자격증명은 만료 5분 전까지 `~/.dkctl/cache/aws`에 캐시되어, 그동안 MFA를 다시 묻지 않습니다.
  - Unix에서는 파일 권한 0600으로 보호합니다. Windows에서는 파일 권한 대신 DPAPI(현재 사용자 범위)로 암호화해 저장합니다.
  - 지우기: `dkctl cache clear`(전부) 또는 `dkctl cache clear --cluster <cluster>`.
- **다른 도구:** IDE, Lens, `kubectl`(shim이 아닌 별도 설치본)도 dkctl 컨텍스트를 쓸 수 있습니다. kubeconfig의 exec 플러그인이 dkctl 절대 경로와 `DKCTL_HOME`을 담고 있어 같은 캐시를 씁니다. 다만 터미널이 없으면 MFA를 물을 수 없으므로 먼저 `dkctl login`을 실행해 두세요.
- **dkctl 체인 없이 kubectl 쓰기:** `DKCTL_KUBECONFIG_MODE=passthrough dkctl kubectl ...` 또는 `--kubeconfig <file>`.

## 5. k9s (`dkctl tui`)

```bash
dkctl tui                          # current-context로 실행
dkctl tui --context <cluster>-ro -c pods
dkctl tui info                     # 설정·로그 경로 확인(클러스터 연결 없음)
dkctl tui version
```

- **설정 위치:**
  - `K9S_CONFIG_DIR=~/.dkctl/k9s`, 로그는 `~/.dkctl/logs/k9s/k9s.log`입니다.
  - 셸에 `K9S_CONFIG_DIR`이 설정되어 있어도 dkctl이 덮어씁니다. 다른 디렉터리를 쓰려면 `dkctl tui --dkctl-k9s-dir <dir>`를 씁니다.
  - 기존 k9s 설정 디렉터리(`~/.config/k9s`, `~/Library/Application Support/k9s`, `%LOCALAPPDATA%\k9s`)는 건드리지 않습니다.
- **개인 설정은 `~/.dkctl/overrides/k9s/`에 둡니다.**
  - 같은 이름 파일(`config.yaml`, `hotkeys.yaml`, `aliases.yaml`, `views.yaml`, `plugins.yaml`, `skins/*.yaml`)이 표준 설정 위에 병합됩니다.
  - `~/.dkctl/k9s`의 전역 관리 파일은 `dkctl config apply`/`sync` 때마다 다시 만들어집니다. k9s 화면에서 바꾼 전역 설정(예: 전역 `config.yaml`)은 다음 apply에서 사라집니다.
  - 컨텍스트별 `config.yaml`(활성 namespace 등 k9s가 기록하는 파일)은 보존됩니다. 다만 rw 컨텍스트의 스킨 키는 dkctl이 관리합니다.
- **항상 꺼지는 설정:** 최신 릴리스 확인(`skipLatestRevCheck: true`)과 이미지 취약점 스캔(`imageScans.enable: false`)은 오버라이드로도 켤 수 없습니다.
- **XDG 플러그인:** k9s는 `K9S_CONFIG_DIR`과 무관하게 XDG 데이터·설정 디렉터리의 `k9s/plugins/`를 읽습니다. 거기에 둔 개인 플러그인은 `dkctl tui`에서도 로드됩니다. 읽기만 합니다.
- **kubectl 호출:** k9s 안의 edit, shell, attach, cp, 노드 셸, apply/delete와 `command: kubectl` 플러그인은 dkctl 내장 kubectl로 실행됩니다. PATH에 kubectl이 없어도 됩니다. 셸 스크립트 플러그인 안의 `kubectl`은 `~/.dkctl/bin` shim이 처리합니다.
- **MFA/SSO와 k9s:**
  - `dkctl tui`는 시작하기 전에 적용 컨텍스트의 토큰을 미리 받습니다. MFA 입력이나 SSO 안내는 이때 나옵니다.
  - k9s가 실행 중일 때는 `DKCTL_NONINTERACTIVE=1`이 설정되어 프롬프트를 띄울 수 없습니다. 그래서 k9s 안에서 **아직 로그인하지 않은 다른 MFA/SSO 컨텍스트로 바꾸면 인증이 실패합니다.**
  - 이때는 k9s를 나와 `dkctl login <cluster>`를 실행한 뒤 다시 들어갑니다.
- **사전 인증 실패:** k9s를 띄우지 않고 종료합니다. 다른 컨텍스트를 보려면 `--context`를 지정합니다.
- **원격 셸:** SSH 원격 세션에서 색이 이상하면 `COLORTERM=truecolor`를 설정해 보세요.

## 6. kubectl config 기록 위치

dkctl 체인(`~/.dkctl/kubeconfig` → 사용자 파일)에서 `kubectl config ...`가 쓰는 파일은 다음과 같습니다(client-go 동작).

| 동작 | 기록되는 파일 |
|---|---|
| `use-context`(current-context 변경) | 체인에서 처음으로 존재하는 파일 → **dkctl kubeconfig** |
| 기존 context/cluster/user 수정(`set-context --current --namespace=x`, `set-cluster X`, `delete-context` 등) | 그 항목이 정의된 파일. 사용자 파일의 컨텍스트면 **사용자 파일이 수정됩니다** |
| 새 항목 추가(`set-context new`, `aws eks update-kubeconfig`, `kind create cluster` 등) | 체인의 첫 파일 → **dkctl kubeconfig** |

- 사용자 파일이 수정되는 두 번째 경우는 사용자가 직접 실행한 kubectl의 동작입니다. dkctl 자체는 사용자 파일에 쓰지 않습니다.
- `dkctl config apply`/`sync`가 보존하는 것:
  - dkctl kubeconfig에 추가된 사용자 항목
  - dkctl 컨텍스트의 namespace 변경
  - 사용자 컨텍스트를 가리키는 current-context
- `dkctl-` 접두사의 cluster/user와 그것을 쓰는 context는 dkctl이 관리하므로 apply 때 다시 만들어집니다.

## 7. 표준 설정 고정과 상태

```bash
dkctl config sync --ref <tag|branch|full-sha>   # 성공하면 config.yaml에 고정
dkctl config sync --repo <url> --ref <sha>      # 다른 저장소와 함께 고정
dkctl config sync --dry-run                     # 검증·변경 요약만
dkctl config sync --unpin                       # 고정 해제(빌드 기본 저장소, stable)
dkctl config status                             # repo, ref, commit, 동기화 시각, 클러스터·관리 파일 수
dkctl config status --check-remote              # 원격 최신 여부(최신/뒤처짐/원격 확인 불가)
dkctl config path                               # dkctl이 쓰는 경로
```

- **ref 규칙:**
  - 커밋은 전체 40자리(또는 64자리) SHA만 받습니다. 짧은 SHA는 거부합니다.
  - `-`로 시작하는 repo/ref는 거부합니다.
  - `--unpin`은 `--repo`, `--ref`와 함께 쓸 수 없습니다.
- **오래된 동기화:** 마지막 sync가 7일보다 오래되면 `use`, `clusters`, `tui`가 하루 한 번 안내합니다. 자동 동기화는 하지 않습니다.
- **`[보안 확인 필요]` 블록:** 엔드포인트·CA·계정 ID 변경, 클러스터 추가, 플러그인·핫키의 실행 항목(command, args, pipes 등) 변경이 있으면 표시됩니다. 내용을 확인하세요.

`config sync` 종료 코드는 다음과 같습니다. 실패하면 기존 설정은 그대로 유지되고, 메시지 끝에 `기존 설정 유지: <commit>`이 붙습니다.

| 코드 | 의미 |
|---|---|
| 0 | 성공 |
| 10 | 네트워크(호스트 해석·연결 실패, 타임아웃). 네트워크/VPN 확인 |
| 11 | 인증 실패. git 자격증명 확인 |
| 12 | ref 없음 |
| 13 | 표준 설정 검증 실패 |
| 14 | 서명 검증 실패 |
| 2 | 표준 설정 저장소가 지정되지 않음(`--repo` 필요) |
| 1 | 그 밖(잠금 대기 초과, git 없음, 인자 오류 등) |

## 8. 진단 (`dkctl doctor`)

각 항목을 OK/INFO/WARN/FAIL로 표시하고 해결 방법을 함께 출력합니다. FAIL이 하나라도 있으면 종료 코드 1입니다.

1. dkctl 홈 쓰기 가능 여부
2. git 존재 여부와 버전. 서명 검증이 켜진 빌드는 2.34 이상이 필요합니다.
3. SSO 프로필이 있을 때 aws CLI 존재 여부
4. 표준 설정 동기화 여부와 경과 일수
5. kubeconfig exec 경로와 현재 실행 파일의 일치 여부
6. kubectl shim의 존재와 신선도
7. 카탈로그가 요구하는 AWS 프로필의 존재
8. 사용자 kubeconfig와 컨텍스트 이름 충돌
9. Windows 콘솔 호스트(Windows Terminal 권장)
10. 셸의 `K9S_CONFIG_DIR` 안내
11. Windows에서 `HOME`과 `USERPROFILE` 불일치
12. rw current-context 유지 여부
13. ro와 rw가 같은 AWS 프로필로 해석되는 클러스터
14. `DKCTL_EXTRA_ENDPOINT_HOSTS` 설정 여부
15. Unix에서 dkctl 홈·캐시 디렉터리의 소유자와 권한

## 9. 업그레이드·다운그레이드·제거

kubeconfig의 exec `command`에는 dkctl 실행 파일의 **절대 경로**가 들어갑니다.

- shim 같은 안정 경로를 쓰지 않는 이유가 있습니다. Windows의 shim은 하드링크나 복사본이라, 업그레이드 뒤에도 옛 바이너리를 가리키기 때문입니다.
- 그래서 설치 위치를 옮기거나 다른 경로의 바이너리로 바꾸면 `dkctl config apply`로 경로를 갱신해야 합니다.
- 경로가 다르면 대화형 명령이 경고합니다.

**업그레이드**

- **macOS/Linux:**
  1. 바이너리를 교체합니다(체크섬 확인, macOS는 quarantine 해제).
  2. `dkctl shim install`
  3. `dkctl config apply`
- **Windows:**
  1. dkctl, `dkctl tui`, shim kubectl을 쓰는 터미널·IDE 세션을 모두 종료합니다. 실행 중인 exe는 교체할 수 없습니다.
  2. `dkctl.exe`를 교체합니다.
  3. `dkctl shim install`
  4. `dkctl config apply`

**다운그레이드**

1. 바이너리를 교체합니다.
2. `dkctl config sync`로 state.json을 다시 씁니다. 새 버전이 쓴 상태 파일(formatVersion이 더 큼)은 옛 버전이 읽지 못해, `표준 설정 상태 파일이 더 새로운 dkctl로 만들어졌습니다…` 오류가 납니다.
3. `dkctl cache clear`

표준 설정의 `minDkctlVersion`이 옛 버전보다 높으면 sync가 검증 오류(13)로 실패합니다. 이 경우 표준 설정의 옛 ref로 고정합니다(`--ref`).

**제거**

1. `dkctl shim uninstall`
2. 셸 rc의 `dkctl env` 줄을 지웁니다.
3. `~/.dkctl`과 바이너리를 지웁니다.

사용자의 `~/.kube/config`, `~/.aws/*`, 기존 k9s 설정은 dkctl이 바꾸지 않았으므로 그대로 남습니다.

## 10. 문제 해결

| 증상 | 조치 |
|---|---|
| `error: You must be logged in to the server (Unauthorized)` | IAM 주체가 클러스터 access entry에 없거나 ARN이 다릅니다. `dkctl auth whoami --context <ctx>`로 ARN을 확인하고 [eks-prerequisites.md](eks-prerequisites.md)를 봅니다 |
| `SSO 세션이 만료되었습니다. 'dkctl login <cluster>' 또는 'aws sso login --profile <p>'를 실행하세요.` | `dkctl login <cluster>` |
| `MFA 입력이 필요하지만 대화형 터미널이 아닙니다. 먼저 'dkctl login <cluster>'를 실행하세요.` | IDE/k9s 안 등 터미널이 없는 곳입니다. 터미널에서 `dkctl login <cluster>`(rw는 `--rw`) |
| `AWS 프로필 '<p>'가 없습니다…` | `dkctl auth profiles --example`을 보고 `~/.aws/config`에 추가 |
| `AWS 자격증명의 남은 유효시간이 너무 짧습니다…` | `dkctl login <cluster>`로 다시 로그인 |
| `kubectl shim이 오래되었습니다. 'dkctl shim install'을 실행하세요.` | dkctl을 교체한 뒤 shim을 다시 만들지 않았습니다. `dkctl shim install` |
| kubeconfig exec 경로가 현재 실행 파일과 다르다는 경고 | `dkctl config apply` |
| `표준 설정 파일이 동기화 이후 로컬에서 변경되었습니다…` | `~/.dkctl/standard/current`를 직접 고치지 마세요. `dkctl config sync` |
| `다른 sync가 진행 중입니다…` | 다른 터미널의 sync가 끝난 뒤 다시 실행 |
| `dkctl tui` 화면이 깨짐(Windows) | Windows Terminal 사용. Windows 10 conhost는 알려진 이슈 |
| 캐시 경고(디렉터리 권한) | `chmod 700 ~/.dkctl ~/.dkctl/cache`. 공유 경로라면 `--home`/`DKCTL_HOME`을 본인 소유 경로로 |

자세한 로그는 `--log-level debug`로 봅니다(토큰·키 같은 비밀은 어떤 레벨에서도 출력하지 않습니다).

## 수동 체크리스트

아래 항목은 사람이 버전 태그 전에 직접 수행합니다. 자동 테스트나 에이전트는 수행하지 않습니다.

- [ ] Windows 11 + Windows Terminal에서 `dkctl tui` 확인:
  - 렌더링
  - 창 크기 조절
  - 셸 진입(Linux 파드, 가능하면 Windows 파드)
  - edit
  - 플러그인 실행
- [ ] Windows 10 conhost: 렌더링 깨짐 여부를 기록만 합니다(알려진 이슈로 문서화).
- [ ] macOS arm64: `dkctl tui`, shim, SSO 안내 문구
- [ ] SSH 원격 세션: `COLORTERM=truecolor` 안내 확인
- [ ] darwin의 `CGO_ENABLED=0` 빌드에서 DNS 해석: VPN split-DNS 환경에서 사내 EKS 엔드포인트가 해석되는지, 실제 사내 환경에서 점검
- [ ] 브라우저로 받은 GitHub Actions 아티팩트(바깥 zip 해제 후 안의 아카이브)로 다음이 문서대로 동작하는지:
  - macOS quarantine 해제 절차
  - Windows SmartScreen 안내
  - checksums.txt 검증 절차
- [ ] 이 문서의 업그레이드·다운그레이드 절차를 한 번씩 따라 해 보기
