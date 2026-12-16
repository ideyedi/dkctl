# 표준 설정 저장소 작성 가이드

`dkctl config sync`는 Git 저장소 하나(기본값 `https://github.com/ideyedi/dkctl-config.git`, ref `stable`)를 받아
`~/.dkctl/standard/current/`에 두고, 그 내용으로 dkctl 전용 kubeconfig와 k9s 설정 디렉터리를 만듭니다.
이 문서는 그 저장소를 관리하는 사람을 위한 안내입니다.

## 레이아웃

```
<표준 설정 저장소>/
├── dkctl.yaml                  # 메타데이터 (필수)
├── clusters.yaml               # 클러스터 카탈로그 (필수)
├── aws/
│   └── config.example          # 사용자 안내용 ~/.aws/config 예시 (dkctl은 적용하지 않음)
└── k9s/
    ├── config.yaml             # k9s 메인 설정
    ├── hotkeys.yaml            # 최상위 키 hotKeys:
    ├── aliases.yaml            # 최상위 키 aliases:
    ├── views.yaml
    ├── skins/<name>.yaml
    ├── plugins/<group>.yaml    # 파일마다 최상위 키 plugins:. 하나의 plugins.yaml로 병합됩니다
    └── clusters/<cluster>/     # 클러스터별 추가분. ro/rw 두 컨텍스트에 모두 적용됩니다
        ├── hotkeys.yaml
        ├── aliases.yaml
        └── plugins.yaml
```

저장소 안의 모든 항목은 일반 파일이나 디렉터리여야 합니다. 다음이 있으면 sync(`--dry-run` 포함)가 검증 오류(종료 코드 13)로 실패합니다.

