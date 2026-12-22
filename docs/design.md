# goru Design Overview

> **goru**는 Kubernetes 및 컨테이너 환경에서 상시 실행되는 **미니멀한 오픈소스 AI Bot 하네스**입니다.  
> **1 Process = 1 Container = 1 Pod = 1 AI Bot** 모델을 기반으로, 단일 바이너리 서버가 스스로 상태를 유지하며 지속적으로 작업을 수행하고 독립적인 웹 UI를 통해 사람과 상호작용합니다.

---

## 1. 문제의식 (Problem Statement)

최근 AI 에이전트 생태계는 단발성 챗봇에서 **상주형 AI Bot(Always-On AI Agent)**으로 빠르게 이동하고 있습니다. 하지만 현재 시장을 살펴보면 다음과 같은 구조적 공백이 존재합니다.

1. **폐쇄형 클라우드 봇의 락인과 불투명성 (Grok Bot, Meta Muse, OpenAI Dots, Claude Duet 등)**
   - 제품 완성도나 위임 UX 면에서는 유의미한 진전이 있지만, 벤더 클라우드에 종속되어 있고 모델 선택·비용/쿼터 통제·메모리 투명성이 제한적입니다.
   - 일부 상용 봇은 백그라운드 실행만으로도 구독 한도를 빠르게 소진하거나, 컨텍스트가 단일 계정에 섞여 품질이 저하되는 문제를 보입니다.

2. **로컬 데스크톱 전제의 한계 (Orca 등)**
   - 로컬 개발 환경에 밀착된 도구들은 코딩 워크플로우에서는 강하지만, **사용자 PC가 켜져 있어야 동작한다**는 근본적인 제약을 가집니다.
   - 또한 AI Bot만을 위한 미니멀한 런타임이 아니라 IDE·에디터·다양한 부가 기능이 혼재된 비대한 제품 구조를 띠며, 향후 라이선스나 상용화 방향에 대한 불확실성도 존재합니다.

3. **기존 오픈소스 상주형 봇의 실전 신뢰성 부족 (OpenClaw, Hermes 등)**
   - 로컬 마크다운 기억·하트비트·자동 스킬 같은 개념을 대중화했지만, 실제 운영에서는 유휴 토큰 낭비, 컨텍스트·스킬 비대화, 높은 노이즈, 불안정한 실행 품질로 인해 체감 성능이 기대에 못 미치는 경우가 많습니다.
   - 서버·컨테이너 네이티브 운영(재시작 복구, 리소스 격리, 선언적 배포)을 전제로 설계되지 않았습니다.

4. **모델 지능보다 중요한 것은 하네스·컨텍스트·형태(Shape)**
   - 실전 비교에서 최상위 모델을 쓰는 봇이 반드시 더 나은 체감 성능을 보이지 않습니다.
   - 결국 AI Bot의 유용성을 가르는 것은 **① 도메인별 컨텍스트/메모리 격리 ② 비용과 노이즈를 통제하는 비동기 생존 루프 ③ 채팅 타임라인에 매몰되지 않는 결과물·상태 중심의 UX**입니다.

---

## 2. 목표와 핵심 철학 (Goals & Core Philosophy)

### 핵심 모델: `1 Process = 1 Container = 1 Pod = 1 Bot`
- **하나의 `goru` 프로세스가 정확히 하나의 AI Bot**에 대응합니다.
- 봇의 생명주기(재시작, 헬스체크, Graceful Shutdown), 리소스 제한(CPU/RAM), 환경변수·시크릿, 영속 스토리지(PVC), 네트워크 격리는 직접 재발명하지 않고 **컨테이너와 Kubernetes에 위임**합니다.
- 여러 역할의 봇이 필요하면 한 프로세스 안에서 복잡하게 흉내 내는 대신 **Pod를 하나 더 띄워 각자 독립된 메모리·작업공간을 갖게 하고, 향후 Pod 간 통신으로 협업**하는 방향을 지향합니다.

### 핵심 목표 (Goals)
1. **AI Bot만을 위한 미니멀한 서버 런타임**
   - IDE나 범용 워크플로우 빌더가 아닌, 상주형 AI Bot 하나를 안정적으로 굴리는 데 필요한 최소 기능만 담습니다.
   - Go 단일 바이너리로 배포되어 컨테이너 이미지와 유휴 메모리 점유를 최소화합니다.
2. **메모리 & 컨텍스트 엔지니어링 우선**
   - 봇이 오래 살아남을수록 망가지지 않고 오히려 유용해지도록, **컨텍스트 조립·캐시 안정성·절삭(Pruning)·압축(Compaction)·기억 정리(Consolidation)**를 핵심 설계 대상으로 삼습니다.
   - 내부 동작과 토큰/캐시 효율을 블랙박스로 숨기지 않고 관측·수정 가능하게 만듭니다.
