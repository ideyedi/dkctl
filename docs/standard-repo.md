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

저장소 안의 모든 항목은 일반 파일이나 디렉터리여야 합니다. 심볼릭 링크, 소켓 같은 특수 파일, `..`를 포함하는 경로가 있으면 sync가 검증 오류(종료 코드 13)로 실패합니다.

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
    accountId: "<12자리 계정 ID>"      # 따옴표로 감싼 문자열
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
- 모든 k9s 파일은 OS 필터와 `x-dkctl-os` 제거 후 k9s 자체 JSON 스키마로도 검증됩니다.

## ref와 버전 고정

- 기본 ref는 `stable` 브랜치입니다. 사용자는 `dkctl config sync --ref <브랜치|태그|전체 SHA>`로 고정할 수 있습니다.
- SHA는 전체 40자리(SHA-1) 또는 64자리(SHA-256 저장소)만 받습니다. 7~39자리 16진수는 짧은 SHA로 보고 거부합니다.
  따라서 **16진수 7~39자로만 된 이름의 브랜치·태그는 지원하지 않습니다.**
- `-`로 시작하는 repo나 ref는 거부합니다.
- 오프라인 사용자는 저장소 사본(로컬 경로 또는 `file://` URL)으로 `dkctl config sync --repo <경로>`를 실행할 수 있습니다. 서명 검증은 똑같이 적용됩니다.

## 커밋 서명

dkctl 빌드에 내장된 `internal/standard/trust/allowed_signers`가 비어 있지 않으면, sync는 받은 커밋(HEAD)의 SSH 서명을 검증합니다.

```bash
git config gpg.format ssh
git config user.signingkey ~/.ssh/<서명용 키>.pub
git commit -S -m "..."
git verify-commit HEAD
```

- 허용 목록에 없는 키로 서명했거나 서명이 없으면 sync가 종료 코드 14로 실패합니다.
- 서명 검증에는 사용자 쪽 git 2.34 이상이 필요합니다.
- 허용 목록 변경은 dkctl 저장소의 `allowed_signers`를 고쳐 새 dkctl을 빌드해야 반영됩니다.

## 위험 변경 경고

sync는 이전에 받은 내용과 비교해 아래 변경을 `[보안 확인 필요]` 블록으로 사용자에게 보여 줍니다. 진행을 막지는 않습니다.

- 클러스터의 `endpoint`, `certificateAuthorityData`, `accountId` 변경과 클러스터 추가
- 플러그인과 핫키의 실행 항목(`command`, `args`, `pipes`, `inputs` 기본값, `background`, `confirm`, `dangerous`) 추가·변경

이 변경을 포함한 커밋은 리뷰를 거치고 커밋 메시지에 이유를 적기를 권장합니다.

## 배포 전 점검

```bash
dkctl config sync --repo <로컬 체크아웃 경로> --ref <브랜치> --dry-run
```

`--dry-run`은 검증과 변경 요약, 위험 변경 경고만 출력하고 아무것도 바꾸지 않습니다.
