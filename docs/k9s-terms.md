# k9s 표기와 Kubernetes 용어

`dkctl tui`(k9s) 화면에는 k9s만 쓰는 이름이 남아 있습니다. 아래 표는 그 이름이 무엇을 뜻하는지와 kubectl·API에서 같은 것을 부르는 이름입니다.
포크 패치(P5~P9)와 표준 설정으로 바꾼 표기는 마지막 절에 있습니다.

## 표 컬럼

| k9s 표기 | 뜻 | Kubernetes 용어 |
|---|---|---|
| 파드 `CPU` `MEM` | metrics-server 사용량. 단위는 m(millicore)·MiB이고 표에는 숫자만 나옵니다 | `kubectl top pod`의 `CPU(cores)` `MEMORY(bytes)` |
| 파드 `%CPU/R` `%MEM/R` | 사용량 ÷ 컨테이너 requests 합 | `resources.requests` |
| 파드 `%CPU/L` `%MEM/L` | 사용량 ÷ 컨테이너 limits 합. 70%·90%를 넘으면 색이 바뀝니다(`k9s.thresholds`) | `resources.limits` |
| 파드 `CPU/RL` `MEM/RL` (wide) | `requests:limits` 합 | `resources.requests` / `resources.limits` |
| 노드 `CPU` `MEM`, `%CPU` `%MEM` | 노드 사용량과 allocatable 대비 비율 | `kubectl top node`의 `CPU(cores)` `CPU(%)` |
| 노드 `CPU/A` `MEM/A` (wide) | 할당 가능량 | `status.allocatable` |
| 노드 `%CPU-REQ` `%MEM-REQ`, `%CPU-LIM` `%MEM-LIM` (wide) | 노드에 배정된 파드의 requests·limits 합 ÷ allocatable (P6) | `kubectl describe node`의 Allocated resources |
| 컨테이너 `PROBES(L:R:S)` | liveness·readiness·startup 프로브가 **정의되어 있는지**(on/off). 통과 여부가 아닙니다 | `livenessProbe` `readinessProbe` `startupProbe` |
| 컨테이너 `IDX` | `I1` init, `M1` 일반, `E1` ephemeral 컨테이너 순번 | `initContainers` `containers` `ephemeralContainers` |
| `VALID` (wide) | k9s 자체 검사에서 걸린 이유. 비어 있으면 문제없음 | 없음 |

## 헤더

| k9s 표기 | 뜻 | Kubernetes 용어 |
|---|---|---|
| `Context` `Cluster` `User` | kubeconfig의 현재 컨텍스트·클러스터·사용자. 컨텍스트 뒤 `[R]`는 읽기 전용, `[RW]`는 쓰기 가능 | kubeconfig context·cluster·user(`AUTHINFO`) |
| `K9s Rev` | 내장 k9s 버전 | 클라이언트 버전 |
| `K8s Rev` | API 서버 버전 | `kubectl version`의 Server Version |
| `CPU` `MEM` | 전체 노드 사용량 합 ÷ allocatable 합. requests 기준이 아닙니다 | `kubectl top node`와 같은 기준 |

## 화면

| k9s 표기 | 뜻 | Kubernetes 용어 |
|---|---|---|
| Pulses (`:pulses`) | 리소스 종류별 개수와 비정상 개수 차트 | 없음 |
| XRay (`:xray <리소스>`) | `ownerReferences`를 따라 그린 트리 | 없음 |
| Benchmarks (`:be`) | 서비스·포트포워드에 HTTP 부하를 보낸 결과 | 없음 |
| Toggle Faults (목록 공통) | `VALID`가 비지 않은 행(k9s가 문제로 본 행)만 보여 줍니다 | 없음 |

## dkctl이 바꾼 표기

| 예전 | 지금 | 방법 |
|---|---|---|
| `K9s Rev: v0.0.0` | `v0.60.0` (포크 태그의 접미사를 읽음) | P5 |
| 노드 requests·limits 비율 없음 | `%CPU-REQ` `%MEM-REQ`, wide `%CPU-LIM` `%MEM-LIM` | P6 |
| 종료 이유 없는 컨테이너 `Terminating` | `Terminated` | P7 |
| 상태 조건 없는 노드 빈칸 | `Unknown` | P7 |
| `Jump Owner` | `Go To Owner` | P8 |
| `Warp To Namespace` | `Go To Namespace` | P8 |
| `PortForward`, `Show PortForward` | `Port-Forward`, `Show Port-Forward` | P8 |
| 이벤트 `Toggle Faults` | `Warnings Only` (`type`이 Warning·Error인 이벤트만) | P8 |
| 플래시 메시지 앞 이모지 | 없음 | P9 |
| 파드 `QOS` (wide) | `QOS CLASS` | 표준 `views.yaml` |
| 노드 `KERNEL` (wide) | `KERNEL-VERSION`, `CONTAINER-RUNTIME` 추가 | 표준 `views.yaml` |
| 잡 상태 컬럼 없음 | `STATUS` (Complete·Failed·Suspended·Running) | 표준 `views.yaml` |
| 파드 `PF` (모든 행 `●`) | 숨김 | 표준 `views.yaml` |

포크 패치의 상세는 [k9s-fork.md](k9s-fork.md)와 포크의 PATCHES.md에 있습니다.