3. **봇별 독립 내장 Web UI**
   - 모든 봇은 외부 프론트엔드 의존성 없이 바이너리에 내장된(`go:embed`) 자체 Web UI를 제공합니다.
   - 단순 채팅창을 넘어, **현재 작업 상태·사람의 결정이 필요한 항목·생성된 산출물(Artifact)·메모리/컨텍스트 상태**를 분리해 보여줍니다.
4. **서버 상시 가동(Always-On)과 비용 절제**
   - 사용자 PC 상태와 무관하게 24시간 서버에서 대기하며, 이벤트·스케줄로 깨어나 일하고 다시 잠듭니다.
   - 불필요한 LLM 호출을 줄이는 사전 필터링(Precheck)과 무음 실행을 기본 원칙으로 합니다.

### 비목표 (Non-Goals — 특히 1차 MVP 기준)
- **로컬 데스크톱 IDE/에디터 대체**: 코드 편집기나 GUI 브라우저 자동화는 초기 범위에서 제외합니다.
- **복잡한 멀티테넌트 SaaS 플랫폼**: 단일 프로세스 안에 수백 명의 사용자·봇을 욱여넣지 않습니다. 격리와 확장은 K8s의 몫입니다.
- **초기 단계의 광범위한 외부 연동**: 1차 MVP에서는 MCP, Slack/Telegram 어댑터, 브라우저 제어, 봇 간 통신(Pod-to-Pod)을 포함하지 않습니다.
- **복잡한 보안/권한 정책 프레임워크**: 초기 MVP에서는 인프라 레벨(컨테이너/K8s) 격리에 의존하며, 별도의 복잡한 보안 아키텍처 구축은 범위에서 제외합니다.

---

## 3. 거시적 아키텍처 (High-Level Architecture)

```text
                        Human (Browser)
                              │
                              ▼
┌──────────────────── goru Pod (1 Bot = 1 Binary) ────────────────────┐
│                                                                     │
│  ┌──────────────────────┐        ┌───────────────────────────────┐  │
│  │   Embedded Web UI    │◀──────▶│  HTTP / SSE Server            │  │
│  │ (Chat / Status /     │        │  (UI, API, Health Probes)     │  │
│  │  Artifacts / Memory) │        └──────────────┬────────────────┘  │
│  └──────────────────────┘                       │                   │
│                                                 ▼                   │
│  ┌──────────────────────┐        ┌───────────────────────────────┐  │
│  │ Scheduler & Precheck │───────▶│  Durable Event Inbox & Loop   │  │
│  │ (Cron / Follow-up /  │        │  (Serialized Execution,       │  │
│  │  Non-LLM Gate)       │        │   Coalescing, Outbox)         │  │
│  └──────────────────────┘        └──────────────┬────────────────┘  │
│                                                 │                   │
│                                                 ▼                   │
│  ┌──────────────────────┐        ┌───────────────────────────────┐  │
│  │  Memory & Context    │◀──────▶│  Native Go LLM Agent Loop     │  │
│  │  Engine              │        │  (Provider Adapter +          │  │
│  │  (Snapshot, Pruning, │        │   Shell & Code Tools)         │  │
│  │   Compaction, Search)│        └──────────────┬────────────────┘  │
│  └──────────────────────┘                       │                   │
└─────────────────────────────────────────────────┼───────────────────┘
                                                  ▼
                                  Mounted Volume / PVC (/data)
                            (SQLite DB, Memory, Workspace, Artifacts)
```

### 4가지 핵심 구성 축

1. **생존 루프 (Survival Loop: Inbox · Scheduler · Precheck)**
   - 봇은 24시간 LLM을 돌리는 프로세스가 아니라, **평소에는 잠들어 있다가 이벤트나 타이머로 깨어나 짧은 작업을 마치고 상태를 저장한 뒤 다시 잠드는 루프**로 동작합니다.
   - 모든 입력(사용자 메시지, 스케줄, 자기 예약 Follow-up)은 영속적인 **Event Inbox**를 통해 직렬화되어 동시 실행 충돌과 재시작 시 작업 유실을 방지합니다.
   - 주기적 스케줄은 LLM을 깨우기 전 결정론적 사전 검사(**Precheck**)를 거쳐, 변화가 없을 때는 0토큰으로 건너뜁니다.

2. **메모리 & 컨텍스트 엔진 (Memory & Context Engine)**
   - `goru`가 가장 공을 들이는 핵심 계층입니다.
   - **역할과 기억의 분리**: 변하지 않는 봇 정체성/규칙, 세션 시작 시 고정되는 정제된 장기 기억(캐시 안정성 확보), 온디맨드 검색 대상인 작업 로그/노트를 명확히 구분합니다.
   - **2단계 컨텍스트 위생**: 대용량 툴 출력은 디스크로 내리고 컨텍스트에는 포인터만 남기는 값싼 절삭(Pruning)을 먼저 수행하며, 요약(Compaction) 직전에는 중요 사실을 메모리에 기록하는 Flush 단계를 둡니다.
   - **오프라인 기억 정리**: 유휴 시간에 과거 로그와 메모리를 대조해 낡거나 틀린 기억을 정리하되, 변경 이력을 사람이 확인·되돌릴 수 있게 유지합니다.

