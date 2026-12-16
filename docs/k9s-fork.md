# k9s 포크 운영

`dkctl tui`는 [derailed/k9s](https://github.com/derailed/k9s)의 공개 포크
[`ideyedi/dkctl-k9s`](https://github.com/ideyedi/dkctl-k9s)를 그대로 임베드합니다.
패치 목록과 패치마다 리베이스할 때 확인할 지점은 포크 루트의
[PATCHES.md](https://github.com/ideyedi/dkctl-k9s/blob/dkctl/v0.60.0/PATCHES.md)에 있습니다.

## 구조

- 포크의 `go.mod`는 `module github.com/derailed/k9s`를 그대로 둡니다.
- dkctl `go.mod`:

  ```
  require github.com/derailed/k9s v0.60.0
  replace github.com/derailed/k9s => github.com/ideyedi/dkctl-k9s v0.60.0-dkctl.2
  ```

  replace 대상 모듈의 go.mod가 원래 경로(`github.com/derailed/k9s`)를 선언해도 Go는 이를 허용합니다.
  공개 프록시(proxy.golang.org)는 경로 불일치로 이 모듈을 거부할 수 있으므로 `GOPRIVATE=github.com/ideyedi/*`로
  git 직접 조회를 강제합니다. 포크는 공개 저장소라 토큰이 필요 없습니다.
- Go의 `internal/` 규칙은 replace로 우회되지 않습니다. dkctl이 쓰는 기능은 모두 공개 패키지
  `github.com/derailed/k9s/cmd`에 있습니다: `ExecuteArgs`, `ValidateConfig`(P1), `SetupLogging`(P2), `SetKubectl`(P3).
- P5~P9는 화면 표기 패치입니다(버전 헤더, 노드 requests·limits 비율, 종료 컨테이너·노드 상태, 메뉴 힌트, 플래시 이모지).
  바뀐 표기와 k9s 용어의 뜻은 [k9s-terms.md](k9s-terms.md)에 있습니다.
- `go install github.com/ideyedi/dkctl/cmd/dkctl@...`은 동작하지 않습니다(replace는 메인 모듈에서만 적용).
  소스 빌드(`make build`)나 snapshot 산출물을 씁니다.

## 브랜치와 태그

| 항목 | 값 |
|---|---|
| 기준 | upstream 태그 `v0.60.0` (커밋 `04f008ac9822ce10cac1483a45e372ae75a6208d`. 태그 객체는 `8ba95809922e8a15e0c85dd6137d7f8b2a7d175c`) |
| 브랜치 | `dkctl/v0.60.0` (패치 하나가 커밋 하나) |
| 태그 | `v0.60.0-dkctl.N` (패치를 고칠 때마다 N 증가) |
| 기본 브랜치 | `master`는 upstream과 같게 두고 건드리지 않습니다 |

`hack/versions.env`의 `K9S_FORK_VERSION`, `K9S_FORK_COMMIT`을 태그와 함께 갱신합니다.

## 로컬 준비

```bash
git clone https://github.com/ideyedi/dkctl-k9s.git ../dkctl-k9s
cd ../dkctl-k9s
git remote add upstream https://github.com/derailed/k9s.git
git fetch upstream --tags
git rev-parse 'v0.60.0^{commit}'   # 04f008ac9822ce10cac1483a45e372ae75a6208d
# 'git rev-parse v0.60.0'(^{commit} 없이)은 주석 달린 태그의 객체 SHA 8ba95809…를 냅니다.
# 명세 4.2가 커밋으로 적은 값은 이 태그 객체입니다(architecture.md 10절).
```

포크 패치를 개발하는 동안에는 dkctl `go.mod`에 임시로 `replace github.com/derailed/k9s => ../dkctl-k9s`를 써도 됩니다.
커밋 전에는 태그 버전 replace로 되돌립니다(CI가 로컬 경로 replace를 거부합니다).

## 패치 수정 절차

1. `dkctl/vX.Y.Z` 브랜치에서 해당 패치를 고칩니다. 이미 푸시한 태그가 가리키는 커밋은 재작성하지 말고, 수정 커밋을 추가합니다.
2. `go build ./... && go test ./cmd/... ./internal/view/... ./internal/config/... ./internal/ui/... ./internal/render/... ./internal/model/... ./internal/dao/...`
3. `git tag -a vX.Y.Z-dkctl.N+1` 후 브랜치와 태그를 푸시합니다.
4. dkctl: `go mod edit -replace=github.com/derailed/k9s=github.com/ideyedi/dkctl-k9s@vX.Y.Z-dkctl.N+1`,
   `go mod tidy`, `hack/versions.env` 갱신.

## upstream 새 버전으로 올리기

기존 브랜치를 재작성하지 않도록 새 브랜치를 먼저 만듭니다.

```bash
git fetch upstream --tags
git switch -c dkctl/vX.Y.Z dkctl/v0.60.0
git rebase --onto vX.Y.Z v0.60.0
# 대안: git switch -c dkctl/vX.Y.Z vX.Y.Z && git cherry-pick v0.60.0..dkctl/v0.60.0
go build ./... && go test ./cmd/... ./internal/view/... ./internal/config/... ./internal/ui/... ./internal/render/... ./internal/model/... ./internal/dao/...
git tag -a vX.Y.Z-dkctl.1 -m "k9s vX.Y.Z + dkctl patches"
```

- `dkctl/v0.60.0` 브랜치와 기존 태그는 그대로 남깁니다.
- kubectl(k8s.io staging 모듈)도 새 k9s와 같은 k8s minor로 함께 올립니다. `hack/check-k8s-versions.sh`가 11개 모듈의 버전 일치를 검사합니다.
- PATCHES.md의 "Rebase notes"를 하나씩 확인합니다. 특히 `grep -rn 'runK(\|runKu(\|LookPath(' internal/ cmd/`로
  새 kubectl 호출부가 생기지 않았는지, 새 `init()`이 파일시스템을 건드리지 않는지, 새 외부 네트워크 호출이 없는지 봅니다.

## 포크 CI

`.github/workflows/dkctl.yml`이 `dkctl/**` 브랜치와 `v*-dkctl.*` 태그에서 `go build ./...`와
`go test ./cmd/... ./internal/view/... ./internal/config/... ./internal/ui/... ./internal/render/... ./internal/model/... ./internal/dao/...`를 실행합니다(ubuntu/macos). windows는 `go build ./...`만 합니다. upstream 시험이 경로 구분자를 `/`로 가정해 windows에서 실패하기 때문이고, windows 동작은 dkctl CI가 확인합니다.

## 후속 패치 후보 (승인 필요)

5.3에 따라 새 패치는 승인을 받은 뒤에만 넣습니다(P5~P9는 승인을 받아 넣었습니다). 아래는 dkctl 쪽 보완만으로는 완전히 해결되지 않아
포크 패치가 필요한 항목입니다. 지금은 dkctl이 k9s를 띄우기 전에 할 수 있는 검사로 대부분을 막고 있습니다.

| 후보 | 내용 | 지금 dkctl이 하는 일 |
|---|---|---|
| `ExecuteArgs`에서 `SilenceUsage`/`SilenceErrors` | k9s 실행 중 오류(연결·인증 실패 등)에도 cobra가 `Error: exit status 1`과 k9s 사용법 전체를 출력합니다. 런타임 오류에는 사용법을 숨기고 오류만 반환하게 합니다. | TTY가 없을 때, `TERM`이 비었거나 `dumb`일 때(Unix), `--context`가 kubeconfig에 없을 때, dkctl 컨텍스트의 API 서버가 인증을 거부할 때(401/403)는 k9s를 띄우기 전에 한국어 한 줄로 끝냅니다. k9s가 오류로 끝나면 k9s가 돌려준 오류와 로그 경로(`~/.dkctl/logs/k9s/k9s.log`, `exec-credential.log`)를 한 줄로 덧붙입니다. |
| 명령 경로 | `ExecuteArgs("dkctl tui", ...)`는 `rootCmd.Use`만 바꾸므로 도움말이 `dkctl [command]`, `help for dkctl`, `unknown command "x" for "dkctl"`로 나옵니다. 여러 단어인 use는 마지막 단어를 `Use`로 하고 임시 부모 명령(`dkctl`) 아래에서 실행해 `dkctl tui [command]`로 보이게 합니다. | `--help`/`-h`/`help`이면 k9s 도움말 앞에 dkctl 전용 플래그(`--dkctl-k9s-dir`)와 `dkctl help tui` 안내, 명령 경로를 읽는 법을 출력합니다. |
| k9s `completion` 숨김 | `dkctl tui completion zsh`가 `dkctl` 이름의 두 번째 완성 스크립트를 만들어 `dkctl completion`을 가립니다. `CompletionOptions.DisableDefaultCmd`로 숨깁니다. | 스펙 5.1·6.3대로 `dkctl tui completion ...`도 k9s로 그대로 넘깁니다(사전 토큰 발급만 건너뜁니다). 셸 자동 완성은 `dkctl completion <shell>`을 쓰고 `dkctl tui completion`의 출력은 쓰지 마세요. `dkctl tui` 인자 자동 완성 후보에도 넣지 않습니다. |
| SIGHUP 처리 (미해결) | `internal/view/app.go`의 `initSignals`가 SIGHUP에 `os.Exit(0)`을 불러 터미널을 raw 모드·대체 화면에 남깁니다. `app.Stop()`(tview `Fini`)으로 바꾸고, 임베드하는 프로그램이 신호 때 화면을 정리하도록 공개 함수(예: `Stop()`)를 둡니다. 이 패치 없이는 고칠 수 없습니다. Go에는 `os.Exit` 전에 실행되는 훅이 없고, `signal.Reset`/`signal.Ignore`는 dkctl의 핸들러까지 함께 끄기 때문입니다. | SIGTERM과 외부 SIGINT에는 dkctl이 termios를 되돌리고 대체 화면·커서·마우스 모드를 해제한 뒤 128+신호 번호로 끝냅니다(Unix). SIGHUP에도 같은 핸들러가 돌지만 k9s의 `os.Exit(0)`이 거의 항상 먼저 끝나므로, 종료 코드 0으로 끝나고 대체 화면과 숨긴 커서가 남을 수 있습니다(termios는 되돌려지기도 합니다). 이때는 `reset`을 실행하세요. 실제로 터미널이 끊겨 SIGHUP을 받는 경우에는 정리할 화면이 없으므로 영향이 작습니다. SIGINT는 k9s가 raw 모드(ISIG 꺼짐)로 화면을 잡고 있을 때만 외부 신호로 보고 처리합니다. k9s가 전경에서 실행한 명령(셸, `less`, `watch`, 플러그인)이 터미널을 쓰는 동안(ISIG 켜짐) 누른 Ctrl-C는 그 명령과 k9s에 맡기고 dkctl은 끝나지 않습니다. |
| exec 플러그인 오류 표시 | k9s 안에서 컨텍스트를 바꿀 때 `dkctl eks token`이 실패하면 k9s는 `no connection to cached dial`만 보여 줍니다. exec credential 오류를 flash 메시지에 보여 주면 원인을 바로 알 수 있습니다. | `DKCTL_EXEC_LOG=~/.dkctl/logs/k9s/exec-credential.log`를 설정합니다. `dkctl eks token`은 k9s 화면이 터미널을 잡고 있는 동안에는 오류를 이 파일에만 쓰고, k9s가 터미널을 내준 동안(edit, 셸, 셸 플러그인)에는 stderr와 이 파일 둘 다에 씁니다([architecture.md](architecture.md) 1.2절 6단계). |
| 디버그 로그의 `--token` 값 가리기 | `dkctl tui --token <값>`처럼 토큰을 k9s 플래그로 넘기면, 포크는 파드 셸·attach용 kubectl 인자에 `--token <값>`을 붙이고(`internal/view/pod.go`) 디버그 레벨에서 그 인자 전체를 기록합니다(`internal/view/exec.go`의 `Executing command`, `Running command with args`). `-l debug`로 실행한 뒤 파드 셸을 열면 베어러 토큰이 `~/.dkctl/logs/k9s/k9s.log`에 남습니다. 로그에 쓰기 전에 `--token`/`--token=` 값을 `***`로 바꾸는 패치를 제안합니다(kubectl에는 원래 값을 넘깁니다). | dkctl 자신의 디버그 로그(`starting k9s`)는 `--token`/`--password` 값을 `***`로 가립니다. k9s 로그는 고칠 수 없으므로 `--token` 대신 dkctl 컨텍스트(exec 플러그인)를 쓰고, `--token`을 써야 하면 k9s 로그 레벨을 debug로 올리지 마세요. |
| 정상 종료 때 제어를 돌려주기 | `:q`, Ctrl-C 같은 정상 종료는 `App.BailOut`(`internal/ui/app.go`)의 `os.Exit`로 끝나므로 `ExecuteArgs`가 돌아오지 않고, 임베드하는 프로그램이 종료 뒤 정리를 할 수 없습니다. `os.Exit` 대신 앱을 멈추고 `ExecuteArgs`가 종료 코드를 반환하게 합니다. | client-go가 0660으로 만드는 `~/.dkctl/cache/kube` 파일을 dkctl이 k9s를 띄우기 전(이전 실행이 남긴 파일)과 실행 중(k9s 시작 약 2.5초 뒤, 그다음 15초마다) 0600/0700으로 줄입니다. 마지막 주기 뒤에 생긴 파일은 다음 `dkctl tui`나 `dkctl kubectl` 실행 때 줄어듭니다. |
| `info`/`version` 색 | stdout이 터미널이 아니어도 ANSI 색 코드를 출력합니다. 터미널이 아니거나 `NO_COLOR`가 있으면 색을 끕니다. | 없음 |

검토했지만 쓰지 않은 우회: k9s가 실행되는 동안 `os.Stderr`를 버퍼로 바꿔 cobra의 사용법 출력을 버리는 방법은 쓰지 않습니다.
k9s는 셸, edit, 플러그인 같은 전경 명령에 `os.Stderr`를 그대로 넘기므로(`internal/view/exec.go`) 셸 프롬프트와 오류가 사라집니다.