- 심볼릭 링크, 소켓 같은 특수 파일, `..`를 포함하는 경로
- 대소문자만 다른 경로(예: `k9s/plugins/Dup.yaml`과 `k9s/plugins/dup.yaml`). macOS·Windows에서는 하나만 남아 OS마다 결과가 달라집니다.
- `k9s/skins/`, `k9s/plugins/`, `k9s/clusters/<클러스터>/` 아래의 하위 디렉터리, 역슬래시(`\`)가 들어간 `k9s/` 경로
- 1MiB보다 큰 `dkctl.yaml`, `clusters.yaml`, `k9s/` YAML 파일
- 위 레이아웃의 이름과 대소문자만 다른 경로. 오류 메시지에 정확한 이름이 나옵니다.
  - `K9s/`, `k9s/Config.yaml`, `k9s/Plugins/`, `k9s/Skins/`, `k9s/clusters/Alpha/`, `k9s/clusters/alpha/Hotkeys.yaml` 등:
    macOS·Windows에서는 apply가 이런 파일도 읽지만 Linux에서는 무시하므로, OS와 관계없이 허용하지 않습니다.
  - `AWS/config.example`, `aws/Config.example` 등: macOS·Windows에서만 `dkctl auth profiles --example`이 출력하므로
    허용하지 않습니다.
  - 최상위 `Dkctl.yaml`, `Clusters.yaml` 등: dkctl은 정확한 이름(`dkctl.yaml`, `clusters.yaml`)만 읽으므로 어떤 OS에서도
    적용되지 않습니다. 정확한 이름으로 바꿉니다.

`k9s/` 아래의 그 밖의 YAML 파일(위 레이아웃에 없는 이름, 예: `k9s/extra.yaml`, `k9s/config.yml`)은 적용되지 않으며 sync가 경고합니다.

## `dkctl.yaml`

```yaml
apiVersion: dkctl/v1
kind: Standard
schemaVersion: 1
minDkctlVersion: 0.1.0
k9s:
  defaultSkin: dkctl-default    # k9s/config.yaml에 k9s.ui.skin이 없을 때 넣을 스킨
  rwSkin: dkctl-rw              # rw 컨텍스트 전용 스킨
```

- `schemaVersion`은 `1`이어야 합니다.
- `defaultSkin`과 `rwSkin`은 지정했다면 `k9s/skins/<name>.yaml`이 있어야 합니다.

### `minDkctlVersion`

- 비교는 semver 코어(`MAJOR.MINOR.PATCH`)로만 합니다. `-snapshot`, `-rc.1` 같은 접미사는 무시합니다.
- 로컬 개발 빌드(`dev`)와 태그 없이 만든 snapshot(`0.0.0-snapshot`)은 검사를 건너뛰고 경고만 출력합니다.
- 새 k9s 설정 키를 쓰는 표준 설정을 배포할 때는, 그 키를 아는 k9s 포크를 포함한 dkctl 버전으로 `minDkctlVersion`을 올려 구버전 dkctl에 배포되지 않게 합니다.
  k9s 버전 호환 필드는 따로 없습니다.

## `clusters.yaml`

```yaml
apiVersion: dkctl/v1
kind: ClusterCatalog
clusters:
  - name: <cluster-name>              # ^[a-z0-9][a-z0-9-]{0,40}$, -ro/-rw로 끝나면 안 됨
    description: "<설명>"
    eksName: <eks-cluster-name>       # 실제 EKS 클러스터 이름
    region: <aws-region>
    accountId: "<12자리 계정 ID>"      # 따옴표로 감싼 문자열(따옴표가 없으면 숫자로 해석되어 앞자리 0이 사라집니다)
    endpoint: https://<id>.<suffix>.<region>.eks.amazonaws.com
    certificateAuthorityData: <base64 PEM>
    defaultNamespace: default
    labels:
      env: <env>
    access:
      ro:
        awsProfile: <ro-profile-name>
      rw:                             # 생략하면 rw 컨텍스트를 만들지 않습니다
        awsProfile: <rw-profile-name>
```

검증 규칙:

- 모르는 필드가 있으면 오류입니다(strict 파싱).
- `name`은 중복될 수 없습니다.
- `endpoint` 호스트는 dkctl 바이너리에 고정된 허용 목록에 맞아야 합니다: `*.eks.amazonaws.com`, `*.eks.amazonaws.com.cn` (포트 없음 또는 443).
  표준 저장소 내용으로 이 목록을 넓힐 수 없습니다.
- `certificateAuthorityData`는 base64로 디코드되는 PEM 인증서여야 합니다.
- `access.ro.awsProfile`은 필수입니다. ro와 rw의 프로필이 같으면 오류입니다.

엔드포인트와 CA는 `aws eks describe-cluster --name <eksName> --query 'cluster.[endpoint,certificateAuthority.data]'`로 얻습니다.
dkctl은 kubeconfig를 만들 때 AWS API를 부르지 않습니다.

생성되는 컨텍스트 이름은 `<name>-ro`, `<name>-rw`입니다. kubeconfig의 cluster와 user 이름에는 `dkctl-` 접두사가 붙습니다.
클러스터 측 권한 설정은 [eks-prerequisites.md](eks-prerequisites.md)를 봅니다.

## `aws/config.example`

`dkctl auth profiles --example`이 이 파일을 그대로 출력합니다. dkctl은 `~/.aws/config`에 쓰지 않으므로
사용자가 이 예시를 보고 직접 프로필을 추가합니다. 실제 계정 ID나 키를 넣지 말고, 이름 규칙과 형식만 보여 줍니다.

## k9s 설정

### 병합 규칙

- 전역 파일(`config.yaml`, `hotkeys.yaml`, `aliases.yaml`, `views.yaml`)은 사용자의 `~/.dkctl/overrides/k9s/`의 같은 이름 파일과 병합됩니다.
  맵은 키 단위로 깊게 병합되고 사용자 값이 이깁니다. 리스트는 통째로 대체됩니다.
- `plugins/*.yaml`은 파일 이름 사전순으로 하나의 `plugins:` 맵으로 합쳐집니다. **플러그인 이름이 파일 사이에 중복되면 검증 오류**입니다.
- `skins/`의 스킨은 복사되고, 사용자 오버라이드의 같은 이름 스킨이 이깁니다.
- 다음 키는 dkctl이 항상 덮어씁니다. 표준 저장소나 오버라이드로 바꿀 수 없습니다.
  - `k9s.skipLatestRevCheck: true` (GitHub 릴리스 확인 끄기)
  - `k9s.imageScans.enable: false` (이미지 취약점 스캔과 DB 다운로드 끄기)
- `k9s/clusters/<cluster>/`의 파일은 그 클러스터의 ro와 rw 컨텍스트 디렉터리에 들어갑니다.
- `rwSkin`은 rw 컨텍스트의 컨텍스트별 `config.yaml`에 `k9s.skin` 키 하나로만 들어갑니다. k9s가 그 파일에 기록하는 나머지 값(활성 namespace 등)은 보존됩니다.

### 화면 설정(`views.yaml`, 스킨)

dkctl 저장소의 `test/testdata/standard-repo/k9s/`가 예시입니다.

- `views.yaml`의 `columns`에 적은 컬럼이 그 순서로 앞에 오고, 적지 않은 컬럼은 뒤에 남습니다.
  `이름|H`는 숨기고, `이름|S`는 wide(Ctrl-W)에서만 보이던 컬럼을 기본으로 보여 줍니다.
- `이름:JSONPath`는 새 컬럼입니다. 헤더 이름을 kubectl 표기로 바꿀 때는 새 컬럼을 만들고 원래 컬럼을 `|H`로 숨깁니다
  (예: `QOS CLASS:.status.qosClass`와 `QOS|H`). 이름에는 영문·숫자·공백·`%`·`/`·`-`만 씁니다. `PORT(S)`처럼 괄호를 쓰면 빈 컬럼이 됩니다.
- `|`가 두 번 넘게 들어가면 jq 식으로 처리합니다. jq 식은 `.`으로 시작해야 합니다(예: `.status | ...`).
- `sortColumn: AGE:asc`는 최근에 만든 것이 위로 옵니다. 오래된 것이 위로 오게 하려면 `AGE:desc`로 바꿉니다.
- 스킨의 `views.table.bgColor`를 `default`로 두면 표가 터미널 배경을 씁니다. `frame.status.newColor` 등 행 색은
  `default` 대신 실제 색 이름을 씁니다. k9s가 커서 행의 배경을 행 색으로 칠하므로 `default`면 커서 행 글자가 보이지 않습니다.

### 플러그인 작성 규칙

- kubectl을 부르는 플러그인은 `command: kubectl`로 씁니다. dkctl이 이것을 내장 kubectl(`dkctl kubectl`)로 바꿔 실행합니다.
- 셸을 거치는 플러그인은 `command: bash`(또는 `sh`)로 쓰고 그 안에서 `kubectl`을 호출합니다. 이 경우 `~/.dkctl/bin/kubectl` shim이 처리합니다.
- 표준 저장소는 모든 OS가 공유합니다. 특정 OS에서만 동작하는 플러그인은 dkctl 전용 키로 제한합니다.

  ```yaml
  plugins:
    tail-logs:
      shortCut: Shift-L
      scopes: [pods]
      command: bash
      args: [-c, "kubectl logs -f $NAME -n $NAMESPACE --context $CONTEXT | less"]
      x-dkctl-os: [linux, darwin]
  ```

  - 값은 `linux`, `darwin`, `windows`의 부분집합이어야 합니다. 그 밖의 값이 있으면 검증 오류입니다.
  - 키가 없으면 모든 OS에 배포됩니다. `command`가 `kubectl`이 아닌데 `x-dkctl-os`가 없으면 sync가 경고합니다(실패는 아님).
  - k9s에 넘기기 전에 `x-dkctl-os` 키는 지워집니다.
- 플러그인과 핫키의 `shortCut`은 k9s 기본 단축키와 겹치지 않게 고릅니다. sync는 아래 키와 겹치면 경고합니다(실패는 아님).
  - 모든 목록 화면의 키: `Shift-A`, `Shift-N`, `Shift-O`, `Shift-S`(정렬), `Ctrl-D`, `Ctrl-R`, `Ctrl-S`, `Ctrl-W`, `Ctrl-Z`,
    `Ctrl-Space`, `Ctrl-\`, `Esc`, `Enter`, `/`, `space`, `c`, `d`, `e`, `q`, `y`. 플러그인과 핫키 모두 이 키와 겹치면
    `override: true`가 없을 때 k9s가 불러오지 않습니다(`ui.logoless: true`이면 화면에 오류도 보이지 않습니다).
  - 전역 키: `Ctrl-A`, `Ctrl-C`, `Ctrl-E`, `Ctrl-G`, `Ctrl-P`(k9s 설정 저장), `?`. k9s가 목록 화면보다 먼저 처리하므로
    `override: true`를 지정해도 플러그인이나 핫키가 실행되지 않습니다. 다른 키를 고릅니다.
  - k9s가 모르는 한 글자 키 이름: 한 글자 키는 `a`-`z`, `0`-`9`, `?`, `/`만 쓸 수 있습니다. `[`, `]`, `-`, `:`, 대문자(`X` 대신
    `Shift-X`) 같은 키를 쓰면 k9s가 그 플러그인이나 핫키를 불러오지 않습니다.
  - 화면별 단축키(예: pods의 `Shift-R`)는 검사하지 않으므로 k9s의 `?` 도움말로 확인합니다.
- 플러그인에는 `shortCut`, `description`, `scopes`, `command`가 모두 있어야 합니다. 빠지면 `plugins.<이름>.<항목>: 필수 항목이 없습니다`로 검증 오류입니다.
- 모든 k9s 파일은 OS 필터와 `x-dkctl-os` 제거 후 k9s 자체 JSON 스키마로도 검증됩니다.

## ref와 버전 고정

- 기본 ref는 `stable` 브랜치입니다. 사용자는 `dkctl config sync --ref <브랜치|태그|전체 SHA>`로 고정할 수 있습니다.
- SHA는 전체 40자리(SHA-1) 또는 64자리(SHA-256 저장소)의 소문자 16진수만 받습니다. 7~39자리 16진수는 짧은 SHA로 보고 거부하고,
  대문자가 섞인 전체 SHA는 소문자로 지정하라고 안내합니다. 따라서 **16진수 7~39자로만 된 이름의 브랜치·태그는 지원하지 않습니다.**
- 주석 달린 태그의 객체 SHA(`git rev-parse <태그>`의 출력)는 커밋이 아니므로 ref 없음(종료 코드 12)으로 실패합니다.
  태그 이름이나 커밋 SHA(`git rev-parse <태그>^{commit}`)를 지정합니다.
- `-`로 시작하는 repo나 ref는 거부합니다.
- repo로 받는 형식은 `https://`, `ssh://`, `file://`, scp 형식(`user@host:path`), 로컬 경로입니다. `http://`, `git://` 같은 그 밖의 스킴은 git을 실행하기 전에 거부합니다.
- 오프라인 사용자는 저장소 사본(로컬 경로 또는 `file://` URL)으로 `dkctl config sync --repo <경로>`를 실행할 수 있습니다. `~/`는 사용자 홈으로 바뀌고,
  로컬 경로는 절대 경로로 `config.yaml`에 저장됩니다. 서명 검증은 똑같이 적용됩니다.
  사본은 `git clone`으로 만든 저장소(작업 트리, bare 저장소 또는 git bundle 파일)여야 합니다. "Download ZIP"으로 받은 압축 파일을 푼
  디렉터리에는 커밋과 서명 정보가 없어 `git 저장소가 아닙니다: <경로>` 오류로 거부합니다.
- `config.yaml`에 고정된 repo나 ref로 실패하면 오류 메시지가 그 사실과 `--ref`/`--repo` 지정이나 `dkctl config sync --unpin` 해제를 안내합니다.

## 커밋 서명

dkctl 빌드에 내장된 `internal/standard/trust/allowed_signers`가 비어 있지 않으면, sync는 받은 커밋(HEAD)의 SSH 서명을 검증합니다.

```bash
git config gpg.format ssh
git config user.signingkey ~/.ssh/<서명용 키>.pub
git commit -S -m "..."
git verify-commit HEAD
```

- 허용 목록에 없는 키로 서명했거나 서명이 없으면 sync가 종료 코드 14로 실패합니다. 허용 목록에 없는 키는
  `서명 키(SHA256:…)가 이 dkctl 빌드의 허용 목록(allowed_signers)에 없습니다.`로 그 키의 지문을 알려 줍니다.
- 서명 검증에는 사용자 쪽 git 2.34 이상과 OpenSSH의 `ssh-keygen`이 필요합니다. `ssh-keygen`이 없으면 sync가
  `표준 설정 서명 검증에 필요한 ssh-keygen(OpenSSH)을 찾을 수 없습니다. OpenSSH 클라이언트를 설치하세요.`로 실패합니다(종료 코드 1).
- 검증 결과를 정하는 git 설정
  (`gpg.ssh.program`은 `ssh-keygen`의 절대 경로, 허용 목록, 빈 폐기 목록 `gpg.ssh.revocationFile`, `gpg.minTrustLevel=fully`)은
  dkctl이 `-c`로 고정하므로 사용자 git 설정이나 `GIT_CONFIG_*` 환경변수가 바꿀 수 없습니다. 서명 전용 도우미(예: 1Password `op-ssh-sign`)를
  `gpg.ssh.program`으로 써도 검증에는 영향이 없습니다.
  - `ssh-keygen`은 macOS·Linux에서는 PATH에서 먼저 찾고, 없으면 git 옆의 `../usr/bin/ssh-keygen`을 씁니다.
  - Windows에서는 Git for Windows가 함께 설치한 `<Git>\usr\bin\ssh-keygen.exe`를 먼저 쓰고, 없을 때만 PATH(예: Windows OpenSSH 클라이언트)에서 찾습니다.
    git이 원래 실행하던 것과 같은 `ssh-keygen`입니다. Windows에 기본 설치된 OpenSSH는 버전이 낮아 git의 SSH 서명 검증에 필요한 기능이 없을 수 있습니다.
- 허용 목록 변경은 dkctl 저장소의 `allowed_signers`를 고쳐 새 dkctl을 빌드해야 반영됩니다.

## 위험 변경 경고

sync는 이전에 받은 내용과 비교해 아래 변경을 `[보안 확인 필요]` 블록으로 사용자에게 보여 줍니다. 진행을 막지는 않습니다.

- 클러스터의 `endpoint`, `certificateAuthorityData`, `accountId` 변경과 클러스터 추가
- 클러스터 삭제(그 클러스터의 dkctl 컨텍스트 `<name>-ro`와, rw가 있었다면 `<name>-rw`가 지워집니다)
- 플러그인과 핫키의 실행 항목(`command`, `args`, `pipes`, `inputs` 기본값, `background`, `confirm`, `dangerous`) 추가·변경
- `k9s/config.yaml`의 `k9s.shellPod`(`image`, `command`, `args`, `namespace`, `hostPathVolume`) 추가·변경: 노드 셸이 클러스터에서 실행하는 파드입니다

목록 값(`args`, `pipes`, `inputs`)은 항목마다 따옴표로 감싸 보여 줍니다(`args: ["-c", "kubectl get pod $NAME\ncurl …"]`). 줄바꿈과 제어 문자는
`\n`처럼 이스케이프되므로 여러 줄 스크립트도 한 줄에 표시되고, 인자 경계가 드러나며, 값 안의 텍스트가 블록의 다른 항목처럼 보이지 않습니다.

새 카탈로그에 클러스터가 하나도 없으면(이전에는 있었으면) 모든 dkctl 컨텍스트가 지워진다는 경고도 출력합니다.
`--dry-run`이 아닌 sync는 성공하면 `클러스터 추가: …; 삭제: …` 한 줄로 클러스터 변화를 함께 알려 줍니다.

이 변경을 포함한 커밋은 리뷰를 거치고 커밋 메시지에 이유를 적기를 권장합니다.

## 배포 전 점검

```bash
dkctl config sync --repo <로컬 체크아웃 경로> --ref <브랜치> --dry-run
```

`--dry-run`은 검증과 변경 요약, 위험 변경 경고만 출력하고 아무것도 바꾸지 않습니다.

- git으로 받은 `--ref`의 **커밋된 내용만** 검사합니다. 로컬 체크아웃의 커밋하지 않은 수정은 보지 않으므로 먼저 커밋합니다
  (서명을 검증하는 빌드라면 서명해서 커밋합니다).
- 변경 요약은 이전 커밋 → 새 커밋, 저장소나 ref가 바뀌면 `repo: A → B`, `ref: x → y`, `config.yaml` 고정값이 바뀌면 그 내용,
  추가·삭제·변경된 클러스터와 k9s 파일을 보여 줍니다. 클러스터와 k9s 파일이 그대로면 `클러스터·k9s 설정 변경 없음`을,
  그 밖의 파일(`dkctl.yaml` 등)이 바뀌었으면 `기타 파일 변경: …`을 함께 출력합니다.