3. **최소 실행 도구 (Minimal Tooling: Shell & Code)**
   - 1차 MVP는 MCP나 수많은 SaaS 커넥터 없이 **셸 실행과 파일/코드 조작**만으로 봇이 스스로 필요한 스크립트를 작성·실행하며 생존할 수 있는 최소 도구 세트에 집중합니다.
   - 툴 정의가 작고 명확하므로 컨텍스트 낭비가 없고, LLM이 가장 잘 다루는 인터페이스(셸·파일) 위에서 메모리와 컨텍스트 전략의 효과를 순수하게 검증할 수 있습니다.

4. **독립 내장 Web UI (Per-Bot Embedded Web UI)**
   - 모든 봇은 자신의 주소로 접속할 수 있는 독립 웹 UI를 내장합니다.
   - 채팅 로그 하나에 모든 정보를 섞지 않고, **대화/실시간 상태**, **확인이 필요한 항목(Needs You)**, **생성된 산출물(Artifacts)**, **메모리·스케줄·컨텍스트 인스펙터**를 분리해 봇의 작업 과정과 컨텍스트 소비를 투명하게 확인·개입할 수 있게 합니다.

---

## 4. 기술 선택 방향 (Technology Choices)

| 영역 | 선택 | 근거 |
| --- | --- | --- |
| **언어 / 배포** | **Go 단일 바이너리** | 낮은 유휴 메모리, 정적 컴파일, `context`/goroutine 기반 비동기 루프, 컨테이너·K8s 운영 친화성 |
| **LLM 연동** | **Go 네이티브 LLM API 직접 연동** | OpenCode 등 외부 하네스 SDK에 종속되지 않고 프롬프트 프리픽스·캐시 경계·Pruning·Compaction을 바이트 단위로 직접 제어하기 위함. 얇은 `Provider` 인터페이스 뒤에 공식 Go SDK 배치 |
| **로컬 저장소** | **Embedded SQLite (WAL + FTS5)** | 외부 DB 없이 Pod + PVC 1개로 완전 자급자족. 이벤트 큐·타이머·세션 이력·전문 검색(BM25)을 단일 파일로 처리 |
| **웹 UI** | **바이너리 내장 (`go:embed`)** | 별도 프론트엔드 서버 배포 없이 봇 Pod 하나가 API와 UI를 함께 서빙 |
| **배포 단위** | **Container / Kubernetes (StatefulSet + PVC)** | 봇별 파일시스템·리소스·환경변수·네트워크 격리를 플랫폼에 위임 |

---

## 5. 단계별 로드맵 (Roadmap)

### Phase 1: Single-Bot Survival MVP (현재 목표)
- 단일 Go 바이너리 + Docker/K8s 매니페스트로 1개의 봇이 서버에서 상시 생존.
- Go 네이티브 LLM 루프 + 최소 도구(Shell, File/Code).
- Event Inbox, Scheduler + Precheck, 계층형 메모리 + Pruning/Compaction + 오프라인 기억 정리.
- 봇 독립 내장 Web UI (Chat, Status, Artifacts, Memory/Context Inspector).

### Phase 2: Multi-Bot Collaboration (Pod-to-Pod)
- Pod 간 비동기 Inbox 메시지 전달 프로토콜(멱등성, `hop_count`/예산 기반 무한 루프 방지).
- K8s Service / Label 기반 Peer Discovery 및 역할별 봇 팀 구성(예: Coordinator + Specialist Pods).
- 여러 봇 Pod을 한눈에 모아보는 선택적 통합 대시보드.

### Phase 3: Extensibility
- 필요에 따른 외부 채널 어댑터(Slack, Telegram, Webhook 등) 및 MCP/브라우저(Sidecar 또는 Job) 확장.

---

## 6. 향후 분리할 세부 설계 문서 (`docs/`)

이 문서는 거시적 방향과 경계만 정의합니다. 구체적인 구현 명세는 아래 문서들로 순차 분리할 예정입니다.

- `docs/memory-and-context.md` — 메모리 계층 구조, 프롬프트 캐시 경계, Pruning/Compaction, 오프라인 Consolidation 규약
- `docs/runtime-and-loop.md` — Event Inbox, Scheduler/Precheck, SQLite 스키마, Graceful Shutdown 및 장애 복구
- `docs/llm-and-tools.md` — `Provider` 추상화, 스트리밍/토큰 계측, Shell/File 툴 스펙 및 출력 절삭 규칙
- `docs/web-ui.md` — 내장 Web UI 정보 구조, HTTP/SSE API 규약, Context Inspector 설계
- `docs/deployment-k8s.md` — 컨테이너 이미지 구성, K8s `StatefulSet`/PVC/ConfigMap 패턴 및 향후 Pod-to-Pod 통신 프로토콜
