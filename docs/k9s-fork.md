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
  replace github.com/derailed/k9s => github.com/ideyedi/dkctl-k9s v0.60.0-dkctl.1
  ```

  replace 대상 모듈의 go.mod가 원래 경로(`github.com/derailed/k9s`)를 선언해도 Go는 이를 허용합니다.
  공개 프록시(proxy.golang.org)는 경로 불일치로 이 모듈을 거부할 수 있으므로 `GOPRIVATE=github.com/ideyedi/*`로
  git 직접 조회를 강제합니다. 포크는 공개 저장소라 토큰이 필요 없습니다.
- Go의 `internal/` 규칙은 replace로 우회되지 않습니다. dkctl이 쓰는 기능은 모두 공개 패키지
  `github.com/derailed/k9s/cmd`에 있습니다: `ExecuteArgs`, `ValidateConfig`(P1), `SetupLogging`(P2), `SetKubectl`(P3).
- `go install github.com/ideyedi/dkctl/cmd/dkctl@...`은 동작하지 않습니다(replace는 메인 모듈에서만 적용).
  소스 빌드(`make build`)나 snapshot 산출물을 씁니다.

## 브랜치와 태그

| 항목 | 값 |
|---|---|
| 기준 | upstream 태그 `v0.60.0` (커밋 `04f008ac9822ce10cac1483a45e372ae75a6208d`) |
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
```

포크 패치를 개발하는 동안에는 dkctl `go.mod`에 임시로 `replace github.com/derailed/k9s => ../dkctl-k9s`를 써도 됩니다.
커밋 전에는 태그 버전 replace로 되돌립니다(CI가 로컬 경로 replace를 거부합니다).

## 패치 수정 절차

1. `dkctl/vX.Y.Z` 브랜치에서 해당 패치를 고칩니다. 이미 푸시한 태그가 가리키는 커밋은 재작성하지 말고, 수정 커밋을 추가합니다.
2. `go build ./... && go test ./cmd/... ./internal/view/... ./internal/config/...`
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
go build ./... && go test ./cmd/... ./internal/view/... ./internal/config/...
git tag -a vX.Y.Z-dkctl.1 -m "k9s vX.Y.Z + dkctl patches"
```

- `dkctl/v0.60.0` 브랜치와 기존 태그는 그대로 남깁니다.
- kubectl(k8s.io staging 모듈)도 새 k9s와 같은 k8s minor로 함께 올립니다. `hack/check-k8s-versions.sh`가 11개 모듈의 버전 일치를 검사합니다.
- PATCHES.md의 "Rebase notes"를 하나씩 확인합니다. 특히 `grep -rn 'runK(\|runKu(\|LookPath(' internal/ cmd/`로
  새 kubectl 호출부가 생기지 않았는지, 새 `init()`이 파일시스템을 건드리지 않는지, 새 외부 네트워크 호출이 없는지 봅니다.

## 포크 CI

`.github/workflows/dkctl.yml`이 `dkctl/**` 브랜치와 `v*-dkctl.*` 태그에서 `go build ./...`와
`go test ./cmd/... ./internal/view/... ./internal/config/...`를 실행합니다(ubuntu/macos/windows).
