# EKS 클러스터 측 사전 조건

dkctl은 IAM 역할로 EKS에 인증합니다(`dkctl eks token`이 `sts:GetCallerIdentity` presigned URL을 토큰으로 씁니다).
클러스터가 그 역할을 Kubernetes 권한에 연결하려면 클러스터 관리자가 아래 작업을 해야 합니다.
**dkctl은 이 작업을 자동화하지 않습니다.**

## 1. 인증 모드를 access entry로 바꾸기

- 클러스터의 `authenticationMode`를 `API_AND_CONFIG_MAP` 또는 `API`로 바꿉니다.
- **되돌릴 수 없는 변경입니다.** `CONFIG_MAP` → `API_AND_CONFIG_MAP` → `API` 방향으로만 바꿀 수 있습니다.
- EKS는 다음 항목의 access entry를 자동으로 만듭니다. AWS 문서는 이 항목들을 직접 마이그레이션하지 말라고 안내합니다.
  - 클러스터 생성자
  - EKS가 만든 managed node group과 Fargate profile의 aws-auth 항목
- 그 밖의 `aws-auth` ConfigMap 항목은 access entry로 직접 만들어야 합니다.

## 2. 읽기전용(ro) 역할

- access entry 유형은 `STANDARD`입니다.
- access policy `AmazonEKSViewPolicy`를 **cluster 범위**로 연결합니다.
- `AmazonEKSViewPolicy`는 Secrets를 **제외**합니다. 그래서 k9s의 secrets 화면(`:secrets`)과 `kubectl get secrets`가 권한 오류로 실패합니다.
- Secrets 조회까지 허용하려면 다음 둘 중 하나를 씁니다.
  - `AmazonEKSAdminViewPolicy`
  - `AmazonEKSViewPolicy`와 `AmazonEKSSecretReaderPolicy`를 함께 연결

## 3. 쓰기(rw) 역할

다음 중 하나를 연결합니다.

- `AmazonEKSClusterAdminPolicy`(cluster 범위)
- namespace 범위의 `AmazonEKSAdminPolicy` 또는 `AmazonEKSEditPolicy`

## 4. IAM Identity Center(SSO) 역할

- Identity Center가 만든 역할(`AWSReservedSSO_...`)은 access entry에 **path가 포함된 전체 ARN**으로 등록합니다.
  예: `arn:aws:iam::<account-id>:role/aws-reserved/sso.amazonaws.com/<region>/AWSReservedSSO_<name>_<suffix>`
- path를 빼는 것은 `aws-auth` ConfigMap을 쓸 때만입니다.

## 5. 주의 사항

- `API_AND_CONFIG_MAP` 모드에서는 서비스 연결 역할이 아닌 역할에 `AmazonEKSLoadBalancingClusterPolicy`를 cluster 범위로 연결하지 않습니다.
  이 정책은 `aws-auth` ConfigMap을 수정할 수 있어서, 이를 통한 권한 상승 위험이 있습니다.
- `kubectl --as`로 impersonation하면 access policy 권한이 적용되지 않습니다.
- `kubectl auth can-i --list`는 access policy로 받은 권한을 보여 주지 않습니다. 권한은 실제 요청으로 확인합니다.
  예: `dkctl kubectl --context <cluster>-ro get pods -A`

## 6. dkctl 쪽 확인

```bash
dkctl auth profiles                       # 필요한 AWS 프로필이 AWS 설정 파일(AWS_CONFIG_FILE 등)에 있고 쓸 수 있는지
dkctl login <cluster>                     # SSO 로그인 또는 MFA 자격증명 발급(rw는 --rw)
dkctl auth whoami --context <cluster>-ro  # 어떤 IAM 주체로 인증되는지
dkctl kubectl --context <cluster>-ro get ns
```

`Unauthorized`가 나오면 IAM 주체 ARN과 access entry의 principal ARN이 정확히 같은지(Identity Center 역할의 path 포함) 확인합니다.
인증된 계정이 카탈로그의 `accountId`와 다르면 `login`과 `auth whoami`가 stderr에 경고합니다. 대개 프로필이 다른 계정을 가리키는 경우입니다.
