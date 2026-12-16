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
   - `https://github.com/ideyedi/dkctl/actions`에서 `main` 브랜치의 CI 실행 → `dkctl-snapshot` 아티팩트를 받습니다.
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
  - sh 계열(`sh`, `dash`, `ash`, `ksh`, `mksh`)은 bash 구문을 씁니다. `$SHELL`이 비어 있어도 bash 구문입니다.
  - tcsh, nu처럼 지원하지 않는 셸이면 `지원하지 않는 셸 "<셸>"입니다($SHELL). --shell bash|zsh|fish|powershell을 지정하세요` 오류(종료 코드 1)로 끝납니다.
- 출력은 `KUBECONFIG` 줄과 PATH 줄 두 줄이며, 현재 PATH와 상관없이 항상 같습니다. 그래서 셸 rc에 그대로 넣을 수 있습니다.
  - bash/zsh: `export KUBECONFIG='…'`, `export PATH='…/.dkctl/bin':"$PATH"`
  - fish: `set -gx KUBECONFIG '…'`, `set -gx PATH '…/.dkctl/bin' $PATH`
  - PowerShell: `$env:KUBECONFIG = '…'`, `$env:Path = '…\.dkctl\bin' + [IO.Path]::PathSeparator + $env:Path`. macOS·Linux의 pwsh는 환경 변수 이름의 대소문자를 구분하므로 `$env:PATH = '…/.dkctl/bin' + [IO.Path]::PathSeparator + $env:PATH`로 출력합니다(명세와 다른 점, [architecture.md](architecture.md#10-명세와-다른-점)).
- PATH 줄은 `~/.dkctl/bin`을 PATH 맨 앞에 추가합니다. 같은 셸에서 여러 번 적용하면(하위 셸에서 rc를 다시 읽는 경우 등) PATH에 같은 항목이 중복으로 들어가지만 동작에는 영향이 없습니다.
- shim이 Homebrew나 시스템 kubectl보다 먼저 실행되도록, 셸 rc에서 `eval "$(dkctl env)"`는 PATH를 바꾸는 다른 줄(`brew shellenv` 등)보다 뒤에 둡니다.
- **cmd.exe는 지원하지 않습니다**(`--shell cmd`는 오류). PowerShell을 쓰세요.
- Windows의 Git Bash에서 `--shell bash`를 쓰면 KUBECONFIG는 Windows 경로 그대로, PATH는 `/c/...` 형식으로 나옵니다.
- kubectl shim을 쓰려면 먼저 `dkctl shim install`을 실행합니다. 그러면 `~/.dkctl/bin/kubectl`이 생겨 `kubectl ...`이 dkctl 내장 kubectl로 동작합니다.
- 셸 완성: `dkctl completion bash|zsh|fish|powershell`. kubectl 하위 완성도 함께 동작합니다.

`dkctl env`를 쓰지 않아도 `dkctl kubectl ...`과 `dkctl tui`는 실행할 때마다 체인을 스스로 설정합니다.

## 3. 처음 설정하기

```bash
dkctl config sync               # 표준 설정 받기 → ~/.dkctl/kubeconfig, ~/.dkctl/k9s 생성
dkctl auth profiles             # 필요한 AWS 프로필이 AWS 설정 파일에 있는지 점검
dkctl auth profiles --example   # 없는 프로필은 이 예시를 보고 ~/.aws/config에 직접 추가
dkctl login <cluster>           # SSO면 aws sso login 실행, MFA 프로필이면 코드 입력
dkctl use <cluster>             # current-context = <cluster>-ro
dkctl kubectl get pods -A
dkctl tui
```

- dkctl은 `~/.aws/config`를 만들거나 고치지 않습니다.
- `dkctl auth profiles`는 `AWS_CONFIG_FILE`, `AWS_SHARED_CREDENTIALS_FILE`을 따릅니다. 없는 프로필이 있으면 확인한 파일 경로를 함께 알려 줍니다.
  - 없는 프로필이나 쓸 수 없는 프로필(KIND 열에 `오류: …`)이 있으면 종료 코드 1로 끝납니다.
- SSO 프로필로 로그인하려면 AWS CLI v2(`aws`)가 필요합니다.
- 개인 프로필 이름이 카탈로그와 다르면 `~/.dkctl/config.yaml`에서 바꿉니다. 바꾼 뒤 `dkctl config apply`를 실행합니다.
- dkctl 홈(`~/.dkctl`)은 `--home <dir>` 또는 `DKCTL_HOME`으로 바꿀 수 있습니다. 맨 앞의 `~`는 사용자 홈으로 바뀝니다(`--home=~/x`, 따옴표 안의 값 포함).
  - 지정한 경로가 디렉터리가 아닌 파일이거나 대상이 없는 심볼릭 링크이면 오류로 끝납니다.
  - `HOME`이 없는 환경(CI, cron 등)에서 dkctl 홈을 정할 수 없으면 `dkctl kubectl`은 오류로 끝납니다. 다만 `--kubeconfig`를 주거나 `DKCTL_KUBECONFIG_MODE=passthrough`이면 경고 한 줄을 출력하고 dkctl 기능(캐시 위치, rw 표시) 없이 kubectl을 실행합니다. 이때 kubectl 캐시는 upstream kubectl처럼 `--cache-dir`, `KUBECACHEDIR`, `~/.kube/cache` 순으로 정해지며(`HOME`이 없으면 현재 디렉터리의 `.kube/cache`), 경고에 그 경로가 나옵니다. 클러스터에 연결하는 명령이면 kubectl이 그 위치에 캐시를 씁니다. dkctl 홈 밖에 캐시가 생기므로, 원하지 않으면 `--cache-dir`이나 `KUBECACHEDIR`를 지정하거나 `DKCTL_HOME`을 설정합니다.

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
  - `dkctl clusters`는 stderr에 `[주의] 쓰기 권한 컨텍스트 유지 중: <cluster>-rw`를 출력합니다.
  - `dkctl doctor`도 stderr에 같은 `[주의] …` 줄을 출력하고, 결과 목록에는 `[WARN] current-context: 쓰기 권한 컨텍스트 유지 중: <cluster>-rw` 줄로 보여 줍니다(8절).
  - 작업이 끝나면 `dkctl use <cluster>`로 돌아오세요.
- **`[rw] <context>` 표시:** kubectl/`dkctl tui`가 dkctl rw 자격증명(user `dkctl-*-rw`)을 쓰면 stderr에 한 줄 표시합니다.
  - stderr가 터미널일 때만 표시하므로, 파이프나 스크립트 출력에는 나오지 않습니다. 표시일 뿐 명령을 막지는 않습니다.
  - kubectl은 kuberc 별칭·기본값과 `--context`, `--user`를 적용한 뒤의 실제 컨텍스트와 user로 판단합니다. `--user`로 rw user를 지정하면 `[rw] <context> (user <user>)`로 표시합니다.
  - 셸 자동 완성 중에는 표시하지 않습니다.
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
  - Unix에서 dkctl 홈이나 `cache/` 디렉터리가 본인 소유가 아니거나 group/other 쓰기 권한이 있으면, 또는 캐시 디렉터리가 심볼릭 링크이면 경고하고 그 실행에서는 토큰·자격증명 캐시를 쓰지 않습니다.
  - 홈이 안전하지 않으면 대부분의 dkctl 명령도 실행할 때마다 `경고: dkctl 홈이 안전하지 않습니다…`를 출력합니다. 다른 사용자가 kubeconfig의 exec 명령이나 k9s 플러그인을 바꿀 수 있기 때문입니다. `chmod 700`으로 고치거나 본인 소유 경로를 `--home`으로 지정합니다.
  - kubectl·k9s의 discovery/HTTP 캐시(`~/.dkctl/cache/kube`)도 dkctl이 0700 디렉터리로 만듭니다. client-go는 이 캐시 파일을 0660으로 만들기 때문에, Unix에서는 dkctl이 이 트리를 0700/0600으로 줄입니다.
    - `dkctl kubectl`(shim 포함): kubectl을 실행하기 전과 끝난 뒤. 실행 전 처리로 중단된 실행(`-w`, `logs -f`, `port-forward`의 Ctrl-C 등)이 남긴 파일도 고쳐집니다.
    - `dkctl tui`: k9s를 띄우기 전(이전 실행이 남긴 파일 포함), 클러스터에 연결하는 실행이면 k9s 시작 약 2.5초 뒤와 그 뒤 15초마다, k9s가 돌아온 뒤, 신호로 끝날 때. k9s는 `:q`에서 바로 프로세스를 끝내므로 마지막 처리는 다음 `dkctl kubectl`/`dkctl tui` 실행으로 미뤄질 수 있습니다.
    - `KUBECACHEDIR`를 직접 지정하면 그 위치는 건드리지 않습니다.
  - 지우기: `dkctl cache clear`(전부) 또는 `dkctl cache clear --cluster <cluster>`.
    - `--cluster`에 빈 값(`--cluster=`, 비어 있는 셸 변수 등)을 주면 전부 지우지 않고 오류(종료 코드 1)로 끝납니다. 전부 지우려면 `--cluster` 없이 실행합니다.
    - `--cluster`는 카탈로그의 클러스터 이름이어야 하므로 표준 설정을 동기화한 뒤에 씁니다. 지울 파일이 없으면 `클러스터 '<cluster>'에 삭제할 캐시 파일이 없습니다.`를 출력합니다.
- **다른 도구:** IDE, Lens, `kubectl`(shim이 아닌 별도 설치본)도 dkctl 컨텍스트를 쓸 수 있습니다. kubeconfig의 exec 플러그인이 dkctl 절대 경로와 `DKCTL_HOME`을 담고 있어 같은 캐시를 씁니다. 다만 터미널이 없으면 MFA를 물을 수 없으므로 먼저 `dkctl login`을 실행해 두세요.
- **dkctl 체인 없이 kubectl 쓰기:** `DKCTL_KUBECONFIG_MODE=passthrough dkctl kubectl ...` 또는 `--kubeconfig <file>`.
  - passthrough는 dkctl이 체인을 덧붙이지 않을 뿐, 현재 `KUBECONFIG`는 그대로 씁니다.
  - 값은 정확히 `passthrough`여야 합니다. 다른 값(`Passthrough`, 오타 등)이면 `경고: DKCTL_KUBECONFIG_MODE="<값>" 값은 알 수 없어 무시하고 dkctl KUBECONFIG 체인을 씁니다…`를 출력하고 체인을 씁니다.
  - `eval "$(dkctl env)"`를 적용한 셸은 `KUBECONFIG`에 이미 dkctl kubeconfig가 들어 있습니다. 그래서 passthrough만으로는 dkctl 컨텍스트(rw current-context 포함)가 그대로 적용됩니다.
  - 이런 셸에서는 `KUBECONFIG`도 함께 바꾸거나 `--kubeconfig`를 줍니다.
    ```bash
    KUBECONFIG=~/.kube/config DKCTL_KUBECONFIG_MODE=passthrough dkctl kubectl get pods
    dkctl kubectl --kubeconfig ~/.kube/config get pods
    ```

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
  - `--dkctl-k9s-dir`로 준 디렉터리도 dkctl이 관리합니다. 처음 쓸 때 표준 설정을 렌더링하고, 강제 키를 `config.yaml`에 씁니다(기존 `config.yaml`의 주석은 사라집니다). 맨 앞의 `~`는 사용자 홈으로 바뀝니다.
  - 그 뒤 `config sync`/`apply`는 `~/.dkctl/k9s`만 갱신합니다. 이 디렉터리는 `dkctl config apply --k9s-dir <dir>`로 갱신합니다. 오래되었으면 `dkctl tui`가 안내합니다.
  - `--dkctl-k9s-dir`와 `dkctl config apply --k9s-dir`에는 k9s 전용 새 디렉터리를 줍니다. 두 옵션은 같은 규칙으로 다음 디렉터리를 거부합니다. 이때 그 디렉터리에는 아무것도 쓰지 않고 종료 코드 1로 끝납니다.
    - 기존 k9s 설정·데이터·상태·캐시 디렉터리(`~/.config/k9s`, `~/Library/Application Support/k9s`, `%LOCALAPPDATA%\k9s` 등)와 그 안의 경로
    - 셸의 `K9S_CONFIG_DIR`가 가리키는 개인 k9s 설정 디렉터리와 그 안의 경로
    - 여러 프로그램이 함께 쓰는 디렉터리와 그 상위 디렉터리(OS와 관계없이 모두 검사): 사용자 홈, dkctl 홈 자체, `~/.config`, `~/.local/share`, `~/.local/state`, `~/.cache`, `~/Library/Application Support`, `~/Library/Caches`, 환경변수 `XDG_CONFIG_HOME`·`XDG_DATA_HOME`·`XDG_STATE_HOME`·`XDG_CACHE_HOME`·`APPDATA`(`%APPDATA%`)·`LOCALAPPDATA`(`%LOCALAPPDATA%`)가 가리키는 디렉터리, k9s 기본 디렉터리 각각의 상위 디렉터리
    - dkctl 홈 안에서 dkctl이 자기 데이터를 두는 곳: `overrides`, `standard`, `cache`, `logs`, `bin`, `kubeconfig*`, `config.yaml`, 기본 k9s 디렉터리의 하위 경로
    - dkctl 홈 안의 다른 경로는 새 디렉터리, 빈 디렉터리, dkctl이 관리하던 디렉터리만 쓸 수 있습니다.
  - 기본 디렉터리(`~/.dkctl/k9s`)를 주면 옵션이 없을 때와 같습니다.
  - dkctl이 관리한 적 없는 다른 디렉터리를 주면 config.yaml을 다시 쓴다는 경고를 출력한 뒤 진행합니다.
  - 그래서 기존 k9s 설정 디렉터리(`~/.config/k9s`, `~/Library/Application Support/k9s`, `%LOCALAPPDATA%\k9s`)는 어느 명령으로도 건드리지 않습니다.
- **실행 조건:** 클러스터에 연결하는 실행은 터미널(TTY)이 필요합니다. 터미널이 아니면 `오류: dkctl tui는 터미널(TTY)에서 실행해야 합니다`로 끝납니다(종료 코드 1). k9s 하위 명령 `info`, `version`, `help`, `completion`과 `-h`/`--help`는 클러스터에 연결하지 않으므로 터미널 없이도 됩니다.
  - `--context`로 없는 컨텍스트를 주면 `오류: kubeconfig에 없는 컨텍스트입니다: "<이름>". 사용 가능: …`처럼 사용 가능한 컨텍스트 목록과 함께 종료 코드 1로 끝납니다.
  - Unix에서 `TERM`이 비어 있거나 `dumb`이면(Emacs 셸, 일부 IDE 콘솔 등) k9s를 띄우지 않고 `… TERM=xterm-256color 등으로 설정하세요` 오류로 끝납니다.
  - `info`, `version`, `help`, `completion` 같은 k9s 하위 명령은 k9s에 그대로 넘어갑니다. `dkctl tui completion <shell>`은 k9s가 만든 완성 스크립트를 출력할 뿐이므로, dkctl 셸 자동 완성은 `dkctl completion <shell>`을 씁니다.
- **개인 설정은 `~/.dkctl/overrides/k9s/`에 둡니다.**
  - 같은 이름 파일(`config.yaml`, `hotkeys.yaml`, `aliases.yaml`, `views.yaml`, `plugins.yaml`, `skins/*.yaml`)이 표준 설정 위에 병합됩니다.
  - **수정한 뒤 `dkctl config apply`를 실행해야 반영됩니다.** `dkctl tui`는 오버라이드가 바뀐 것을 알아채면 안내만 하고, 직접 반영하지는 않습니다.
  - `~/.dkctl/k9s`의 전역 관리 파일은 `dkctl config apply`/`sync` 때마다 다시 만들어집니다. k9s 화면에서 바꾼 전역 설정(예: 전역 `config.yaml`)은 다음 apply에서 사라집니다.
  - 컨텍스트별 `config.yaml`(활성 namespace 등 k9s가 기록하는 파일)은 보존됩니다. 다만 rw 컨텍스트의 스킨 키는 dkctl이 관리합니다.
  - 오버라이드의 플러그인·핫키 `shortCut`에도 표준 저장소와 같은 k9s 규칙이 적용됩니다([standard-repo.md](standard-repo.md)의 단축키 항목). 다만 dkctl은 오버라이드의 단축키를 검사하지 않으므로 경고 없이 동작하지 않을 수 있습니다.
    - k9s 전역 키(`Ctrl-A`, `Ctrl-C`, `Ctrl-E`, `Ctrl-G`, `Ctrl-P`, `?`)에 둔 항목은 `override: true`를 줘도 실행되지 않습니다. 예를 들어 `Ctrl-P`는 k9s가 설정 저장 키로 먼저 처리합니다.
    - 한 글자 키는 `a`-`z`, `0`-`9`, `?`, `/`만 씁니다(대문자는 `Shift-A` 형식). `[`, `]`, `-` 같은 키를 쓴 항목은 k9s가 불러오지 않습니다.
- **항상 꺼지는 설정:** 최신 릴리스 확인(`skipLatestRevCheck: true`)과 이미지 취약점 스캔(`imageScans.enable: false`)은 오버라이드로도 켤 수 없습니다.
- **XDG 플러그인:** k9s는 `K9S_CONFIG_DIR`과 무관하게 XDG 데이터·설정 디렉터리의 `k9s/plugins/`를 읽습니다. 거기에 둔 개인 플러그인은 `dkctl tui`에서도 로드됩니다. 읽기만 합니다.
- **kubectl 호출:** k9s 안의 edit, shell, attach, cp, 노드 셸, apply/delete와 `command: kubectl` 플러그인은 dkctl 내장 kubectl로 실행됩니다. PATH에 kubectl이 없어도 됩니다. 셸 스크립트 플러그인 안의 `kubectl`은 `~/.dkctl/bin` shim이 처리합니다.
- **MFA/SSO와 k9s:**
  - `dkctl tui`는 시작하기 전에 적용 컨텍스트의 토큰을 미리 받습니다. MFA 입력이나 SSO 안내는 이때 나옵니다.
  - k9s가 실행 중일 때는 `DKCTL_NONINTERACTIVE=1`이 설정되어 프롬프트를 띄울 수 없습니다. 그래서 k9s 안에서 **아직 로그인하지 않은 다른 MFA/SSO 컨텍스트로 바꾸면 인증이 실패합니다.**
  - 이때는 k9s를 나와 `dkctl login <cluster>`(rw는 `--rw`)를 실행한 뒤 다시 들어갑니다.
  - k9s 화면에는 연결 실패만 표시됩니다. 인증 실패 이유는 `~/.dkctl/logs/k9s/exec-credential.log`에 남습니다. `dkctl tui`가 `DKCTL_EXEC_LOG`로 이 파일을 지정하므로, k9s 화면이 떠 있는 동안의 `dkctl eks token` 오류는 화면을 깨뜨리지 않도록 이 파일에만 기록됩니다.
  - k9s에서 시작한 edit, shell, 셸 플러그인처럼 k9s 화면이 터미널을 내준 동안에는 오류가 터미널(stderr)에도 나오고 이 파일에도 남습니다.
- **사전 인증 실패:** dkctl 컨텍스트면 k9s를 띄우기 전에 토큰을 받고, API 서버에 최대 5초 동안 인증을 확인합니다. 토큰을 받지 못하거나 클러스터가 토큰을 거부하면(`클러스터가 인증을 거부했습니다(401)` 등, access entry 없음) k9s를 띄우지 않고 종료 코드 1로 끝납니다. 서버에 연결하지 못한 경우는 k9s가 처리하도록 그대로 진행합니다.
  - 거부되었으면 `dkctl auth whoami --context <ctx>`로 ARN을 확인하고 [eks-prerequisites.md](eks-prerequisites.md)를 봅니다.
  - 다른 컨텍스트를 보려면 `--context`를 지정합니다.
- **클러스터 연결:**
  - k9s를 띄우기 전에 `클러스터에 연결 중: <context> (<server>)…` 한 줄을 출력합니다(터미널일 때만).
  - VPN이 꺼져 있는 등 API 서버가 응답하지 않으면 k9s는 한동안 기다린 뒤 `Context: n/a`로 컨텍스트 목록을 띄웁니다. 측정해 보면 k9s 쪽 대기는 20초 남짓이었습니다.
  - dkctl 컨텍스트면 그 전에 dkctl이 인증 확인(위 사전 인증)을 위해 최대 5초를 더 기다립니다.
  - k9s의 `--request-timeout`(예: `dkctl tui --request-timeout 5s`)을 주면 k9s 쪽 대기가 줄어듭니다. 다만 대기 시간이 그 값으로 정해지지는 않습니다. 측정에서 `5s`를 줬을 때 목록이 뜰 때까지 13초쯤 걸렸습니다. dkctl의 5초 인증 확인은 이 옵션과 관계없습니다.
  - `Context: n/a`가 보이거나 k9s가 오류로 끝나면 이유는 `~/.dkctl/logs/k9s/k9s.log`에 있습니다. k9s가 오류로 끝나면 dkctl이 볼 로그 경로를 함께 출력합니다.
- **원격 셸:** SSH 원격 세션에서 색이 이상하면 `COLORTERM=truecolor`를 설정해 보세요.
- **화면 용어:** `%CPU/R`, `PROBES(L:R:S)`, Pulses처럼 k9s만 쓰는 표기의 뜻과 kubectl 용어는 [k9s-terms.md](k9s-terms.md)에 있습니다.

## 6. kubectl config 기록 위치

dkctl 체인(`~/.dkctl/kubeconfig` → 사용자 파일)에서 `kubectl config ...`가 쓰는 파일은 다음과 같습니다(client-go 동작).

| 동작 | 기록되는 파일 |
|---|---|
| `use-context`(current-context 변경) | 체인에서 처음으로 존재하는 파일 → **dkctl kubeconfig** |
| 기존 context/cluster/user 수정(`set-context --current --namespace=x`, `set-cluster X`, `delete-context` 등) | 그 항목이 정의된 파일. 사용자 파일의 컨텍스트면 **사용자 파일이 수정됩니다** |
| 새 항목 추가(`set-context new`, `aws eks update-kubeconfig`, `kind create cluster` 등) | 체인의 첫 파일 → **dkctl kubeconfig** |
| 사용자 파일에 정의된 컨텍스트를 `rename-context` | 항목은 **사용자 파일**에서 바뀝니다. 그 컨텍스트가 체인의 current-context였을 때만 새 이름이 **dkctl kubeconfig**의 current-context로 기록됩니다. 사용자 파일의 current-context는 바뀌지 않습니다(아래 참고) |
| 사용자 파일에 정의된 컨텍스트를 `delete-context` | 항목은 **사용자 파일**에서 지워집니다. current-context는 어느 파일에도 새로 기록되지 않습니다(아래 참고) |
| (참고) `dkctl kubectl kuberc set ...` | `$KUBERC`, 없으면 **`~/.kube/kuberc`** |

- 사용자 파일이나 kuberc가 수정되는 경우는 모두 사용자가 직접 실행한 kubectl 명령(upstream 동작)의 결과입니다. dkctl 자체는 사용자 파일과 kuberc에 쓰지 않으므로, 이런 명령을 실행하지 않는 한 두 파일은 바뀌지 않습니다.
- dkctl의 "사용자 파일에 쓰지 않는다"는 원칙(명세 D10)의 예외는 `kubectl config`로 사용자 파일의 항목을 고치는 경우 하나입니다. `kuberc set`은 `kubectl config` 명령이 아니지만 같은 성격(사용자가 직접 실행한 upstream kubectl)이라 함께 적었습니다.
- **current-context가 두 곳에 있습니다.** `dkctl config sync`나 `dkctl use`를 한 뒤에는 dkctl kubeconfig에 자체 current-context(예: `<cluster>-ro`)가 있고, 이것이 보통 상태입니다.
  - dkctl 체인은 dkctl kubeconfig의 값을 씁니다. 그 값이 비어 있을 때만 사용자 파일의 값을 씁니다.
  - 사용자 파일의 current-context는 체인 밖 kubectl이 씁니다. `dkctl env`를 적용하지 않은 셸의 kubectl, `--kubeconfig ~/.kube/config`, `KUBECONFIG=~/.kube/config`로 실행한 passthrough 등입니다.
- **`rename-context`/`delete-context` 뒤, 보통 상태:** 바꾸거나 지운 컨텍스트가 사용자 파일의 current-context였어도 dkctl kubeconfig에는 아무것도 기록되지 않습니다.
  - dkctl 체인은 그대로 동작합니다. `delete-context`도 `removed your active context` 경고를 출력하지 않습니다.
  - 사용자 파일의 current-context는 옛 이름(지운 이름)으로 남습니다. 그래서 **체인 밖 kubectl만** `context was not found for specified context: <옛 이름>` 오류가 납니다.
  - 사용자 파일의 current-context를 직접 고칩니다.
    ```bash
    kubectl --kubeconfig ~/.kube/config config use-context <새 이름 또는 다른 컨텍스트>
    ```
- **그 컨텍스트가 체인의 current-context이기도 한 경우:** dkctl kubeconfig의 current-context가 비어 있거나, `dkctl kubectl config use-context <사용자 컨텍스트>`로 그 컨텍스트를 고른 경우입니다.
  - `rename-context`: 새 이름이 dkctl kubeconfig의 current-context로 기록되어 체인은 계속 동작합니다. 사용자 파일이 옛 이름을 가리키면 체인 밖은 위와 같이 실패합니다.
  - `delete-context`: kubectl이 `warning: this removed your active context`를 출력합니다. upstream kubectl을 파일 하나로 쓸 때와 마찬가지로 다른 컨텍스트를 골라 주지 않습니다. 체인의 current-context가 지운 이름으로 남으므로 체인 **안에서도** `context was not found for specified context: <지운 이름>` 오류가 납니다. 사용자 파일도 그 이름을 가리키면 체인 밖도 실패합니다.
  - `delete-context` 뒤에는 다른 컨텍스트를 고릅니다.
    ```bash
    kubectl --kubeconfig ~/.kube/config config use-context <다른 컨텍스트>   # 사용자 파일(체인 밖)
    dkctl kubectl config use-context <다른 컨텍스트>                       # dkctl 체인(dkctl kubeconfig에 기록)
    ```
  - dkctl kubeconfig의 current-context가 비어 있으면 체인은 사용자 파일의 값을 쓰므로, 첫 줄만으로 둘 다 고쳐집니다. dkctl 컨텍스트로 돌아가려면 `dkctl use <cluster>`를 써도 됩니다.
  - 고치지 않으면 다음 `dkctl config apply`/`sync`가 dkctl kubeconfig의 current-context를 첫 클러스터의 `-ro` 컨텍스트로 바꾸고 그 사실을 stderr에 알립니다.
- `delete-context`는 어느 경우에도 `deleted context <name> from <dkctl kubeconfig>`처럼 dkctl kubeconfig 경로를 출력합니다. 실제로 지워지는 것은 사용자 파일의 항목입니다.
- `dkctl config apply`/`sync`가 보존하는 것:
  - dkctl kubeconfig에 추가된 사용자 항목
  - dkctl 컨텍스트의 namespace 변경
  - 사용자 컨텍스트를 가리키는 current-context
- `dkctl-` 접두사의 cluster/user와 그 user를 쓰는 context는 dkctl이 관리합니다.
  - apply 때 다시 만들어지는 컨텍스트는 `<cluster>-ro`와 `<cluster>-rw`뿐입니다.
  - `dkctl-` user를 쓰는 다른 컨텍스트(예: `kubectl config set-context <cluster>-monitoring --user=dkctl-<cluster>-ro`로 만든 것)는 apply/sync 때 지워지고, stderr에 경고가 나옵니다.
  - namespace만 바꾸려면 새 컨텍스트를 만들지 말고 `kubectl config set-context --current --namespace=<ns>`를 씁니다. 이 값은 apply 뒤에도 보존됩니다.

## 7. 표준 설정 고정과 상태

```bash
dkctl config sync --ref <tag|branch|full-sha>   # 성공하면 config.yaml에 고정
dkctl config sync --repo <url> --ref <sha>      # 다른 저장소와 함께 고정
dkctl config sync --dry-run                     # 검증·변경 요약만
dkctl config sync --unpin                       # 고정 해제(빌드 기본 저장소, stable)
dkctl config status                             # repo, ref, commit, 동기화 시각, 클러스터·관리 파일 수
dkctl config status --check-remote              # remote: 최신 / 뒤처짐 / 원격 확인 불가
dkctl config path                               # dkctl이 쓰는 경로
```

- **ref 규칙:**
  - 커밋은 전체 40자리(또는 64자리) SHA만 받습니다. 짧은 SHA는 거부합니다.
  - `-`로 시작하는 repo/ref는 거부합니다.
  - `--unpin`은 `--repo`, `--ref`와 함께 쓸 수 없습니다.
- **sync 중단:** Ctrl-C로 sync를 멈추면 git을 중단하고 임시(staging) 디렉터리를 지웁니다. 기존 설정은 그대로입니다.
- **오래된 동기화:** 마지막 sync가 7일보다 오래되면 `use`, `clusters`, `tui`가 하루 한 번 안내합니다. 자동 동기화는 하지 않습니다.
- **`[보안 확인 필요]` 블록:** 엔드포인트·CA·계정 ID 변경, 클러스터 추가·삭제(삭제되면 그 클러스터의 dkctl 컨텍스트가 지워짐), 플러그인·핫키의 실행 항목(command, args, pipes 등) 변경, k9s `shellPod` 설정(image, command, args, namespace, hostPathVolume) 변경이 있으면 표시됩니다. 내용을 확인하세요. 자세한 항목은 [standard-repo.md](standard-repo.md)를 봅니다.

`config sync` 종료 코드는 다음과 같습니다. 실패하면 기존 설정은 그대로 유지됩니다.

- sync가 시작된 뒤의 실패(아래 표의 2와 10~14, 저장소·ref 값 오류, 잠금 대기 초과, git 실패 등)는 메시지 다음 줄에 `기존 설정 유지: <이전 commit 앞 12자리>`(이전 sync가 없으면 `기존 설정 없음`)가 붙습니다.
- 명령줄 사용법 오류(알 수 없는 플래그, 받지 않는 인자, `--unpin`과 `--repo`/`--ref`를 함께 쓴 경우)는 sync를 시작하기 전에 끝나므로 이 줄이 붙지 않습니다. 이때도 설정은 바뀌지 않습니다. 명세는 모든 실패에 이 줄을 붙이라고 하므로 명세와 다른 점입니다([architecture.md](architecture.md#10-명세와-다른-점)).

| 코드 | 의미 |
|---|---|
| 0 | 성공 |
| 10 | 네트워크(호스트 해석·연결 실패, 타임아웃). 네트워크/VPN 확인 |
| 11 | 인증 실패. git 자격증명 확인 |
| 12 | ref 없음 |
| 13 | 표준 설정 검증 실패 |
| 14 | 서명 검증 실패 |
| 2 | 표준 설정 저장소가 지정되지 않음(`--repo` 필요) |
| 1 | 그 밖(잠금 대기 초과, git 없음, 인자 오류, 서버 인증서 확인 실패(`http.sslCAInfo` 안내), 저장소 서버 5xx 오류 등) |

## 8. 진단 (`dkctl doctor`)

각 항목을 `[OK  ] <항목>: <내용>` 형식의 OK/INFO/WARN/FAIL 줄로 표시하고, OK가 아니면 다음 줄(`→`)에 해결 방법을 출력합니다. FAIL이 하나라도 있으면 종료 코드 1입니다.

1. dkctl 홈 쓰기 가능 여부
   - 홈을 쓸 수 없으면 FAIL입니다. 이유를 한 가지로 알려 줍니다: 디렉터리가 아닌 파일, 대상이 없는 심볼릭 링크, 상위 경로에 있는 파일, 권한 없음(예: `chmod 000`이나 `500`), 홈을 만들 상위 디렉터리의 권한 없음(그 디렉터리와 `chmod u+rwx` 안내) 등.
   - 이때 홈을 읽는 점검(사용자 설정, 표준 설정, kubeconfig exec 경로, kubectl shim, AWS 프로필, 컨텍스트 이름, current-context, 권한)은 실행하지 않고 `[INFO] <항목>: 홈을 쓸 수 없어 건너뜀`으로 표시합니다. 홈을 고친 뒤 다시 실행하세요.
2. git 존재 여부와 버전. 서명 검증이 켜진 빌드는 2.34 이상이 필요합니다.
3. SSO 프로필이 있을 때 aws CLI 존재 여부
4. 표준 설정 동기화 여부와 경과 일수
5. kubeconfig exec 경로와 현재 실행 파일의 일치 여부
   - dkctl kubeconfig를 해석할 수 없으면 FAIL입니다. 파일을 옮긴(`mv … .broken`) 뒤 `dkctl config apply`로 다시 만듭니다.
6. kubectl shim의 존재와 신선도
7. 카탈로그가 요구하는 AWS 프로필의 존재. 없거나 쓸 수 없는 프로필이 있으면 FAIL
8. 사용자 kubeconfig와 컨텍스트 이름 충돌
   - KUBECONFIG 체인의 사용자 파일을 읽을 수 없으면 `사용자 kubeconfig` FAIL입니다. 이 상태에서는 dkctl kubectl/tui가 모두 실패합니다.
9. Windows 콘솔 호스트(Windows Terminal 권장)
10. 셸의 `K9S_CONFIG_DIR` 안내
11. Windows에서 `HOME`과 `USERPROFILE` 불일치
12. rw current-context 유지 여부. stderr에 `[주의] 쓰기 권한 컨텍스트 유지 중: <context>`를 출력하고, 결과 목록에는 `[WARN] current-context: 쓰기 권한 컨텍스트 유지 중: <context>`로 나옵니다.
13. ro와 rw가 같은 AWS 프로필로 해석되는 클러스터
14. `DKCTL_EXTRA_ENDPOINT_HOSTS` 설정 여부
15. Unix에서 dkctl 홈·캐시 디렉터리의 소유자와 권한
    - 본인 소유가 아니거나 group/other 쓰기 권한이 있으면 FAIL입니다(그동안 토큰 캐시를 쓰지 않습니다).
    - group/other가 읽을 수 있으면(예: 옛 빌드가 만든 0750) WARN과 `chmod 700 …`을 안내합니다.
    - `~/.dkctl/standard/current` 안에 group/other 쓰기 권한이 있는 항목이 있어도 WARN입니다(`chmod -R go-rwx …`).

번호 없이 필요할 때만 나오는 항목도 있습니다.

- `사용자 설정` FAIL: `~/.dkctl/config.yaml`을 읽을 수 없습니다.
- `사용자 설정 profiles` WARN: `config.yaml`의 `profiles`에 카탈로그에 없는 클러스터가 있거나, rw 권한이 없는 클러스터에 rw 프로필을 적었습니다. 이 값들은 쓰이지 않습니다.
- `kubeconfig 잠금` WARN: `~/.dkctl/kubeconfig.lock`이 2분 넘게 남아 있습니다. 중단된 kubectl/dkctl이 남긴 것이면 `use`/`apply`가 잠금을 기다리다 실패합니다. 실행 중인 kubectl/dkctl이 없으면 지웁니다.
- `kuberc 플러그인 정책` WARN: kuberc(`$KUBERC`, 없으면 `~/.kube/kuberc`)의 `credentialPluginPolicy`가 `DenyAll`이거나, `Allowlist`인데 dkctl kubeconfig의 exec 경로가 목록에 없습니다. 이대로면 dkctl 컨텍스트 인증이 실패합니다. 추가할 항목을 함께 안내합니다(10절).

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
| `error: You must be logged in to the server (…)`. 괄호 안은 명령에 따라 `the server has asked for the client to provide credentials`(`get` 등. 앞에 `Couldn't get current server API group list` 로그 줄이 붙음) 또는 `Unauthorized`(`get --raw`, `auth whoami` 등) | 클러스터가 토큰을 거부했습니다(401). IAM 주체가 클러스터 access entry에 없거나 ARN이 다릅니다. `dkctl auth whoami --context <ctx>`로 ARN을 확인하고 [eks-prerequisites.md](eks-prerequisites.md)를 봅니다 |
| `SSO 세션이 만료되었습니다. 'dkctl login <cluster>' 또는 'aws sso login --profile <p>'를 실행하세요.` | `dkctl login <cluster>`(rw는 `--rw`) |
| `MFA 입력이 필요하지만 대화형 터미널이 아닙니다. 먼저 'dkctl login <cluster>'를 실행하세요.` | IDE/k9s 안 등 터미널이 없는 곳입니다. 터미널에서 메시지의 명령을 실행합니다 |
| `MFA 입력이 필요하지만 대화형 터미널이 아닙니다. 터미널(TTY)에서 직접 실행하세요.` | `dkctl login` 자체를 터미널 없이 실행했습니다(스크립트, `</dev/null` 등). 터미널에서 실행합니다. `DKCTL_NONINTERACTIVE=1`이 설정되어 있으면 메시지가 그렇다고 알려 주므로 변수를 해제합니다 |
| `AWS 프로필 '<p>'가 없습니다. 'dkctl auth profiles'로 필요한 프로필을 확인하세요.` 또는 `AWS 프로필 '<p>'의 source_profile …` | `dkctl auth profiles --example`을 보고 `~/.aws/config`에 추가 |
| `AWS 자격증명의 남은 유효시간이 너무 짧습니다(<n>초). 'dkctl login <cluster>'로 다시 로그인하세요.` | SSO·MFA 프로필이면 메시지의 명령으로 다시 로그인. 그 밖의 프로필(정적 키, credential_process 등)은 로그인으로 해결되지 않으며, 다음 줄에 그 안내가 붙습니다. 자격증명 공급원의 만료 시각을 확인합니다 |
| `MFA 코드가 올바르지 않습니다.` / `MFA 코드가 비어 있습니다.` | 다시 실행해 현재 MFA 코드를 입력 |
| `…의 액세스 키가 만료되었거나 무효입니다.` | 메시지에 나온 프로필(또는 source 프로필)의 키를 AWS 자격증명 파일에서 확인 |
| `AWS 프로필 <p>에 자격증명이 없습니다…` | 메시지에 나온 AWS 설정 파일과 `dkctl doctor` 결과를 확인 |
| `STS(<host>)에 연결할 수 없습니다…` | 네트워크/VPN과 `AWS_ENDPOINT_URL_STS` 설정 확인 |
| `다른 dkctl 프로세스의 MFA 입력을 기다리는 중...` | 다른 터미널(또는 IDE)의 MFA 프롬프트에 코드를 입력하면 이어서 진행합니다(최대 130초) |
| `dkctl kubeconfig의 실행 파일이 없습니다…` | dkctl을 옮기거나 다른 경로로 업그레이드해 kubeconfig의 exec 경로가 사라졌습니다. `dkctl config apply` |
| `kubectl shim이 오래되었습니다. 'dkctl shim install'을 실행하세요.` | dkctl을 교체한 뒤 shim을 다시 만들지 않았습니다. `dkctl shim install` |
| kubeconfig exec 경로가 현재 실행 파일과 다르다는 경고 | `dkctl config apply` |
| `표준 설정 파일이 동기화 이후 로컬에서 변경되었습니다…` | `~/.dkctl/standard/current`를 직접 고치지 마세요. `dkctl config sync` |
| `다른 sync가 진행 중입니다…` 또는 `다른 dkctl 작업(sync/apply)이 진행 중입니다…` | 표준 설정 잠금을 30초 기다린 뒤 포기한 경우입니다(기다리는 동안 `…끝나기를 기다리는 중입니다(최대 30초)…`를 출력). 다른 터미널의 sync/apply가 끝난 뒤 다시 실행 |
| `dkctl tui` 화면이 깨짐(Windows) | Windows Terminal 사용. Windows 10 conhost는 알려진 이슈 |
| k9s 안에서 컨텍스트를 바꾼 뒤 연결 실패(`no connection` 등) | 인증 실패 이유는 `~/.dkctl/logs/k9s/exec-credential.log`에 있습니다. 대개 로그인이 필요합니다. k9s를 나와 `dkctl login <cluster>`(rw는 `--rw`) |
| k9s가 `Context: n/a`로 컨텍스트 목록을 띄움, 또는 k9s가 오류로 종료 | `~/.dkctl/logs/k9s/k9s.log`에서 이유를 봅니다. 인증 거부(`the server has asked for the client to provide credentials`)면 `dkctl auth whoami --context <ctx>`로 ARN을 확인하고 [eks-prerequisites.md](eks-prerequisites.md)를 봅니다. 연결 실패면 네트워크/VPN 확인 |
| `~/.dkctl/overrides/k9s`를 고쳤는데 `dkctl tui`에 반영되지 않음 | `dkctl config apply` |
| `--dkctl-k9s-dir`로 쓰는 k9s 설정이 오래됨 | `dkctl config apply --k9s-dir <dir>` |
| `plugin path "…/dkctl" is not permitted by the credential plugin allowlist` | kuberc의 `credentialPluginPolicy: Allowlist`에는 `dkctl`이 아니라 `~/.dkctl/kubeconfig`에 적힌 exec 절대 경로(`users[].user.exec.command`, 심볼릭 링크를 따라간 실제 경로)를 넣습니다. 같은 바이너리를 가리키는 심볼릭 링크 경로(예: Homebrew 링크)는 일치로 보지 않습니다. dkctl을 옮기거나 업그레이드해 `dkctl config apply`로 경로가 바뀌면 allowlist도 고칩니다. `dkctl doctor`의 `kuberc 플러그인 정책` 항목이 넣을 값을 알려 줍니다 |
| `context was not found for specified context: <name>` | current-context가 가리키던 컨텍스트를 `rename-context`/`delete-context`한 경우입니다(6절). 체인 밖 kubectl에서만 나면(보통 상태) 사용자 파일을 고칩니다: `kubectl --kubeconfig ~/.kube/config config use-context <ctx>`. 체인의 current-context였던 컨텍스트를 지워 `dkctl kubectl`에서도 나면 `dkctl kubectl config use-context <ctx>` 또는 `dkctl use <cluster>`로 다른 컨텍스트를 고릅니다 |
| 캐시 경고(디렉터리 권한) | `chmod 700 ~/.dkctl ~/.dkctl/cache`. 공유 경로라면 `--home`/`DKCTL_HOME`을 본인 소유 경로로 |

`dkctl eks token`(kubeconfig exec 플러그인)의 안내에 나오는 `dkctl login <cluster>`는, 동기화된 카탈로그에서 EKS 이름·리전이 같고 ro 또는 rw 프로필이 exec 인자의 `--profile`과 같은 클러스터를 찾으면 실제 이름(rw 프로필이면 `--rw`까지)으로 채워집니다. 메시지에 `<cluster>`가 글자 그대로 나오면 그런 클러스터를 찾지 못한 것입니다. kubeconfig가 오래되었다는 뜻이 아니므로 `dkctl config apply`만으로는 대개 고쳐지지 않습니다.

- 표준 설정을 동기화하지 않았으면(`dkctl clusters`가 sync를 안내) `dkctl config sync`를 먼저 실행합니다.
- 그 밖에는 `dkctl clusters`에서 EKS 클러스터에 해당하는 이름과 RO-/RW-PROFILE을 확인하고 `dkctl login <그 이름>`(rw 프로필이면 `--rw`)을 직접 실행합니다.
- dkctl이 만들지 않은 kubeconfig(직접 작성했거나 다른 도구가 만든 것)가 `dkctl eks token`을 부르는 경우, 또는 `~/.dkctl/config.yaml`의 `profiles`를 바꾸고 `dkctl config apply`를 하지 않아 kubeconfig의 `--profile`이 카탈로그와 다른 경우에도 이렇게 나옵니다. 뒤의 경우는 `dkctl config apply` 뒤 다시 실행하면 이름이 채워집니다.

자세한 로그는 `--log-level debug`로 봅니다(토큰·키 같은 비밀은 어떤 레벨에서도 출력하지 않습니다).

- debug 로그에는 `config sync`/`apply`의 git 명령(URL은 redact), 잠금 대기, 쓴 파일과 인증(토큰 캐시, 자격증명) 과정이 나옵니다.
- `dkctl --log-level debug kubectl ...`이면 kubectl이 실행하는 exec 플러그인(`dkctl eks token`)에도 `DKCTL_LOG_LEVEL`로 레벨이 전달됩니다.
- IDE나 별도 kubectl처럼 dkctl 밖에서 exec 플러그인을 부르는 경우에는 `DKCTL_LOG_LEVEL=debug`를 직접 설정합니다. `--log-level`을 주면 그 값이 우선합니다.
- `DKCTL_LOG_LEVEL`에 `error|warn|info|debug`가 아닌 값이 있으면 dkctl 명령은 `경고: DKCTL_LOG_LEVEL 값을 무시하고 기본 로그 레벨(warn)을 씁니다: 알 수 없는 로그 레벨 "<값>" (error|warn|info|debug)` 한 줄을 출력하고 기본 레벨로 계속 실행합니다. 명령이 실패하거나 종료 코드가 바뀌지는 않습니다. 이 경고가 보이면 변수를 고치거나 지웁니다.
  - 경고는 프로세스마다 한 번입니다. 경고한 dkctl은 이 변수를 지운 뒤 자식 프로세스를 실행하므로, `dkctl tui`(k9s가 실행하는 exec 플러그인 포함)와 `dkctl --home <dir> kubectl …`처럼 전역 플래그를 앞에 붙인 kubectl은 처음에 한 번만 경고합니다.
  - 전역 플래그 없이 실행한 `dkctl kubectl …`과 shim(`kubectl …`)은 이 변수를 읽지도 지우지도 않습니다. 그래서 그 kubectl이 실행하는 exec 플러그인 `dkctl eks token`이 실행될 때마다(보통 kubectl 명령마다, 인증 재시도가 있으면 그만큼 더) 경고합니다. dkctl 밖의 kubectl, IDE, 단독 k9s가 dkctl 컨텍스트를 쓸 때도 같습니다. 인증은 그대로 됩니다.
  - `--log-level`을 주면 이 변수는 읽지 않고 경고도 없습니다. `dkctl tui`도 같습니다(`dkctl --log-level warn tui`, `dkctl tui --log-level warn` 모두). `dkctl --log-level <level> kubectl …`이면 그 값이 `DKCTL_LOG_LEVEL`을 덮어써 exec 플러그인에도 전달되므로, 이 경우에는 exec 플러그인도 경고하지 않습니다.
  - kubectl에서는 `--log-level`을 `kubectl` 앞에 둡니다(`dkctl --log-level warn kubectl get ns`). `kubectl` 뒤의 인자는 모두 kubectl에 그대로 넘어가므로 `dkctl kubectl --log-level warn …`은 kubectl의 `error: unknown flag: --log-level`로 끝납니다. `dkctl tui`는 앞뒤 어느 쪽에 두어도 됩니다.

**메시지 언어.** dkctl 자체 명령의 도움말과 오류 메시지는 한국어입니다.

- 오류는 stderr에 `오류: …`로 나옵니다. 없는 명령, 잘못된 플래그 값, 받지 않는 인자 같은 사용법 오류이면 `'<명령> --help'`를 함께 안내하고 종료 코드 1로 끝납니다.
- `dkctl kubectl …`(내장 kubectl)의 도움말·오류와 k9s 자체의 화면·도움말·오류는 upstream 그대로 영어입니다. `dkctl tui`가 k9s를 띄우기 전에 출력하는 안내와 오류는 한국어입니다.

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
