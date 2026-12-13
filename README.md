# dkctl

Kubernetes(EKS) 운영 도구를 단일 Go 바이너리로 묶은 CLI입니다.

- `dkctl kubectl ...` — 내장 kubectl(v1.37.4). 실행 파일 이름이 `kubectl`이면 그대로 kubectl로 동작합니다.
- `dkctl tui` — k9s 포크(v0.60.0 기반)
- AWS 프로필 권한 분리 — 클러스터마다 읽기전용(`<cluster>-ro`)/쓰기(`<cluster>-rw`) 컨텍스트와 AWS 프로필 매핑, EKS 토큰 자체 발급
- 표준 설정 배포 — 중앙 Git 저장소에서 클러스터 목록과 k9s 스킨·플러그인·단축키·별칭을 동기화

dkctl은 전용 kubeconfig(`~/.dkctl/kubeconfig`)와 전용 k9s 설정 디렉터리(`~/.dkctl/k9s`)를 씁니다.
사용자의 `~/.kube/config`, `~/.aws/*`, 기존 k9s 설정은 읽기만 합니다.
dkctl 홈(`~/.dkctl`)은 `--home` 또는 `DKCTL_HOME`으로 바꿀 수 있습니다(맨 앞의 `~`는 사용자 홈).

## 빠른 시작

```bash
dkctl config sync
dkctl auth profiles
dkctl login <cluster-name>
eval "$(dkctl env)"            # PowerShell: dkctl env | Invoke-Expression
dkctl use <cluster-name>
dkctl kubectl get pods -A
dkctl tui
```

## 문서

- [사용자 가이드](docs/user-guide.md): 설치(체크섬 검증), 셸 설정, 일상 사용, k9s, 업그레이드·다운그레이드, 문제 해결, 수동 체크리스트
- [표준 설정 저장소](docs/standard-repo.md): 저장소 레이아웃, 카탈로그·k9s 작성 규칙, 서명, 버전 고정
- [EKS 사전 조건](docs/eks-prerequisites.md): access entry와 IAM 역할 설정(클러스터 관리자용)
- [아키텍처](docs/architecture.md): 구성 요소, 실행 흐름, 설정 격리, 잠금·캐시, 보안 규칙, 테스트 계층, 명세와 다른 점
- [k9s 포크 운영](docs/k9s-fork.md): 패치, 태그, upstream 업그레이드 절차

## 빌드

```bash
make build        # bin/dkctl
make test
make snapshot     # dist/ (GoReleaser snapshot, 6개 타깃)
```

릴리스(배포 업로드)는 하지 않습니다. 바이너리는 GitHub Actions 아티팩트나 소스 빌드로 받습니다.

## 남은 작업

첫 릴리스 전에 저장소 소유자가 할 일입니다.

### 소유자 작업

- [ ] `internal/standard/trust/allowed_signers`에 표준 설정 저장소의 SSH 서명 키를 넣습니다. 지금은 비어 있어 서명 검증을 통과하는 커밋이 없습니다. 형식은 [표준 설정 저장소](docs/standard-repo.md)를 참고하세요.
- [ ] `v0.1.0` 태그를 정리합니다. 지금 로컬 태그는 QA 수정 이전 커밋을 가리킵니다. 최신 커밋으로 다시 붙인 뒤 push합니다.
- [ ] main 브랜치를 push합니다.

### 결정이 필요한 항목

- [ ] **k9s 포크 추가 패치(P6 이후).** 다음 동작은 포크 코드를 고쳐야 바뀝니다. 그대로 둘지, 패치로 고칠지 정해야 합니다.
  - k9s 헤더에 `K9s Rev: v0.0.0`이 표시됩니다. `-dkctl.N` 접미사를 버전으로 인식하지 못하기 때문입니다.
  - `dkctl tui version`과 `dkctl tui info`는 파이프로 보내거나 `NO_COLOR`가 있어도 색을 출력합니다.
  - SIGHUP을 받으면 k9s가 바로 종료되어 터미널이 복구되지 않습니다.
  - 사용자가 `--token`을 주면 k9s debug 로그에 그 값이 kubectl 인자로 남습니다.
- [ ] **내장 kubectl의 `gitCommit`.** 지금은 `$Format:%H$`로 표시됩니다. 명세 5.2.3대로 주입하지 않은 결과입니다. 주입할지 정해야 합니다.
- [ ] **dkctl 홈이 없을 때 kubectl 캐시 위치(D9).** `--kubeconfig`나 passthrough 모드로 실행하면 kubectl 캐시가 upstream 위치인 `~/.kube/cache`에 생깁니다. 허용할지, 오류로 끝낼지, 임시 디렉터리를 쓸지 정해야 합니다. 자세한 내용은 [아키텍처](docs/architecture.md)의 명세와 다른 점 9번에 있습니다.
- [ ] **`dkctl kubectl kuberc set`(D10).** 사용자가 직접 실행하면 upstream대로 `~/.kube/kuberc`에 씁니다. 불변 대상의 예외로 명시할지 정해야 합니다. 자세한 내용은 [아키텍처](docs/architecture.md)의 명세와 다른 점 13번에 있습니다.

## 라이선스

Apache License 2.0. [LICENSE](LICENSE), [NOTICE](NOTICE)를 참고하세요.
