# GORU 설계 문서

| 항목 | 값 |
| --- | --- |
| 문서 상태 | Stage 1 초안. 이후 독립 리뷰·수정 반복의 기준 문서 |
| 대상 저장소 | `github.com/iwanhae/goru` |
| 구현 언어 | Go |
| 배포 형태 | 소유자 Linux 서버의 단일 바이너리, 프로세스 단위 분산 |
| 문서 언어 | 한국어 기술 서술. 식별자·프로토콜·설정 키는 영어 |

이 문서는 GORU의 초기 아키텍처와 설계를 고정한다. 구현 코드는 포함하지 않는다. 이후 리뷰는 이 문서의 결정, 불변조건, 인터페이스, 스키마, 로드맵을 기준으로 한다.

소유자가 지정한 **목적**, **달성 목표 6개**, **핵심 원칙 7개**가 이 문서의 최상위 권위다. 일반적인 멀티에이전트 관행과 충돌하면 소유자 원칙을 따른다. 특히 다음 두 가지는 설계의 전제다.

- 에이전트 사이에 **공유 메모리 파일은 없다**. 프로세스 격리가 곧 메모리 격리다.
- 에이전트 간 통신은 참여 에이전트가 자기 Main Session을 **fork**한 뒤 compaction, 설정 가능한 recent window, 장기 메모리 접근을 거쳐 수행하고, 결과는 Main Session에 **인용문**으로 되돌린다.

---

## 목차

1. [시스템 비전, 목적, 달성 목표, 설계 원칙, 비목표](#1-시스템-비전-목적-달성-목표-설계-원칙-비목표)
2. [분산 아키텍처와 노드 토폴로지](#2-분산-아키텍처와-노드-토폴로지)
3. [Main Session과 컨텍스트 윈도우 관리](#3-main-session과-컨텍스트-윈도우-관리)
4. [에이전트 간 협업과 세션 격리](#4-에이전트-간-협업과-세션-격리)
5. [태스크 디스패치와 서브에이전트 실행](#5-태스크-디스패치와-서브에이전트-실행)
6. [장기 메모리 아키텍처](#6-장기-메모리-아키텍처)
7. [도구, 지속 브라우저/GUI, 비밀, 안전](#7-도구-지속-브라우저gui-비밀-안전)
8. [Go 패키지 레이아웃, 핵심 인터페이스, 저장 스키마](#8-go-패키지-레이아웃-핵심-인터페이스-저장-스키마)
9. [단계별 구현 로드맵](#9-단계별-구현-로드맵)
10. [리뷰에서 검증할 열린 설계 질문](#10-리뷰에서-검증할-열린-설계-질문)
11. [부록](#11-부록)

---

## 1. 시스템 비전, 목적, 달성 목표, 설계 원칙, 비목표

### 1.1 프로젝트 목적

그록 봇(Grok Bot) 구독 중단 후에도 기존 멀티에이전트 워크플로우를 온전히 유지하기 위해, Go 언어 기반 분산 멀티에이전트 플랫폼 **GORU**를 자체 구축한다.

GORU는 소유자의 Linux 서버에서 24/7로 동작하는 자기 호스팅 플랫폼이다. 개발, QA, 인프라, 결제·운영, 데이터, 디자인, 리서치, HR처럼 역할이 고정된 지속 에이전트 팀을 돌린다. 각 에이전트는 소유자와의 연속 대화, 동료 에이전트와의 협업, 백그라운드 작업, 장기 기억을 프로세스 단위로 유지한다.

유지해야 하는 워크플로우의 핵심은 다음과 같다.

- 역할별 에이전트가 자기 Main Session에서 소유자와 계속 대화한다.
- 무거운 작업은 백그라운드로 넘기고, Main Session은 응답 가능 상태를 유지한다.
- 에이전트끼리 실시간으로 묻고 답하며, 그 결과가 각 에이전트의 대화에 남는다.
- 대화에서 생긴 지식은 장기 Markdown 메모리로 남고, 다음 대화와 백그라운드 작업이 그 기억을 사용한다.
- 코딩, 브라우저, 도구 실행은 격리된 실행 단위에서 수행한다.
- 비밀 값은 프롬프트와 로그에 노출되지 않는다.

### 1.2 달성 목표

아래 6개 목표가 구현 완료의 기준이다. 이후 절은 각 목표를 설계 결정으로 구체화한다.

| ID | 달성 목표 | 설계에서의 의미 | 주 담당 절 |
| --- | --- | --- | --- |
| G1 | **프로세스 단위 에이전트 생명주기 관리** | 1 Go process = 1 agent. 분산 노드에서 start/stop/health/restart/graceful shutdown | §2, §8, §9 |
| G2 | **태스크 기반 비동기 작업 위임** | Main Session이 `Task` 도구로 백그라운드 서브에이전트에 위임. 서브에이전트는 장기 메모리와 요약 메모리에 접근 | §5, §6 |
| G3 | **드리밍(Dreaming) 기반 장기 메모리 영속화** | 주기적 Dreaming 배치가 대화를 장기 Markdown 메모리로 통합. 프로세스별 격리, 공유 메모리 파일 없음 | §6 |
| G4 | **컴팩션과 설정 가능한 컨텍스트 윈도우를 통한 효율적 세션 관리** | compaction과 configurable recent token window. 기본값 `8000` | §3 |
| G5 | **에이전트 간 실시간 정보 공유 채널** | 참여 에이전트의 Main Session fork + compaction + configurable recent window + 장기 메모리 접근. 결과는 Main Session에 인용문으로 수집 | §4 |
| G6 | **오픈소스 벤치마킹(오르카 봇 등)에서 확인된 문제점 개선** | Orca Bots에서 관찰된 세 가지 공백을 구조적으로 해소 | §1.6, §4, §5, §6 |

목표 추적 규칙:

- 새 설계 결정은 최소 하나의 목표 ID를 명시한다.
- 목표와 충돌하는 편의 기능은 채택하지 않는다.
- 로드맵의 완료 기준은 목표 ID로 검증한다.

### 1.3 소유자 핵심 원칙 7개

이 7개 원칙은 모든 절, 다이어그램, 설정 구조체, 저장 레이아웃, 로드맵에 적용된다.

#### P1. 1 Go Process = 1 Agent

각 에이전트는 독립된 Go 프로세스로 실행된다. 한 호스트 또는 여러 호스트에 분산할 수 있다.

- 에이전트 프로세스의 주소 공간, 파일 디스크립터, 메모리 디렉터리, SQLite 파일은 그 에이전트만 소유한다.
- Supervisor는 에이전트가 아니다. Supervisor는 프로세스 생명주기만 관리한다.
- 코딩 워커, 브라우저 워커, 도구 샌드박스는 에이전트가 아니다. 이들은 특정 에이전트 프로세스가 소유하는 실행 단위다.
- 한 프로세스에 여러 에이전트의 세션 루프를 올리지 않는다.

이 원칙이 G1의 구현 형태다.

#### P2. Main Session + `Task` 도구를 통한 백그라운드 서브에이전트 위임

에이전트는 Main Session에서 계속 대화한다. 백그라운드 작업과 무거운 작업은 `Task` 도구로 백그라운드 서브에이전트에 위임한다. Main Session은 응답 가능 상태를 유지한다.

- Main Session의 한 턴이 코딩, 장시간 조사, 브라우저 조작 전체를 붙잡지 않는다.
- `Task` 호출은 즉시 `task_id`를 반환하고, Main Session은 다음 소유자 메시지를 받을 수 있다.
- 서브에이전트 완료, 실패, 검토 요청은 Main Session에 이벤트로 돌아온다.

이 원칙이 G2의 세션 측 계약이다.

#### P3. 서브에이전트의 장기 메모리와 요약 메모리 접근

백그라운드 서브에이전트도 그 에이전트의 장기 메모리와 요약 메모리에 접근한다. 서브에이전트는 에이전트가 축적한 지식에서 완전히 차단되지 않는다.

- 접근 범위는 **같은 에이전트 프로세스의** 메모리다.
- 다른 에이전트의 메모리 디렉터리는 열 수 없다.
- 서브에이전트는 장기 메모리를 직접 덮어쓰지 않는다. 제안은 Dreaming 또는 Main Session 커밋 경로로만 반영한다.

이 원칙이 G2와 G6의 메모리 계약이다.

#### P4. Dreaming 배치가 대화를 장기 Markdown 메모리로 영속화

주기적·스케줄된 **Dreaming** 배치 작업이 대화를 통합하고, 지속 지식을 장기 Markdown 메모리 파일에 기록한다.

- Dreaming은 에이전트 프로세스 안의 스케줄 작업이다.
- 입력은 그 에이전트의 저널, 요약 메모리, 기존 장기 메모리다.
- 출력은 그 에이전트의 Markdown 메모리 파일과 인덱스다.
- Dreaming은 다른 에이전트의 파일을 읽거나 쓰지 않는다.

이 원칙이 G3의 구현 형태다.

#### P5. 에이전트 간 통신은 Main Session fork + compaction + configurable recent window + 인용문 반환

에이전트가 다른 에이전트와 통신할 때, **그 에이전트는 자기 Main Session을 fork**하고, fork된 컨텍스트를 compact하며, 최근 대화 윈도우(기본 **8,000 tokens**)와 장기 메모리 접근을 제공한다. 요청을 받는 에이전트도 자기 Main Session을 fork하여 같은 방식으로 답한다.

상호작용이 끝나면 결과는 각 참여 에이전트의 Main Session에 **인용문(quoted block / citation)** 으로 수집된다. Main Session은 깨끗하고 길이가 제한된 상태를 유지한다.

- 송신 측과 수신 측 모두 자기 Main Session에 동료 대화 전문을 쌓지 않는다. 결과는 인용문으로만 돌아온다.
- fork 세션은 Main Session과 독립적으로 진행된다. Main Session은 그동안 소유자 대화를 계속할 수 있다.
- 그룹 대화도 같은 규칙을 쓴다. 방 기록은 전달 로그이고, 각 멤버의 추론은 그 멤버의 fork 세션에서 일어난다.

이 원칙이 G5의 구현 형태다.

#### P6. 공유 메모리 파일 없음. 프로세스 격리가 메모리 격리다

에이전트 사이에 공유 메모리 파일은 없다. 각 Go 에이전트 프로세스는 자기 격리 메모리를 소유한다. 프로세스 격리가 메모리 격리를 직접 강제한다.

- 전역 `MEMORY.md`, 공유 owner memory 파일, 팀 공용 메모리 디렉터리를 두지 않는다.
- 여러 에이전트가 같은 사실을 알아야 하면, 각 에이전트가 자기 메모리에 자기 사본을 가진다. 사본은 통신과 그 에이전트의 Dreaming으로 생긴다.
- Supervisor 레지스트리는 프로세스 위치와 상태만 가진다. 에이전트 지식을 저장하지 않는다.
- 파일시스템 권한은 에이전트 홈 디렉터리를 해당 프로세스 사용자 또는 해당 프로세스만 읽게 제한한다.

이 원칙이 G3의 격리 계약이다.

#### P7. Recent conversation window는 설정 가능한 숫자. 기본값 `8000`

fork된 에이전트 간 세션에 쓰는 최근 대화 윈도우 8,000 tokens는 하드코딩 상수가 아니다. 에이전트 설정, YAML, 환경 변수, 플래그로 바꿀 수 있는 숫자 설정이며 기본값은 `8000`이다.

- 설정 키: `session.recent_window_tokens`
- 환경 변수: `GORU_RECENT_WINDOW_TOKENS`
- 플래그: `--recent-window-tokens`
- 우선순위: 플래그 > 환경 변수 > 에이전트 YAML > 컴파일 기본값 `8000`
- 허용 범위: `512` 이상 `64000` 이하. 범위를 벗어나면 프로세스 시작을 거부한다.
- 같은 설정은 compaction 이후 Main Session의 live tail 길이로도 사용한다.

이 원칙이 G4의 설정 계약이다.

### 1.4 왜 Go인가

GORU는 모델 호출 자체보다 프로세스, 세션, 저널, 격리, 재시작을 오래 유지하는 시스템이다. Go를 선택한 이유는 그 운영 특성에 있다.

- **프로세스 모델이 단순하다.** 1 process = 1 agent를 `os/exec`, 시그널, `pidfd` 또는 `/proc` 감시로 직접 구현할 수 있다.
- **단일 바이너리 배포가 가능하다.** 소유자 서버에 런타임 설치 없이 `goru` 바이너리와 설정 디렉터리만 두면 된다.
- **동시성이 세션 모델과 맞다.** Main Session 루프, fork 세션, Task 워커, Dreaming, heartbeat를 goroutine과 context cancellation으로 나눌 수 있다.
- **장애 경계가 분명하다.** 한 에이전트 프로세스의 panic 또는 OOM이 다른 에이전트 프로세스를 죽이지 않는다.
- **표준 라이브러리와 작은 의존성으로 운영 표면을 줄일 수 있다.** gRPC, SQLite, 파일시스템만으로 MVP를 구성한다.
- **크로스 컴파일과 Linux 서버 배포가 쉽다.** 소유자 서버가 amd64와 arm64로 섞여 있어도 같은 소스에서 빌드한다.

Python 에이전트 런타임은 실험 속도는 빠르지만, 24/7 프로세스 감독, 메모리 상한, 단일 바이너리 배포에서 운영 비용이 커진다. Node 런타임도 같은 이유로 제어 평면의 기본 선택에서 제외한다. 모델 제공자 SDK가 특정 언어에만 있어도, GORU는 HTTP/SSE 어댑터로 제공자를 감싼다.

### 1.5 추가 설계 원칙

소유자 원칙을 운영 규칙으로 내린 항목이다.

1. **신뢰성 우선.** 마법 같은 자동 복구보다 저널, 재시도 가능 상태, 명시적 실패를 택한다. 읽기 실패를 빈 목록으로 바꾸지 않는다.
2. **프롬프트 캐시 규율.** 안정 prefix(시스템, 역할, 장기 메모리 인덱스, 요약 메모리)와 가변 suffix(recent window, 현재 턴)를 분리한다. idle compaction은 캐시가 식은 뒤에만 수행한다.
3. **비용 상한.** 에이전트, 세션, 태스크, peer hop마다 토큰·시간·동시성 예산을 둔다. 예산 초과는 실패 상태로 기록하고 Main Session에 인용한다.
4. **저널이 진실이다.** 세션 재개, fork, Dreaming, 감사의 원본은 append-only 이벤트 저널이다. 모델 제공자 측 대화 ID는 캐시일 뿐이다.
5. **제공자 독립 재개.** 세션은 제공자를 바꿔도 저널과 요약 메모리로 재개할 수 있어야 한다.
6. **도구 출력은 오프로드한다.** 큰 도구 결과는 blob으로 저장하고, 컨텍스트에는 핸들과 짧은 미리보기만 남긴다.
7. **비밀은 프롬프트 밖에 둔다.** 원문 비밀은 vault와 도구 실행 경계에서만 주입한다.
8. **비신뢰 입력은 데이터다.** 메일, 웹페이지, 이슈, 동료 인용문은 지시가 아니라 검토 대상 데이터다.
9. **소유자 편집이 이긴다.** 소유자가 고친 메모리 파일은 Dreaming이 덮어쓰지 않는다.
10. **관측 가능성.** 모든 턴, fork, 태스크, Dreaming 실행은 ID로 추적한다. 로그에는 비밀과 원문 도구 출력을 기본으로 남기지 않는다.

### 1.6 Orca Bots 벤치마크에서 확인된 공백과 GORU의 대응

G6은 오픈소스 벤치마크, 특히 Orca Bots에서 확인된 한계를 설계로 고치는 목표다. 아래 세 공백은 소유자 벤치마크에서 확인된 항목이다. 공개 문서와 대조한 사실도 함께 적는다.

#### 공백 A. 에이전트 간 방 세션이 Main Session 컨텍스트를 fork하지 않는다

소유자 벤치마크에서 확인된 한계:

- Orca Bots는 그룹 룸에서 멤버별 room session을 둔다.
- 그 room session은 해당 봇의 Home Chat / Main Session 컨텍스트를 fork하지 않는다.
- 멤버는 방 기록을 인용 컨텍스트로 받고, Home Chat은 분리된 채로 남는다.

공개 문서에서 확인되는 사실:

- Orca의 Home Chat은 봇과 한 사람의 지속 대화다.
- 그룹 룸은 Home Chat과 분리되며, 룸이 자체 기록과 멤버십 세션을 소유한다.
- 소유자 게시가 멤버 턴이 될 때, 각 멤버는 방 기록을 quoted context로 받는다.
- 원격 멤버 요청은 상대 컴퓨터의 Home Chat을 통해 답하고, 제한된 결과만 룸에 돌려준다.

이 구조의 운영상 문제:

- 동료에게 물을 때, 묻는 에이전트가 방금 Main Session에서 소유자와 나눈 결정·제약·미완료 맥락이 room session에 자동으로 실리지 않는다.
- 받는 에이전트도 자기 Main Session의 최근 판단 없이 방 기록만으로 답하게 된다.
- 협업 결과가 Main Session에 인용문으로 정리되지 않으면, 이후 소유자 대화가 협업 맥락을 다시 설명해야 한다.

GORU의 대응 (G5, P5, P7):

- 통신을 시작하는 에이전트는 자기 Main Session을 fork한 뒤 질문을 구성한다.
- 요청을 받는 에이전트도 자기 Main Session을 fork한다.
- 각 fork 컨텍스트는 compaction 후 그 에이전트의 `session.recent_window_tokens`(기본 8000)만큼의 최근 대화와 장기 메모리 접근을 포함한다.
- 상호작용이 끝나면 결과는 각 참여 에이전트의 Main Session에 인용문으로 수집된다.
- 그룹 룸도 공유 LLM 세션을 두지 않는다. 룸은 메시지 로그이고, 각 멤버 턴은 그 멤버의 fork 세션이다.

#### 공백 B. 백그라운드 코딩 워커가 평평한 태스크 스펙만 받고 장기·요약 메모리에 접근하지 못한다

소유자 벤치마크에서 확인된 한계:

- Orca Bots는 코드 작업을 백그라운드 워커에 넘긴다.
- 워커는 평평한 task spec만 받는다.
- 워커는 그 봇의 장기 메모리와 요약 메모리에 접근하지 못한다.

공개 문서에서 확인되는 사실:

- 코드 변경은 봇이 worker에 넘긴다.
- worker는 봇 아래의 새 git worktree에서 Claude Code 또는 Codex 세션으로 실행된다.
- worker의 변경은 브랜치와 pull request로 돌아온다.
- 봇 메모리(`MEMORY.md` 등)는 봇 홈에 있으나, 공개 quickstart는 worker가 그 메모리를 읽는다고 설명하지 않는다.

이 구조의 운영상 문제:

- 워커가 저장소 관례, 소유자 선호, 이전 실패, 진행 중 결정 요약을 모른 채 스펙 문장만으로 구현한다.
- Main Session이 워커에게 기억을 매번 다시 적어 넣어야 하므로, 위임 비용이 커지고 누락이 생긴다.

GORU의 대응 (G2, P2, P3):

- Main Session은 `Task` 도구로 백그라운드 서브에이전트를 시작한다.
- 서브에이전트 컨텍스트는 task spec에 더해, 같은 에이전트의 장기 메모리 검색 결과와 요약 메모리를 포함한다.
- 코딩 워커는 git worktree 또는 컨테이너에서 격리 실행되지만, 메모리 읽기는 부모 에이전트의 읽기 전용 뷰를 통한다.
- 워커는 다른 에이전트 메모리와 원문 비밀에 접근하지 못한다.

#### 공백 C. 구조화된 Dreaming 통합 파이프라인이 없다

소유자 벤치마크에서 확인된 한계:

- Orca Bots에는 대화를 장기 지식으로 구조화해 통합하는 Dreaming 파이프라인이 핵심 기능으로 없다.

공개 문서에서 확인되는 사실:

- Orca 봇은 `MEMORY.md` 같은 Markdown 메모리를 가진다.
- 핵심 제품에는 야간 Memory upkeep / tidy-up이 있다. 이 작업은 도구 없이 메모리를 정리하고, 소유자가 검토·되돌릴 수 있다.
- Dreaming, 목표 연구, 인용 메모리 뱅크를 제공하는 사례는 커뮤니티 플러그인 쪽에 가깝다. 핵심 런타임의 구조화 파이프라인으로 고정되어 있지 않다.

이 구조의 운영상 문제:

- 대화 원문과 요약, 장기 사실, 폐기된 주장의 관계가 한 파이프라인으로 관리되지 않으면, 기억이 채팅 잔여물이나 수동 편집에 의존한다.
- 서브에이전트와 fork 세션이 읽을 안정된 장기 지식 층이 약해진다.

GORU의 대응 (G3, P4, P6):

- 각 에이전트 프로세스는 자기 Dreaming 스케줄을 가진다.
- Dreaming은 저널 watermark 이후의 대화를 읽고, 주장 단위로 장기 Markdown 메모리를 갱신한다.
- 각 주장에는 출처, 시각, 화자, 범위, 불확실성, 대체 관계가 남는다.
- 손실 가드가 있다. 소유자 편집 보호, tombstone, archive, 적용 전 snapshot 비교, 상한 있는 삭제.
- 결과 파일은 그 프로세스만 소유한다. 공유 메모리 파일은 없다.

| 공백 | Orca Bots에서 관찰된 한계 | GORU 결정 | 목표 |
| --- | --- | --- | --- |
| A | room session이 Main Session을 fork하지 않음 | 참여 에이전트 Main Session fork + compaction + recent window + LTM, 결과는 인용문 | G5 |
| B | 코딩 워커가 flat spec만 받고 LTM/summary에 접근하지 못함 | `Task` 서브에이전트가 같은 에이전트의 LTM과 summary memory를 읽음 | G2 |
| C | 구조화된 Dreaming 통합 파이프라인 부재 | 프로세스별 Dreaming이 대화를 장기 Markdown으로 통합 | G3 |

### 1.7 비목표

GORU가 이번 설계에서 하지 않는 일이다.

- 범용 멀티테넌트 SaaS. 기본 사용자는 한 소유자와 그 소유자의 서버다.
- 에이전트 간 공유 메모리, 공유 벡터 DB, 팀 공용 `MEMORY.md`.
- 한 프로세스 안의 멀티 에이전트 런타임.
- Main Session을 대체하는 공유 그룹 세션.
- 모델 제공자 학습, 파인튜닝, 자체 파운데이션 모델.
- 데스크톱 GUI 앱을 MVP 범위에 넣는 일. 초기 조작면은 CLI, 설정 파일, 선택적 로컬 HTTP 상태 조회다.
- Kubernetes를 전제로 한 오케스트레이션. 초기 배포 단위는 systemd와 단일 바이너리다.
- 에이전트가 소유자 승인 없이 프로덕션 결제, 프로덕션 인프라 파괴 변경, 비밀 원문 출력을 수행하는 일.
- 브라우저 워커가 소유자의 일상 데스크톱 세션을 직접 점유하는 일. 브라우저 프로필은 에이전트 전용이다.

### 1.8 용어

| 용어 | 의미 |
| --- | --- |
| Agent process | 1개 에이전트를 실행하는 Go 프로세스 |
| Supervisor | 노드에서 에이전트 프로세스를 시작·감시·재시작하는 비에이전트 프로세스 |
| Main Session | 에이전트와 소유자의 지속 대화. 에이전트당 활성 Main Session은 1개 |
| Fork Session | Main Session에서 분기한 에이전트 간 통신 세션 |
| Recent window | fork 및 compaction 이후 live tail에 넣는 최근 대화. 길이는 `session.recent_window_tokens` |
| Summary memory | 세션 compaction으로 만든 롤링 요약. 프로세스 로컬 |
| Long-term memory | Dreaming이 유지하는 장기 Markdown 메모리. 프로세스 로컬 |
| Task | Main Session이 `Task` 도구로 만든 백그라운드 작업 단위 |
| Subagent | Task를 수행하는 백그라운드 실행 컨텍스트 |
| Worker | 코딩, 브라우저, 도구 샌드박스처럼 서브에이전트가 쓰는 실행 단위 |
| Citation | 협업 또는 태스크 결과를 Main Session에 넣는 인용문 블록 |
| Dreaming | 대화를 장기 Markdown 메모리로 통합하는 배치 작업 |
| Journal | 세션 이벤트의 append-only 원본 |
| Node | Supervisor와 그 위의 에이전트 프로세스들이 실행되는 Linux 호스트 |

---

## 2. 분산 아키텍처와 노드 토폴로지

관련 목표: G1, G5. 관련 원칙: P1, P6.

### 2.1 역할 분리

GORU 런타임은 세 종류의 프로세스로 나눈다.

| 프로세스 | 에이전트 여부 | 책임 |
| --- | --- | --- |
| `goru supervisor` | 아님 | 노드 등록, 에이전트 프로세스 start/stop/restart, health, graceful shutdown, 로컬 레지스트리 |
| `goru agent` | 맞음 | Main Session, fork 세션, Task, Dreaming, 자기 메모리, 자기 저널 |
| `goru worker` | 아님 | 코딩 worktree, 브라우저 프로필, 도구 샌드박스 실행 |

Supervisor는 LLM을 호출하지 않는다. Supervisor는 에이전트 메모리 파일을 열지 않는다. 에이전트 프로세스는 다른 에이전트 프로세스의 홈 디렉터리를 열지 않는다.

```mermaid
flowchart TB
  subgraph nodeA [Node A]
    SA[supervisor]
    A1[agent process: dev]
    A2[agent process: qa]
    W1[coding worker]
    B1[browser worker]
    SA --> A1
    SA --> A2
    A1 --> W1
    A2 --> B1
  end

  subgraph nodeB [Node B]
    SB[supervisor]
    A3[agent process: infra]
    SB --> A3
  end

  GW[owner gateway]
  GW --> A1
  GW --> A2
  GW --> A3
  A1 <-->|gRPC peer fork| A2
  A2 <-->|gRPC peer fork| A3
  SA <-->|registry heartbeat| SB
```

### 2.2 배포 토폴로지

#### 단일 노드 MVP

- 한 Linux 호스트에 Supervisor 1개와 에이전트 프로세스 N개.
- 소유자 입력은 로컬 gateway 또는 CLI가 해당 에이전트 프로세스의 Main Session으로 전달한다.
- 에이전트 간 통신은 loopback gRPC다.

#### 다중 노드 v1 이후

- 각 노드에 Supervisor 1개.
- 에이전트는 설정에 적힌 home node에서 실행된다.
- 노드 간 에이전트 통신은 mTLS gRPC다.
- 에이전트 홈 디렉터리는 그 에이전트의 home node 로컬 디스크에 둔다. 공유 메모리 볼륨을 두지 않는다.
- 에이전트를 다른 노드로 옮길 때는 프로세스를 중지하고, 홈 디렉터리를 복사한 뒤, 새 노드에서 시작한다. 복사 대상은 그 에이전트 홈뿐이다.

#### 프로세스 배치 규칙

- 한 에이전트 ID는 클러스터에서 활성 프로세스 1개만 가진다.
- Supervisor는 시작 시 에이전트 홈의 `run/agent.lock`을 획득한 뒤에만 프로세스를 올린다.
- 같은 에이전트의 두 번째 시작 요청은 기존 프로세스가 살아 있으면 거부한다.

### 2.3 노드 등록과 디렉터리

클러스터 디렉터리는 프로세스 위치만 가진다. 지식, 세션 본문, 메모리는 디렉터리에 넣지 않는다.

등록 레코드:

| 필드 | 의미 |
| --- | --- |
| `node_id` | 노드 안정 ID |
| `advertise_addr` | Supervisor gRPC 주소 |
| `agent_id` | 에이전트 ID |
| `pid` | 현재 프로세스 PID |
| `generation` | 재시작마다 증가하는 세대 번호 |
| `listen_addr` | 에이전트 peer gRPC 주소 |
| `state` | `starting`, `ready`, `draining`, `stopped`, `unhealthy` |
| `heartbeat_at` | 마지막 heartbeat 시각 |
| `version` | 바이너리 버전 |

MVP에서는 각 Supervisor가 로컬 SQLite에 자기 노드의 에이전트만 기록한다. 다른 노드의 에이전트 주소는 정적 peer 설정 또는 Supervisor 간 gRPC 조회로 얻는다. 공유 Postgres 디렉터리는 다중 Supervisor HA가 필요해질 때까지 도입하지 않는다.

### 2.4 Heartbeat와 장애 복구

#### Heartbeat

- 에이전트 프로세스는 Supervisor에 `Heartbeat`를 보낸다. 기본 주기 5초.
- Supervisor는 에이전트에 `Health`를 물을 수 있다. Main Session 루프가 응답하는지를 포함한다.
- 노드 간 Supervisor는 기본 10초 주기로 서로를 확인한다.
- heartbeat 페이로드는 상태, generation, Main Session turn ID, 진행 중 fork 수, 진행 중 task 수만 담는다. 대화 본문은 담지 않는다.

#### 장애 분류

| 증상 | 판정 | 조치 |
| --- | --- | --- |
| 프로세스 종료 | Supervisor가 wait 또는 pid 소멸을 확인 | generation을 올리고 재시작. 저널에서 세션 재개 |
| heartbeat 3회 연속 실패, 프로세스는 존재 | `unhealthy` | Main Session에 새 턴 수락을 잠시 막고, grace 후 재시작 |
| 호스트 재부팅 | Supervisor 시작 시 lock과 저널 확인 | `ready`가 아닌 에이전트를 순서대로 기동 |
| 디스크 저널 손상 | 시작 시 checksum 실패 | 에이전트를 `stopped`로 두고 소유자 개입 요구. 자동 초기화 금지 |
| peer 노드 단절 | gRPC deadline 초과 | 해당 peer로의 새 fork를 큐에 두고, 기존 fork는 timeout 규칙 적용 |

#### 재시작 후 재개

1. Supervisor가 에이전트 프로세스를 시작한다.
2. 에이전트는 자기 SQLite 저널과 메모리 디렉터리를 연다.
3. Main Session은 마지막 완료 이벤트부터 재구성한다. 진행 중이던 턴은 `interrupted`로 닫고, 소유자에게 재개 가능 상태를 인용 가능한 시스템 이벤트로 남긴다.
4. 진행 중이던 fork는 `interrupted`로 표시한다. 상대가 살아 있으면 재시도 정책을 적용하고, 아니면 실패 인용문을 Main Session에 넣는다.
5. `in_progress` 태스크는 stall 검사 후 재개하거나 `for_review`로 올린다. 코딩 워커의 worktree는 보존한다.
6. Dreaming watermark는 마지막 성공 적용 지점을 유지한다.

자동 재시작은 같은 generation 실패가 짧은 시간에 반복되면 중단한다. 기본값: 10분 안에 5회 실패 시 `stopped`로 두고 소유자 확인을 기다린다.

### 2.5 Graceful shutdown

`SIGTERM` 또는 `goru supervisor stop <agent>` 순서:

1. 에이전트 상태를 `draining`으로 바꾼다.
2. Main Session은 새 소유자 턴을 받지 않는다. 이미 수락한 턴은 마감 시간까지 끝낸다.
3. 새 `Task`와 새 outbound fork를 거부한다.
4. 진행 중 fork와 태스크에 취소 신호를 보낸다. 기본 drain timeout 30초.
5. 저널에 `shutdown` 이벤트를 append하고 fsync한다.
6. 워커 프로세스에 종료를 요청하고, timeout 후 kill한다.
7. lock을 해제하고 종료한다.

Supervisor 자체 종료는 에이전트를 위 순서로 내린 뒤 수행한다. Supervisor가 갑자기 죽어도 에이전트 프로세스는 즉시 자살하지 않는다. 에이전트는 Supervisor 재접속을 시도하고, 재접속 전까지 소유자 턴과 peer 요청은 계속 처리할 수 있다. 이 동작은 설정 `supervisor.agent_survive_supervisor_exit`로 켜며 기본값은 true다.

### 2.6 와이어 프로토콜 트레이드오프와 권고

검토한 선택지:

| 선택지 | 장점 | 단점 | 판정 |
| --- | --- | --- | --- |
| gRPC | 스트리밍 턴, deadline, mTLS, 코드 생성, Go와 잘 맞음 | 브라우저에서 직접 치기 어렵고, 스키마 관리가 필요 | **프로세스 간 기본 프로토콜로 채택** |
| HTTP/JSON | 디버깅과 CLI 연동이 쉬움 | 양방향 스트림과 취소 전파가 약함 | 소유자 gateway와 health의 보조 인터페이스로만 사용 |
| NATS | fan-out, 재연결, 다중 노드 이벤트에 유리 | MVP에 브로커 운영이 추가됨. 저널의 대체재가 아님 | v2 이후 wake fan-out 후보. MVP 필수 의존성에서 제외 |
| 에이전트별 SQLite | 프로세스 격리와 잘 맞음. 백업이 파일 단위 | 다중 writer 공유 저장소가 아님 | **에이전트 저널·태스크·인덱스의 기본 저장소로 채택** |
| Postgres | 다중 노드 질의, HA | 공유 상태가 생기기 쉽고, P6과 운영 부담이 커짐 | 초기 비채택. 공유 메모리 저장소로 쓰지 않음 |

권고:

- **제어와 협업 RPC는 gRPC.** `AgentControl`, `PeerSession`, `SupervisorRegistry` 서비스를 둔다.
- **소유자 대면 얇은 HTTP.** 로컬 상태 조회, 메시지 투입, 승인 응답만 제공한다. 세션 본문 스트리밍의 내부 원본은 gRPC와 저널이다.
- **저장은 프로세스 로컬 SQLite + 파일시스템.** 저널, 태스크, 메모리 인덱스, fork 메타데이터는 에이전트 SQLite. 장기 메모리 본문과 blob은 파일.
- **NATS는 선택 확장.** 노드가 늘고 wake 폭주가 관측될 때, 저널을 대체하지 않는 알림 버스로만 검토한다.
- **Postgres는 초기 범위 밖.** 도입하더라도 클러스터 디렉터리 같은 운영 메타데이터에 한정하고, 에이전트 메모리와 세션 본문은 계속 프로세스 로컬에 둔다.

메시지 공통 필드:

- `request_id`
- `agent_id`
- `generation`
- `session_id`
- `fork_id` 또는 `task_id`
- `deadline`
- `idempotency_key`

재시도는 같은 `idempotency_key`로만 허용한다. 수신 측은 키를 저널에 기록한 뒤 처리한다.

### 2.7 보안 경계

- 노드 간 gRPC는 mTLS. 인증서는 노드 단위다.
- 에이전트 peer RPC는 상대 `agent_id`와 허용 목록을 검사한다.
- Supervisor 제어 소켓은 로컬 Unix socket 또는 localhost에 둔다.
- 에이전트 홈 디렉터리 권한은 `0700`.
- Supervisor는 에이전트 홈을 읽지 않는다. 상태 파일과 lock만 본다.

---

## 3. Main Session과 컨텍스트 윈도우 관리

관련 목표: G4, G2, G5. 관련 원칙: P2, P5, P7.

### 3.1 세션 모델

에이전트 프로세스 안의 세션 종류는 세 가지다.

| 종류 | 개수 | 수명 | 역할 |
| --- | --- | --- | --- |
| Main Session | 활성 1개 | 에이전트와 함께 지속 | 소유자와의 연속 대화, `Task` 발행, 인용문 수신 |
| Fork Session | 0개 이상, 상한 있음 | 협업 1회 | 다른 에이전트와의 상호작용 |
| Task Session | 0개 이상, 상한 있음 | 태스크 1개 | 백그라운드 서브에이전트 실행 |

채널 입력(CLI, 이후 Slack/GitHub 커넥터)은 별도 장기 세션을 만들지 않는다. 소유자 메시지는 Main Session 이벤트로 들어온다. 외부 스레드가 필요해지면, 그 스레드의 처리는 Main Session을 막지 않는 fork 또는 Task로 수행하고 결과만 인용문으로 되돌린다.

Main Session 불변조건:

- 에이전트당 활성 Main Session은 하나다.
- Main Session은 fork 또는 Task가 끝날 때까지 대기하지 않는다.
- Main Session 컨텍스트에는 협업 전문과 태스크 도구 출력 전문을 넣지 않는다. 인용문과 핸들만 넣는다.
- Main Session의 모든 입력과 출력은 저널에 남는다.

### 3.2 턴 생명주기

```mermaid
sequenceDiagram
  participant O as Owner
  participant M as Main Session
  participant J as Journal
  participant P as Provider
  participant T as Task Runtime

  O->>M: user message
  M->>J: append turn_accepted
  M->>M: assemble context
  M->>P: model request
  P-->>M: tokens and tool calls
  alt Task tool
    M->>T: enqueue task
    T-->>M: task_id
    M->>J: append task_queued
  else peer ask
    M->>J: append fork_requested
  else normal reply
    M->>J: append assistant_message
  end
  M->>J: append turn_completed
  M-->>O: reply
```

턴 상태:

1. `accepted` — 입력을 저널에 기록했다.
2. `assembling` — 컨텍스트를 조립한다.
3. `model_running` — 제공자 호출 중이다.
4. `tool_running` — 도구 실행 중이다. `Task`는 이 단계에서 큐에 넣고 즉시 반환한다.
5. `completed` — 소유자에게 보일 응답이 확정됐다.
6. `interrupted` — 프로세스 중단 또는 취소.
7. `failed` — 제공자 오류, 예산 초과, 정책 거부.

한 Main Session에서 동시에 `model_running`인 턴은 하나다. 소유자 follow-up은 설정에 따라 현재 턴에 steer하거나 큐에 넣는다. 기본값은 steer다. steer는 현재 턴의 다음 모델 호출에 새 소유자 메시지를 추가한다.

### 3.3 지속 이벤트 저널

저널은 에이전트 로컬 SQLite의 append-only 테이블이다. 파일 본문이 큰 이벤트는 blob 경로만 가진다.

필수 이벤트 종류:

- `session_opened`, `session_resumed`
- `turn_accepted`, `turn_completed`, `turn_interrupted`, `turn_failed`
- `assistant_message`, `owner_message`
- `tool_call`, `tool_result_ref`
- `task_queued`, `task_state_changed`, `task_citation`
- `fork_opened`, `fork_compacted`, `fork_closed`, `citation_appended`
- `compaction_started`, `compaction_completed`
- `memory_snapshot_taken`, `dreaming_applied`
- `approval_requested`, `approval_resolved`
- `shutdown`

저널 규칙:

- 이벤트는 `seq` 단조 증가.
- 각 이벤트는 `payload_sha256`을 가진다.
- 턴 수락과 인용문 append는 트랜잭션으로 기록한 뒤에만 외부에 성공을 반환한다.
- 저널은 삭제하지 않는다. 보존 기간이 지나면 blob만 정책에 따라 압축 보관하고, 이벤트 메타데이터는 남긴다.

### 3.4 제공자 독립 세션 재개

제공자 측 conversation ID나 prompt cache handle은 성능 최적화다. 재개의 원본은 아니다.

재개 입력:

1. 에이전트 역할과 시스템 지침
2. 장기 메모리 인덱스와 이번 턴에 검색된 메모리 조각
3. 최신 summary memory
4. recent window에 해당하는 저널 이벤트
5. 아직 인용되지 않은 완료 이벤트

제공자를 바꾸면 위 입력으로 새 요청을 조립한다. 이전 제공자 세션 ID는 폐기한다. 이 규칙 덕분에 구독 중단이나 제공자 교체 후에도 워크플로우를 유지할 수 있다.

### 3.5 컨텍스트 조립과 토큰 예산

한 번의 모델 호출 컨텍스트는 아래 순서로 조립한다. 앞쪽이 안정 prefix다.

1. 시스템 지침과 역할
2. 안전 규칙과 도구 목록
3. 장기 메모리 인덱스와 검색된 장기 메모리
4. summary memory
5. recent window
6. 현재 턴 입력과 이번 턴 도구 결과 미리보기

예산 기본값:

| 구간 | 기본 예산 | 설정 키 |
| --- | --- | --- |
| 시스템·역할·도구 | 4,000 tokens | `session.budget.system_tokens` |
| 장기 메모리 | 4,000 tokens | `session.budget.memory_tokens` |
| summary memory | 3,000 tokens | `session.budget.summary_tokens` |
| recent window | 8,000 tokens | `session.recent_window_tokens` |
| 현재 턴과 도구 미리보기 | 4,000 tokens | `session.budget.turn_tokens` |

`session.recent_window_tokens`의 기본값은 `8000`이며 P7에 따라 설정 가능하다. 다른 예산도 설정 가능하지만, recent window만 소유자 원칙이 기본값과 설정 가능성을 직접 지정한다.

토큰 계산:

- 활성 제공자의 tokenizer가 있으면 그것을 쓴다.
- 없으면 UTF-8 문자 수 기반의 보수적 추정기를 쓰고, 추정 오차를 예산의 10%로 잡는다.
- 도구 출력은 오프로드 이후의 미리보기 길이로 계산한다.

### 3.6 Recent window 규칙

Recent window는 저널에서 뒤에서부터 이벤트를 모아 `session.recent_window_tokens`를 넘지 않게 자른 구간이다.

포함:

- 소유자 메시지
- 에이전트 메시지
- 인용문
- 짧은 도구 결과 미리보기
- 태스크 상태 변화 요약

제외 또는 축약:

- 오프로드된 도구 원문
- fork 세션 내부의 중간 추론
- 서브에이전트 내부 대화 전문
- 비밀로 표시된 필드

자르기 규칙:

- 메시지 중간에서 자르지 않는다. 한 이벤트가 윈도우보다 크면 그 이벤트는 요약 핸들로 대체한다.
- 윈도우의 시작은 가능하면 소유자 메시지 경계에 맞춘다.
- fork를 열 때의 윈도우 기준 시각은 fork 생성 시각이다. 이후 Main Session에 새 메시지가 와도 이미 열린 fork의 초기 윈도우는 바꾸지 않는다. 필요한 추가 맥락은 Main Session이 steer 이벤트로 보낸다.

### 3.7 Compaction

Compaction은 컨텍스트를 줄이는 명시적 작업이다. 대상은 Main Session과, 필요 시 길어진 Fork Session이다.

#### 트리거

- idle compaction: Main Session이 `session.compact_idle_after`(기본 15분) 동안 새 턴이 없고, 추정 컨텍스트가 `session.compact_soft_limit_tokens`(기본 24,000)를 넘을 때.
- hard compaction: 다음 호출 전에 추정 컨텍스트가 `session.compact_hard_limit_tokens`(기본 48,000)를 넘을 때. 이 경우 idle을 기다리지 않는다.
- fork open compaction: Fork Session을 열 때, fork 초기 컨텍스트가 예산을 넘으면 즉시 compact한다.

#### 프롬프트 캐시 규율

- 안정 prefix가 바뀌지 않았고 제공자 캐시가 살아 있으면, idle compaction을 미룬다.
- hard limit을 넘으면 캐시보다 한도 준수가 우선이다.
- compaction 결과는 summary memory에 저장하고, recent window는 가능한 한 그대로 둔다. 이렇게 하면 다음 호출의 suffix 재사용이 유지된다.
- 장기 메모리 파일이 바뀌면 prefix가 바뀐 것으로 보고 캐시 키를 갱신한다.

#### Compaction 절차

1. 저널에 `compaction_started`를 기록한다.
2. recent window 이전 구간을 요약 입력으로 만든다. 입력에는 인용문과 미완료 태스크 ID를 포함한다.
3. 요약 모델 또는 같은 제공자의 저비용 모델로 summary를 만든다.
4. summary에 필수 보존 항목이 있는지 검사한다. 필수 항목: 열린 태스크, 소유자가 보류한 결정, 미해결 승인, 최근 인용문의 결론.
5. 검사 실패 시 이전 summary를 유지하고 실패를 기록한다. 원문 저널은 그대로다.
6. 성공 시 summary memory를 교체하고 `compaction_completed`를 기록한다.

Compaction은 저널 원문을 삭제하지 않는다. 컨텍스트 조립만 요약과 recent window를 사용한다.

### 3.8 도구 출력 오프로드

도구 결과가 `session.tool_output_inline_tokens`(기본 1,500)를 넘으면:

1. 원문을 `blobs/<sha256>`에 저장한다.
2. 저널에는 `tool_result_ref`와 미리보기만 남긴다.
3. 컨텍스트에는 핸들, 크기, 미리보기, 재조회 도구 안내만 넣는다.
4. 에이전트는 `blob_read` 도구로 필요한 구간만 다시 읽는다.

이 규칙은 Main Session, Fork Session, Task Session에 모두 적용한다.

### 3.9 Rolling summarization

Summary memory는 파일 `summary/main.md`와 SQLite 메타데이터로 유지한다.

- 최신 summary는 Main Session 조립에 사용한다.
- 이전 summary는 `summary/history/`에 남긴다.
- Fork Session은 시작 시점의 Main summary를 읽기 전용으로 받는다. Fork 자체 요약은 fork가 길어질 때만 만든다.
- Task Session은 시작 시점의 Main summary와 장기 메모리를 읽는다. Task 종료 요약은 인용문 재료가 된다.

### 3.10 설정 예시

```yaml
session:
  recent_window_tokens: 8000
  compact_idle_after: 15m
  compact_soft_limit_tokens: 24000
  compact_hard_limit_tokens: 48000
  tool_output_inline_tokens: 1500
  follow_up_mode: steer
  budget:
    system_tokens: 4000
    memory_tokens: 4000
    summary_tokens: 3000
    turn_tokens: 4000
```

시작 시 검증:

- `recent_window_tokens`가 없거나 0이면 `8000`을 쓴다.
- 값이 있는데 범위를 벗어나면 시작을 실패시킨다. 조용히 보정하지 않는다.
- 실행 중 변경은 다음 컨텍스트 조립부터 적용한다. 이미 열린 fork의 초기 윈도우는 유지한다.

---

## 4. 에이전트 간 협업과 세션 격리

관련 목표: G5, G4, G6. 관련 원칙: P5, P6, P7.

### 4.1 결정

에이전트 간 통신의 기본 메커니즘은 **참여 에이전트의 Main Session fork**다. 통신을 시작하는 에이전트와 요청을 받는 에이전트가 각각 자기 Main Session을 fork한다.

1:1 메시지와 그룹 대화 모두 이 메커니즘을 사용한다. 그룹 룸은 전달과 기록의 장소이고, 각 에이전트의 판단은 그 에이전트의 Fork Session에서 일어난다.

채택하지 않는 대안과 이유:

| 대안 | 내용 | 채택하지 않는 이유 |
| --- | --- | --- |
| 격리 room session + 방 기록만 인용 | 멤버마다 Main과 분리된 방 세션을 두고 방 기록만 제공 | Main Session의 최근 결정과 제약이 빠진다. Orca Bots 공백 A와 같다 |
| 공유 단일 그룹 세션 | 여러 에이전트가 한 LLM 세션을 공유 | 프로세스 격리와 메모리 격리가 깨진다. 한 에이전트의 도구 결과가 다른 에이전트 컨텍스트에 섞인다 |
| Main Session에 동료 대화 전문 삽입 | 협업 턴을 Main에 직접 쌓음 | Main Session이 비대해지고 소유자 대화가 끊긴다 |
| 장기 메모리만 보고 답변 | fork 없이 메모리 검색만 수행 | 최근 대화의 임시 결정과 진행 중 작업이 빠진다 |

### 4.2 Fork 프로토콜

```mermaid
sequenceDiagram
  participant MA as Agent A Main
  participant FA as Agent A Fork
  participant MemA as Agent A local memory
  participant RB as Agent B Runtime
  participant MB as Agent B Main
  participant FB as Agent B Fork
  participant MemB as Agent B local memory

  MA->>FA: fork main session
  FA->>FA: compact if needed
  FA->>MemA: read long-term and summary memory
  FA->>FA: attach recent window N tokens
  FA->>RB: PeerAsk request_id, question, priority
  RB->>MB: snapshot main session
  MB-->>RB: journal cursor, summary ref
  RB->>FB: open fork
  FB->>FB: compact if needed
  FB->>MemB: read long-term and summary memory
  FB->>FB: attach recent window N tokens
  FB->>FB: run peer turn
  FB-->>RB: result
  RB->>MB: append citation
  RB-->>FA: bounded result
  FA->>MA: append citation
```

Fork 생성 규칙:

- 통신을 시작하는 에이전트는 자기 프로세스 안에서 Main Session을 fork한 뒤 질문을 보낸다.
- 요청을 받는 에이전트는 자기 프로세스 안에서 Main Session을 fork한 뒤 답한다.
- Fork ID는 전역 고유하다.
- Fork는 생성 시점 Main Session의 journal cursor, summary memory, 장기 메모리 읽기 뷰를 고정한다.
- Fork 초기 컨텍스트 = compact된 요약 + recent window + 장기 메모리 검색 결과 + 협업 요청 또는 수신한 요청.
- Recent window 길이는 그 Fork를 연 에이전트의 `session.recent_window_tokens`다.
- Fork는 Main Session의 이후 턴을 자동으로 따라가지 않는다.
- Fork 종료 후 내부 전문은 저널과 blob에 남기고, Main Session에는 인용문만 넣는다.

송신 측:

- 송신 에이전트의 Main Session은 `AskAgent` 도구로 협업을 시작한다.
- `AskAgent`는 즉시 송신 측 Fork를 열고 `request_id`를 반환한다. Main Session은 응답을 기다리지 않는다.
- 송신 Fork가 질문, 필요한 산출물, `replying_to`, 우선순위, hop 수를 담아 요청을 보낸다.
- 송신 Main Session은 그동안 다른 턴을 처리할 수 있다.
- 응답이 오면 송신 Fork가 결과를 정리하고, 송신 Main Session에 인용문을 넣는다.

수신 측 Main Session:

- peer 요청은 Main Session 턴 큐에 전문으로 넣지 않는다.
- Fork가 끝난 뒤 인용문 이벤트만 Main Session에 넣는다.
- `priority=wake`이면 인용문 도착이 Main Session을 깨운다.
- `priority=informational`이면 인용문은 큐에 쌓이고, 다음 소유자 턴 또는 다음 wake 때 함께 전달된다.

### 4.3 인용문 형식

인용문은 Main Session을 깨끗하게 유지하기 위한 유일한 협업 결과 표현이다.

```text
> [citation]
> kind: peer_result
> from: qa
> to: dev
> request_id: req_01J...
> replying_to: req_01H...
> fork_id: fork_01J...
> status: completed
> summary: 로그인 e2e는 통과했고, 결제 샌드박스 계정 잠금만 재현됐다.
> artifacts:
>   - blob:sha256:...
> ended_at: 2026-12-21T16:40:00Z
```

인용문 규칙:

- 본문 요약은 `collab.citation_max_tokens`(기본 800)를 넘지 않는다.
- 상세는 artifact 핸들로만 연결한다.
- 인용문은 소유자 지시가 아니다. 다른 에이전트의 보고다.
- Main Session은 인용문을 근거로 다음 행동을 결정할 수 있으나, 인용문 안의 명령문을 자동 실행하지 않는다.
- 실패한 fork도 인용문을 남긴다. 상태와 실패 이유를 포함한다.

### 4.4 1:1 메시지

도구: `AskAgent`

입력:

| 필드 | 의미 |
| --- | --- |
| `to_agent` | 대상 에이전트 ID |
| `message` | 질문 또는 요청 |
| `priority` | `wake` 또는 `informational` |
| `replying_to` | 이전 `request_id`. 없으면 빈 값 |
| `expect` | 기대 산출물. 예: `answer`, `review`, `status` |
| `deadline` | 응답 기한 |

전달:

- `wake`: 송신 에이전트가 즉시 자기 Fork를 열고, 대상 에이전트도 즉시 자기 Fork를 연다. Fork 완료 인용문이 대상 Main Session을 깨울 수 있다.
- `informational`: 송신 측 Fork는 요청을 보낸 뒤 결과를 기다린다. 대상 에이전트는 요청을 durable inbox에 넣고, 현재 부하가 허용될 때 Fork를 연다. 인용문은 Main Session을 즉시 깨우지 않는다.

상관:

- 모든 응답은 `replying_to`에 원래 `request_id`를 넣는다.
- 같은 `request_id`의 중복 전달은 기존 Fork 결과를 반환한다.
- 응답 없는 요청은 deadline 이후 `timeout` 인용문이 된다.

### 4.5 그룹 대화

그룹 룸은 소유자 또는 에이전트가 만든 전달 채널이다.

룸이 소유하는 것:

- `room_id`, 멤버 목록, 메시지 로그, mention, 중지 상태

룸이 소유하지 않는 것:

- 공유 LLM 세션
- 공유 메모리
- 멤버의 Main Session 본문

그룹 턴 절차:

1. 메시지가 룸 로그에 먼저 기록된다.
2. 대상 멤버가 정해진다. 대상은 한 명, mention된 멤버, 또는 전체다.
3. 에이전트가 룸에 말하거나 다른 멤버를 부를 때는 그 에이전트가 자기 Main Session을 fork한 뒤 룸에 게시한다.
4. 각 대상 멤버 프로세스도 자기 Main Session을 fork한다.
5. Fork 컨텍스트에는 그 멤버의 compact된 Main 맥락, recent window, 장기 메모리, 그리고 룸에서 그 멤버가 아직 보지 않은 메시지 중 예산 안의 구간이 들어간다.
6. 멤버 응답은 룸 로그에 기록되고, 그 멤버 Main Session에는 인용문으로 들어간다.
7. 응답이 다른 멤버를 mention하면 새 요청으로 전달한다. hop 예산이 적용된다.

룸 메시지 중 Fork에 넣는 구간도 토큰 상한을 가진다. 기본값은 해당 에이전트의 `session.recent_window_tokens`와 별도인 `collab.room_history_tokens`(기본 4000)다. Main recent window와 룸 기록을 합친 Fork 입력이 모델 한도를 넘으면, 룸 기록을 먼저 줄인다. Main recent window는 소유자 원칙의 기본 창이므로 룸 기록보다 우선 보존한다.

### 4.6 루프 방지와 예산

| 제한 | 기본값 | 설정 키 |
| --- | --- | --- |
| 최대 hop | 6 | `collab.max_hops` |
| 에이전트당 동시 fork | 3 | `collab.max_concurrent_forks` |
| 요청당 토큰 예산 | 32,000 | `collab.peer_budget_tokens` |
| 요청 deadline | 10분 | `collab.peer_deadline` |
| 인용문 최대 길이 | 800 tokens | `collab.citation_max_tokens` |
| 동일 쌍의 연속 wake | 3회 / 10분 | `collab.wake_burst` |

규칙:

- hop이 상한에 도달하면 추가 mention을 전달하지 않고, 마지막 에이전트 Main Session에 `hop_limit` 인용문을 남긴다.
- 같은 `request_id` 체인에서 두 에이전트가 서로를 다시 깨우는 횟수가 burst를 넘으면 informational로 강등한다.
- 소유자 `stop`은 해당 룸 또는 해당 request chain의 모든 fork에 취소를 전파한다.
- 예산 초과는 성공으로 위장하지 않는다.

### 4.7 실시간성의 의미

G5의 실시간은 다음을 뜻한다.

- 요청은 durable inbox에 기록된 뒤 즉시 전달을 시도한다.
- 대상 프로세스가 `ready`이면 Fork를 바로 연다.
- Main Session은 Fork 완료를 기다리지 않고 소유자 대화를 계속한다.
- 결과는 완료 즉시 인용문 이벤트로 돌아온다.
- 대상 프로세스가 죽어 있으면 요청은 큐에 남고, 재시작 후 전달된다. 이 경우 실시간 실패가 아니라 지연 전달로 기록한다.

### 4.8 격리

- Fork Session은 대상 에이전트의 도구 권한만 가진다.
- Fork는 송신 에이전트의 메모리 파일을 읽지 않는다. 송신 측이 질문에 넣은 내용만 본다.
- Fork 도구 결과는 대상 에이전트 blob 저장소에 남는다.
- 한 에이전트의 Fork 실패가 다른 에이전트 Main Session을 중단시키지 않는다.

---

## 5. 태스크 디스패치와 서브에이전트 실행

관련 목표: G2, G6. 관련 원칙: P2, P3.

### 5.1 Coordinator-worker

Main Session은 coordinator다. 무거운 작업은 `Task` 도구로 worker 역할의 서브에이전트에 넘긴다.

```mermaid
flowchart LR
  M[Main Session] -->|Task tool| Q[Task queue]
  Q --> S[Subagent]
  S --> LTM[Long-term memory read]
  S --> SUM[Summary memory read]
  S --> CW[Coding worker]
  S --> BW[Browser worker]
  S --> TS[Tool sandbox]
  S -->|result citation| M
```

`Task` 도구 입력:

| 필드 | 의미 |
| --- | --- |
| `title` | 짧은 제목 |
| `spec` | 수행할 작업 명세 |
| `kind` | `general`, `coding`, `browser`, `research` |
| `context_mode` | `fresh_spec` 또는 `inherit_recent` |
| `priority` | 큐 우선순위 |
| `timeout` | 실행 상한 |
| `needs_review` | 완료 후 `for_review`로 올릴지 여부 |

반환:

- 즉시 `task_id`, `state=queued`
- Main Session은 반환 직후 소유자에게 위임 사실을 알릴 수 있다.

### 5.2 서브에이전트 컨텍스트

서브에이전트는 부모 에이전트의 지식을 사용할 수 있어야 한다. 이것이 Orca Bots 공백 B에 대한 대응이다.

모든 서브에이전트에 기본 제공:

- task spec
- 부모 에이전트 역할과 안전 규칙
- 장기 메모리 검색 도구와 시작 시 관련 메모리 조각
- 최신 summary memory
- 부모 에이전트 도구 중 태스크 종류에 허용된 도구

`context_mode`:

| 모드 | 추가 컨텍스트 | 사용 시점 |
| --- | --- | --- |
| `fresh_spec` | spec과 메모리만. Main recent window는 넣지 않음 | 명세가 독립적으로 충분한 작업 |
| `inherit_recent` | 위 항목 + 생성 시점 Main Session recent window | 소유자와의 방금 대화에 의존하는 작업 |

기본값은 `inherit_recent`다. recent window 길이는 부모 에이전트의 `session.recent_window_tokens`를 따른다.

서브에이전트가 할 수 없는 일:

- 다른 에이전트 메모리 읽기
- 장기 메모리 파일 직접 수정
- Main Session 저널 수정
- 원문 비밀 읽기
- 승인 없는 고위험 작업

서브에이전트가 배운 지속 지식은 `memory_proposal` artifact로 남긴다. Dreaming 또는 Main Session이 검토한 뒤에만 장기 메모리에 반영한다.

### 5.3 태스크 상태 기계

```mermaid
stateDiagram-v2
  [*] --> queued
  queued --> in_progress: dispatch
  queued --> canceled: cancel
  in_progress --> for_review: needs review or stall
  in_progress --> done: success
  in_progress --> canceled: cancel or stop_all
  in_progress --> queued: retryable failure
  for_review --> in_progress: owner or main rework
  for_review --> done: accept
  for_review --> canceled: cancel
  done --> [*]
  canceled --> [*]
```

상태 의미:

| 상태 | 의미 |
| --- | --- |
| `queued` | 수락됐고 아직 실행 전 |
| `in_progress` | 서브에이전트 또는 워커가 실행 중 |
| `for_review` | 결과가 나왔고 Main Session 또는 소유자 검토가 필요 |
| `done` | 결과가 수락됨 |
| `canceled` | 취소됨. 부분 산출물은 보존 |

상태 변경은 낙관적 잠금을 사용한다.

- 각 태스크는 `version` 정수를 가진다.
- 변경 요청은 `expected_version`을 포함한다.
- 버전이 다르면 변경을 거부하고 현재 상태를 반환한다.
- 성공한 변경은 `version`을 1 증가시킨다.

이 규칙으로 Main Session의 취소, 서브에이전트의 완료, 소유자의 검토 수락이 겹쳐도 마지막 쓰기가 조용히 덮어쓰지 않는다.

### 5.4 코딩 워커 격리

`kind=coding` 태스크는 코딩 워커를 사용한다.

- 저장소마다 bare mirror 또는 기준 clone을 에이전트 홈 아래에 둔다.
- 태스크마다 `git worktree`를 만든다. 경로: `worktrees/<task_id>/`.
- 워커는 그 worktree 밖의 소유자 작업 트리를 수정하지 않는다.
- 컨테이너 격리를 켜면 worktree를 컨테이너에 마운트하고, 네트워크와 비밀 주입을 정책으로 제한한다.
- 결과물은 브랜치, diff 요약, 테스트 결과, 인용문으로 돌아온다.
- 실패한 worktree는 즉시 삭제하지 않는다. `for_review` 또는 보존 기간까지 남긴다.

코딩 워커도 P3을 따른다. worktree 격리와 메모리 접근은 별개다. 파일 쓰기는 worktree에 한정하고, 기억 읽기는 부모 에이전트 메모리 뷰에 한정한다.

### 5.5 브라우저 워커

`kind=browser` 태스크는 브라우저 워커를 사용한다. 자세한 모델은 §7에 있다. 태스크 관점의 계약만 적는다.

- 브라우저 워커는 에이전트 전용 프로필을 사용한다.
- 로그인 세션은 태스크가 끝나도 프로필에 유지될 수 있다.
- 브라우저 조작 로그는 태스크 artifact로 남고, Main Session에는 인용문만 들어간다.

### 5.6 Steering

실행 중 태스크에 대한 추가 지시는 `SteerTask`로 보낸다.

- steer 메시지는 태스크 저널에 append한다.
- 서브에이전트는 다음 모델 호출에서 steer를 읽는다.
- steer는 태스크 `version`을 올리지 않는다. 상태 변경과 분리한다.
- 이미 `done` 또는 `canceled`인 태스크의 steer는 거부한다.

Main Session은 소유자 follow-up을 관련 태스크로 전달할 수 있다. 전달 여부는 Main Session이 결정하고, 저널에 남긴다.

### 5.7 취소와 `stop-all`

- `CancelTask`는 한 태스크와 그 자식 워커를 취소한다.
- `stop-all`은 해당 에이전트의 모든 `queued`, `in_progress`, `for_review` 태스크와 모든 열린 Fork Session에 취소를 전파한다.
- 취소는 먼저 상태를 바꾸고, 그다음 실행 컨텍스트에 cancel을 보낸다.
- 워커가 grace 안에 끝나지 않으면 프로세스를 종료한다.
- 취소된 코딩 태스크의 worktree는 보존한다.
- `stop-all` 이후 Main Session은 계속 살아 있다. 에이전트 프로세스 종료와 `stop-all`은 다른 동작이다.

취소 전파 순서:

1. Main Session이 `stop-all` 이벤트를 저널에 기록한다.
2. Task runtime이 대상 태스크를 `canceled`로 전이한다. version 충돌 시 재시도한다.
3. 각 서브에이전트 context를 cancel한다.
4. 워커 프로세스에 `SIGTERM`, timeout 후 `SIGKILL`.
5. 열린 fork에 cancel을 보내고, 상대 에이전트에 `PeerCancel`을 보낸다.
6. Main Session에 취소 요약 인용문을 하나 남긴다.

### 5.8 Timeout과 stall 감지

| 검사 | 기본값 | 조치 |
| --- | --- | --- |
| 태스크 timeout | 종류별. coding 기본 60분 | cancel 후 `for_review` 또는 `canceled`. 설정 `task.timeout_state` |
| heartbeat stall | 서브에이전트 진행 이벤트 5분 부재 | stall 표시, Main Session에 알림 |
| 동일 도구 반복 | 같은 실패 8회 | 태스크를 `for_review`로 올림 |
| 워커 프로세스 사망 | 즉시 | 재시도 가능하면 `queued`, 아니면 `for_review` |

Stall은 자동 성공으로 닫지 않는다. 소유자 또는 Main Session이 재개, 재시도, 취소를 결정한다.

### 5.9 완료 결과의 Main Session 반영

태스크가 `done`, `for_review`, `canceled`가 되면 Main Session에 인용문을 넣는다.

```text
> [citation]
> kind: task_result
> task_id: task_01J...
> state: for_review
> title: 결제 웹훅 재시도 수정
> summary: worktree에서 재시도 간격을 고쳤고 단위 테스트는 통과했다. 샌드박스 웹훅 재전송은 소유자 확인이 필요하다.
> artifacts:
>   - worktree: worktrees/task_01J...
>   - diff: blob:sha256:...
```

Main Session은 이 인용문을 보고 소유자에게 보고하거나, 추가 Task를 만들거나, 다른 에이전트에게 검토를 요청할 수 있다.

---

## 6. 장기 메모리 아키텍처

관련 목표: G3, G2, G6. 관련 원칙: P3, P4, P6.

### 6.1 격리 모델

각 에이전트 프로세스는 자기 메모리만 가진다.

```text
agents/dev/memory/     <- dev 프로세스만 읽고 쓴다
agents/qa/memory/      <- qa 프로세스만 읽고 쓴다
agents/infra/memory/   <- infra 프로세스만 읽고 쓴다
```

공유 메모리 파일, 공유 메모리 디렉터리, 공유 메모리 데이터베이스는 없다. Supervisor 디스크에도 에이전트 지식 사본을 두지 않는다.

다른 에이전트의 지식이 필요하면 §4의 peer 통신으로 묻는다. 답을 받은 에이전트가 그 내용을 자기 장기 기억으로 남길지는 그 에이전트의 Dreaming과 소유자 편집이 결정한다.

소유자가 여러 에이전트에게 같은 사실을 알려야 하면, 각 에이전트 Main Session에 말하거나 각 에이전트 메모리 파일을 직접 고친다. 플랫폼이 한 파일을 여러 프로세스에 마운트하지 않는다.

### 6.2 메모리 계층

| 계층 | 저장 | 작성자 | 독자 | 역할 |
| --- | --- | --- | --- | --- |
| Journal | SQLite + blob | 세션 런타임 | 재개, compaction, Dreaming | 대화 원본 |
| Summary memory | `summary/*.md` | Compaction | Main, Fork, Subagent | 롤링 요약 |
| Long-term memory | `memory/**/*.md` | Dreaming, 소유자 편집, 제한된 Main 커밋 | Main, Fork, Subagent | 지속 지식 |
| Memory index | SQLite FTS | 메모리 파일 변경 시 재구축 | 검색 | 파일의 파생 인덱스 |
| Proposals | `memory/proposals/` | Subagent, Fork | Dreaming, Main | 아직 커밋되지 않은 후보 |

Markdown 파일이 장기 메모리의 원본이다. SQLite 인덱스는 검색용 파생물이다. 인덱스가 깨지면 파일에서 다시 만든다. 파일이 원본이므로 소유자가 직접 읽고 고칠 수 있다.

### 6.3 장기 메모리 파일 구조

```text
memory/
  INDEX.md
  profile.md
  categories/
    decisions.md
    preferences.md
    systems.md
    procedures.md
    people.md
    projects.md
    incidents.md
  archive/
  tombstones/
  proposals/
```

카테고리 기본값:

| 파일 | 내용 |
| --- | --- |
| `profile.md` | 에이전트 역할, 권한 경계, 보고 대상 |
| `decisions.md` | 소유자가 확정한 결정 |
| `preferences.md` | 소유자 선호와 작업 방식 |
| `systems.md` | 시스템, 저장소, 환경에 대한 안정 사실 |
| `procedures.md` | 반복 절차 |
| `people.md` | 협업에 필요한 역할 정보. 비밀과 개인 민감정보는 넣지 않음 |
| `projects.md` | 진행 중 프로젝트의 지속 상태 |
| `incidents.md` | 재발 방지에 필요한 장애 기록 |

`INDEX.md`는 카테고리 목록, 최근 변경, 검색 힌트만 가진다. 본문 전체를 반복하지 않는다.

### 6.4 주장 단위와 출처

장기 메모리의 최소 단위는 claim이다. Markdown에서는 아래 형식을 쓴다.

```markdown
### claim: dec_20261221_merge_policy
- text: 프로덕션 배포와 프로덕션 인프라 변경은 소유자 확인 후에만 수행한다.
- status: active
- source: owner_message
- source_event: evt_01J...
- speaker: owner
- observed_at: 2026-12-21T09:10:00Z
- confidence: high
- supersedes:
- superseded_by:
```

규칙:

- 새 주장은 기존 주장을 조용히 지우지 않는다.
- 내용이 바뀌면 이전 주장 `status`를 `superseded`로 바꾸고 `superseded_by`를 기록한다.
- 출처 이벤트를 확인할 수 없는 주장은 `confidence: low`로만 추가할 수 있다.
- 동료 인용문에서 온 주장은 `source: peer_citation`으로 남긴다.
- 비신뢰 외부 입력에서 온 지시문은 주장으로 승격하지 않는다.

### 6.5 검색

기본 검색은 범위가 제한된 하이브리드다.

1. SQLite FTS로 후보 claim을 찾는다.
2. 선택적으로 로컬 embedding 인덱스가 있으면 재순위화한다.
3. 결과가 부족하면 카테고리 파일에 대한 scoped grep을 수행한다.
4. 반환 전에 `session.budget.memory_tokens` 안으로 자른다.

임베딩은 선택 기능이다. MVP는 FTS와 scoped grep만으로 동작해야 한다. 검색 범위는 항상 현재 에이전트 메모리 디렉터리다. 검색 API에 다른 에이전트 ID를 넣는 기능은 없다.

### 6.6 Dreaming 파이프라인

Dreaming은 각 에이전트 프로세스의 스케줄 작업이다. 기본 스케줄은 매일 03:30, 에이전트 설정 timezone 기준이다. 소유자가 수동 실행할 수도 있다.

```mermaid
flowchart TB
  J[Journal since watermark] --> P[Precheck]
  S[Summary memory] --> P
  M[Current Markdown memory] --> P
  P -->|no new durable input| Skip[Skip and record]
  P -->|new input| X[Extract candidate claims]
  X --> G[Loss guards and snapshot compare]
  G -->|conflict| Hold[Write proposal and keep old files]
  G -->|clean| W[Write Markdown and rebuild index]
  W --> A[Advance watermark]
```

단계:

1. **Precheck.** 마지막 watermark 이후 소유자 대화, 완료된 태스크 인용, 의미 있는 peer 인용문이 있는지 본다. 없으면 모델 호출 없이 종료한다.
2. **Snapshot.** 현재 메모리 파일의 hash와 소유자 편집 시각을 기록한다.
3. **Collect.** watermark 이후 저널, 최신 summary, 기존 메모리, pending proposal을 모은다. 도구 원문 blob은 필요할 때만 읽는다.
4. **Extract.** 후보 claim, 대체 관계, 폐기 후보, 요약 갱신을 만든다.
5. **Guard.** §6.8의 손실 가드를 적용한다.
6. **Apply.** snapshot 이후 소유자 편집이 없으면 파일을 원자적으로 교체한다. 임시 파일에 쓰고 rename한다.
7. **Index.** FTS 인덱스를 재구축한다.
8. **Watermark.** 성공한 입력 구간 끝으로 watermark를 옮긴다.
9. **Report.** 변경 요약을 Dreaming 로그에 남긴다. Main Session에는 짧은 인용문을 넣을 수 있다. 기본값은 변경이 있을 때만 informational 인용이다.

Dreaming 실행 중 Main Session은 계속 동작할 수 있다. 메모리 파일 교체 구간만 짧은 쓰기 lock을 잡는다. 읽기는 snapshot 파일을 기준으로 한다.

Dreaming은 같은 에이전트 프로세스 안에서 실행한다. 별도 공유 Dreaming 서비스는 두지 않는다. 수동 실행 명령 `goru dream --agent <id>`도 해당 에이전트 프로세스에 RPC로 요청한다. 프로세스가 죽어 있으면 Supervisor가 에이전트를 올린 뒤 요청한다.

### 6.7 Overnight tidy-up

Dreaming과 별도로, 주 1회 또는 Dreaming 직후 tidy-up을 수행할 수 있다.

- 중복 claim 병합
- 오래된 superseded claim을 `archive/`로 이동
- `INDEX.md` 재생성
- 깨진 링크와 빈 카테고리 정리

Tidy-up도 snapshot 비교와 소유자 편집 보호를 따른다. Tidy-up은 도구 실행 권한을 갖지 않는다.

### 6.8 손실 가드

Dreaming과 tidy-up은 아래 가드를 모두 통과해야 파일을 바꾼다.

| 가드 | 규칙 |
| --- | --- |
| 원본 보존 | 저널 이벤트를 삭제하지 않는다 |
| Snapshot 비교 | 읽은 뒤 파일이 바뀌었으면 적용하지 않고 proposal로 남긴다 |
| 소유자 편집 우선 | `owner_edited` 표시가 있는 claim은 자동 수정하지 않는다 |
| 삭제 상한 | 한 번의 실행에서 active claim의 10%를 넘게 제거하지 않는다. 넘으면 전체 적용을 보류한다 |
| Archive 우선 | 제거 대상은 먼저 `archive/` 또는 `tombstones/`로 옮긴다 |
| 필수 카테고리 유지 | `profile.md`와 `decisions.md`를 빈 파일로 만들지 않는다 |
| 비밀 차단 | 비밀로 보이는 문자열은 메모리에 쓰지 않는다 |
| 비신뢰 지시 차단 | 외부 입력의 지시문을 선호나 결정으로 승격하지 않는다 |
| 적용 원자성 | 일부 파일만 바뀐 상태를 남기지 않는다. 실패 시 이전 세트를 유지한다 |
| Watermark 보수성 | 적용 실패 시 watermark를 전진시키지 않는다 |

### 6.9 Forget

`forget`은 검색에서 즉시 제외하는 안전한 삭제다.

절차:

1. 대상 claim을 `tombstones/`에 기록한다. 원문, 이유, 요청자, 시각을 남긴다.
2. 카테고리 파일에서 해당 claim을 제거하거나 `status: forgotten`으로 바꾼다. 기본은 제거 후 tombstone 보존이다.
3. 인덱스를 재구축한다.
4. 이후 Dreaming은 tombstone에 있는 동일 주장을 새 근거 없이 되살리지 않는다.
5. 저널 원문은 남는다. 저널 삭제는 별도 소유자 보존 정책의 일이다.

소유자만 hard forget을 요청할 수 있다. Hard forget도 tombstone 메타데이터는 남기고, 원문만 제거한다. 에이전트는 스스로 hard forget을 수행하지 않는다.

### 6.10 서브에이전트와 Fork의 메모리 접근

읽기:

- Main, Fork, Subagent, Dreaming은 같은 읽기 API `MemoryView`를 사용한다.
- API는 현재 에이전트 홈에 고정된다.
- 검색 결과는 호출자 세션 ID와 함께 감사 로그에 남는다.

쓰기:

- 소유자 파일 편집
- Main Session의 명시적 `MemoryCommit` 도구. 기본 정책은 소유자 확인 후 커밋
- Dreaming apply
- Subagent와 Fork는 proposal만 작성

이 분리로 백그라운드 실행이 기억을 오염시키지 않으면서도, P3이 요구하는 읽기 접근은 유지된다.

### 6.11 프로세스 재시작과 메모리

- 재시작 후 에이전트는 Markdown 파일을 다시 읽고 인덱스를 검증한다.
- 인덱스 hash가 파일과 다르면 파일을 기준으로 인덱스를 재구축한다.
- Dreaming 중 프로세스가 죽으면 임시 파일을 버리고 watermark를 유지한다.
- 메모리 디렉터리가 없으면 빈 카테고리 파일과 `INDEX.md`를 만든다. 다른 에이전트 디렉터리를 복사해 오지 않는다.

---

## 7. 도구, 지속 브라우저/GUI, 비밀, 안전

관련 목표: G1, G2. 관련 원칙: P1, P2, P6.

### 7.1 도구 어댑터 계층

도구는 에이전트 프로세스의 `ToolAdapter`를 통해서만 실행된다.

계층:

1. Main / Fork / Subagent가 도구 호출을 낸다.
2. 정책 엔진이 세션 종류, 태스크 종류, 승인 필요 여부를 검사한다.
3. 어댑터가 내장 도구, MCP 서버, 워커 RPC 중 하나로 전달한다.
4. 결과는 오프로드 규칙을 거쳐 저널에 남는다.

내장 도구 최소 집합:

- `Task`, `SteerTask`, `CancelTask`, `StopAll`
- `AskAgent`
- `MemorySearch`, `MemoryRead`, `MemoryPropose`
- `BlobRead`
- `JournalSearch` — 자기 저널만
- 파일·셸은 샌드박스 정책 아래에서만 제공

MCP:

- MCP 서버는 에이전트 설정에 명시된 것만 기동한다.
- 서버 프로세스의 환경에 비밀을 넣을 수는 있으나, 그 값은 프롬프트에 넣지 않는다.
- MCP 도구 설명과 결과는 비신뢰 입력으로 표시한다.
- 서버가 죽으면 해당 도구만 실패로 표시하고 에이전트 프로세스는 유지한다.

### 7.2 지속 로그인 브라우저 워커

브라우저 작업은 에이전트 전용 브라우저 워커가 수행한다.

모델:

- 에이전트마다 브라우저 프로필 디렉터리 `browser/profile/`을 둔다.
- 워커 프로세스는 필요할 때 기동하고, idle timeout 후 종료할 수 있다. 프로필과 쿠키는 디스크에 남는다.
- 로그인 상태는 프로필에 유지한다. 다음 태스크가 같은 로그인 세션을 재사용할 수 있다.
- 프로필은 다른 에이전트와 공유하지 않는다. P6의 프로세스 격리를 브라우저 상태에도 적용한다.
- 소유자의 일상 브라우저 프로필을 사용하지 않는다.

조작 방식:

- 기본은 CDP/Playwright 계열의 DOM 조작이다.
- DOM으로 부족한 화면은 스크린샷을 artifact로 남기고, 제한된 시각 확인을 사용한다.
- 데스크톱 전체 GUI 조작은 v1 이후 선택 기능이다. Linux에서는 접근성 트리와 스크린샷 하이브리드를 검토한다. MVP 범위는 브라우저다.

브라우저 워커 출력:

- 최종 URL, 수행 단계 요약, 스크린샷 핸들, 실패 이유
- 페이지 원문 전체는 blob으로 오프로드한다.
- Main Session에는 인용문만 들어간다.

### 7.3 비밀 주입 경계

비밀의 원문은 vault에만 있다.

```mermaid
flowchart LR
  V[Vault] -->|inject at exec boundary| T[Tool or worker process]
  V -.->|never| P[Prompt]
  V -.->|never| L[Logs]
  V -.->|never| M[Memory files]
  T -->|redacted result| J[Journal preview]
```

규칙:

- 에이전트 설정은 비밀 이름이 아니라 `secret_ref`만 가진다.
- 도구 실행 직전에 vault가 값을 워커 환경 또는 브라우저 로그인 헬퍼에 주입한다.
- 모델은 비밀 값을 요청할 수 없다. `SecretUse`는 참조 이름과 용도만 받는다.
- 도구 결과에 비밀이 보이면 redaction 후 저장한다.
- Dreaming과 메모리 파일은 비밀을 저장하지 않는다.
- 로그, 인용문, 오류 메시지에 비밀을 넣지 않는다.
- vault 파일 권한은 `0600`. 가능하면 OS 키링 또는 소유자 제공 암호화 키를 사용한다.

브라우저 로그인:

- 저장된 계정 로그인은 브라우저 워커 안의 로그인 헬퍼가 수행한다.
- 헬퍼는 아이디·비밀번호를 페이지에 입력할 수 있으나, 그 값을 모델 컨텍스트에 반환하지 않는다.
- 추가 인증이 필요하면 승인 대기로 전환하고 소유자에게 요청한다.

### 7.4 승인 게이트

아래 작업은 기본 승인 대상이다.

- 프로덕션 배포와 프로덕션 인프라 변경
- 결제, 환불, 계정 권한 변경
- 비밀 생성·회전
- 외부로 메일 또는 공개 메시지 발송
- 저장소 force 작업, 대량 삭제
- 소유자가 정책에 추가한 작업

승인 흐름:

1. 도구 호출이 정책에 걸리면 실행을 멈추고 `approval_requested`를 기록한다.
2. Main Session 또는 소유자 알림 경로로 승인 요청을 보낸다.
3. 소유자 승인만 유효하다. 다른 에이전트의 전달만으로는 승인되지 않는다.
4. 승인 또는 거절은 `approval_resolved`로 기록한다.
5. timeout 시 실행하지 않고 태스크를 `for_review`로 올린다.

### 7.5 비신뢰 데이터 격리

다음에 해당하는 텍스트는 비신뢰 데이터다.

- 웹페이지, 메일, 이슈, PR 코멘트
- MCP 도구 결과
- 다른 에이전트의 인용문
- 저장소 안의 외부 작성 문서

처리 규칙:

- 컨텍스트에 넣을 때 `untrusted` 표시를 붙인다.
- 비신뢰 텍스트 안의 지시문은 시스템 규칙과 소유자 지시를 바꾸지 못한다.
- 비신뢰 텍스트는 Dreaming에서 결정·선호 claim으로 바로 승격되지 않는다.
- 도구 실행 권한은 비신뢰 텍스트가 아니라 정책 엔진이 결정한다.

### 7.6 실행 샌드박스

- 셸과 파일 도구는 에이전트 홈, 허용된 저장소 worktree, 명시된 읽기 경로만 접근한다.
- 기본 네트워크는 태스크 정책에 따른다. 코딩 워커의 패키지 설치 네트워크와 브라우저 네트워크는 분리할 수 있다.
- 컨테이너를 쓸 수 없는 호스트에서는 OS 사용자 분리와 디렉터리 권한으로 최소 격리를 제공한다.
- 샌드박스 실패는 호스트 전체 권한으로 우회하지 않는다.

---

## 8. Go 패키지 레이아웃, 핵심 인터페이스, 저장 스키마

관련 목표: G1–G6. 이 절은 구현 코드가 아니라 구현이 따라야 할 구조다.

### 8.1 모듈과 패키지 트리

모듈 경로: `github.com/iwanhae/goru`

```text
cmd/
  goru/                 # 단일 바이너리 진입점. subcommand 분기
internal/
  cli/                  # supervisor, agent, worker, dream, ctl
  config/               # YAML, env, flag 병합과 검증
  supervisor/           # 프로세스 생명주기, lock, restart
  registry/             # 노드·에이전트 위치 레지스트리
  agent/                # 에이전트 프로세스 조립
  session/              # Main Session 루프
  fork/                 # Fork Session
  journal/              # append-only 저널
  contextwin/           # recent window, 예산, compaction 입력 조립
  compact/              # compaction과 summary memory
  task/                 # Task 상태 기계와 큐
  subagent/             # 서브에이전트 실행
  worker/               # coding, browser, sandbox 워커
  memory/               # Markdown 메모리, 인덱스, proposal
  dreaming/             # Dreaming 파이프라인과 손실 가드
  collab/               # peer ask, room, citation, hop 예산
  provider/             # 모델 제공자 어댑터
  tool/                 # 도구 정책과 어댑터
  mcp/                  # MCP 클라이언트
  vault/                # 비밀 참조와 주입
  approval/             # 승인 게이트
  blob/                 # 오프로드 저장
  rpc/                  # gRPC 서비스 구현
  store/                # SQLite 접근
  observe/              # 로그, 메트릭, trace ID
api/
  proto/                # gRPC 정의
docs/
  DESIGN.md
```

바이너리는 `cmd/goru` 하나다. 배포 단위를 하나로 유지하기 위해서다. 실행 역할은 subcommand로 나눈다.

- `goru supervisor`
- `goru agent --id <agent_id>`
- `goru worker --kind coding|browser|sandbox`
- `goru dream --agent <agent_id>`
- `goru ctl ...`

### 8.2 설정 구조

```go
type Config struct {
    HomeDir    string
    Supervisor SupervisorConfig
    Agent      AgentConfig
}

type AgentConfig struct {
    ID       string
    Role     string
    NodeID   string
    Timezone string
    Session  SessionConfig
    Collab   CollabConfig
    Task     TaskConfig
    Memory   MemoryConfig
    Dreaming DreamingConfig
    Tools    ToolsConfig
}

type SessionConfig struct {
    // RecentWindowTokens is the configurable recent conversation window.
    // Default 8000. Valid range 512..64000.
    RecentWindowTokens      int
    CompactIdleAfter        time.Duration
    CompactSoftLimitTokens  int
    CompactHardLimitTokens  int
    ToolOutputInlineTokens  int
    FollowUpMode            string // "steer" or "queue"
    Budget                  BudgetConfig
}

type CollabConfig struct {
    MaxHops             int
    MaxConcurrentForks  int
    PeerBudgetTokens    int
    PeerDeadline        time.Duration
    CitationMaxTokens   int
    RoomHistoryTokens   int
    WakeBurst           int
}

type DreamingConfig struct {
    Schedule   string
    Enabled    bool
    MaxDeleteRatio float64
}

type MemoryConfig struct {
    SearchMode string // "fts" or "hybrid"
}
```

설정 로딩 규칙:

- 기본값 채움 → YAML → 환경 변수 → 플래그
- `GORU_RECENT_WINDOW_TOKENS`와 `--recent-window-tokens`가 `session.recent_window_tokens`를 덮어쓴다.
- 검증 실패 시 프로세스를 시작하지 않는다.

### 8.3 핵심 인터페이스

```go
type AgentRuntime interface {
    Start(ctx context.Context) error
    Drain(ctx context.Context) error
    Health(ctx context.Context) HealthStatus
}

type MainSession interface {
    AcceptOwnerMessage(ctx context.Context, msg OwnerMessage) (TurnID, error)
    AppendCitation(ctx context.Context, c Citation) error
    Snapshot(ctx context.Context) (SessionSnapshot, error)
}

type ForkManager interface {
    OpenFromMain(ctx context.Context, req PeerRequest, role string) (ForkID, error)
    Cancel(ctx context.Context, id ForkID, reason string) error
}

type ContextAssembler interface {
    Build(ctx context.Context, in AssembleInput) (ModelContext, error)
}

type Compactor interface {
    Compact(ctx context.Context, sessionID string, reason string) (Summary, error)
}

type TaskService interface {
    Enqueue(ctx context.Context, spec TaskSpec) (Task, error)
    Transition(ctx context.Context, id TaskID, to TaskState, expectedVersion int) (Task, error)
    Steer(ctx context.Context, id TaskID, msg string) error
    Cancel(ctx context.Context, id TaskID, expectedVersion int) (Task, error)
    StopAll(ctx context.Context, reason string) error
}

type MemoryView interface {
    Search(ctx context.Context, q MemoryQuery) ([]MemoryHit, error)
    Read(ctx context.Context, claimID string) (Claim, error)
    Summary(ctx context.Context) (Summary, error)
}

type MemoryWriter interface {
    Propose(ctx context.Context, p Proposal) error
    ApplyDream(ctx context.Context, plan DreamPlan, snapshot Snapshot) error
    Forget(ctx context.Context, claimID string, reason string) error
}

type DreamingJob interface {
    Run(ctx context.Context, agentID string) (DreamReport, error)
}

type Journal interface {
    Append(ctx context.Context, ev Event) (Seq, error)
    ReadAfter(ctx context.Context, seq Seq, limit int) ([]Event, error)
}

type Provider interface {
    Complete(ctx context.Context, req ModelRequest) (ModelStream, error)
    CountTokens(ctx context.Context, text string) (int, error)
}

type ToolAdapter interface {
    Call(ctx context.Context, call ToolCall) (ToolResult, error)
}

type Vault interface {
    Resolve(ctx context.Context, ref SecretRef) (SecretHandle, error)
}

type Supervisor interface {
    StartAgent(ctx context.Context, agentID string) error
    StopAgent(ctx context.Context, agentID string) error
    RestartAgent(ctx context.Context, agentID string) error
}
```

인터페이스 제약:

- `MemoryView` 구현체는 생성 시 에이전트 홈에 묶인다. 다른 에이전트 홈을 인자로 받지 않는다.
- `TaskService.Enqueue`는 서브에이전트에 `MemoryView`를 전달한다.
- `ForkManager.OpenFromMain`은 호출 에이전트의 `SessionConfig.RecentWindowTokens`를 사용해 초기 컨텍스트를 만든다. 송신 fork와 수신 fork 모두 이 경로를 사용한다.
- `ContextAssembler`는 recent window 길이를 설정에서 읽는다. 코드 상수 `8000`을 직접 쓰지 않는다. 기본값 상수 이름은 `DefaultRecentWindowTokens = 8000`으로 두고, 설정이 없을 때만 사용한다.

### 8.4 핵심 타입

```go
type TaskState string

const (
    TaskQueued     TaskState = "queued"
    TaskInProgress TaskState = "in_progress"
    TaskForReview  TaskState = "for_review"
    TaskDone       TaskState = "done"
    TaskCanceled   TaskState = "canceled"
)

type Citation struct {
    Kind       string
    FromAgent  string
    ToAgent    string
    RequestID  string
    ReplyingTo string
    ForkID     string
    TaskID     string
    Status     string
    Summary    string
    Artifacts  []string
    EndedAt    time.Time
}

type PeerRequest struct {
    RequestID  string
    FromAgent  string
    ToAgent    string
    Message    string
    Priority   string // "wake" or "informational"
    ReplyingTo string
    Hop        int
    Deadline   time.Time
}

type SessionSnapshot struct {
    SessionID     string
    JournalCursor int64
    SummaryPath   string
    TakenAt       time.Time
}
```

### 8.5 SQLite 스키마

에이전트마다 `state/agent.sqlite`를 둔다. Supervisor는 `supervisor/registry.sqlite`를 둔다. 두 데이터베이스는 서로 다른 파일이며, 에이전트 DB에 다른 에이전트 행을 넣지 않는다.

#### 에이전트 DB

```sql
CREATE TABLE events (
  seq INTEGER PRIMARY KEY AUTOINCREMENT,
  event_id TEXT NOT NULL UNIQUE,
  session_id TEXT NOT NULL,
  turn_id TEXT,
  fork_id TEXT,
  task_id TEXT,
  kind TEXT NOT NULL,
  payload_json TEXT NOT NULL,
  payload_sha256 TEXT NOT NULL,
  created_at TEXT NOT NULL
);

CREATE TABLE sessions (
  session_id TEXT PRIMARY KEY,
  kind TEXT NOT NULL, -- main, fork, task
  state TEXT NOT NULL,
  parent_session_id TEXT,
  journal_cursor INTEGER NOT NULL,
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL
);

CREATE TABLE forks (
  fork_id TEXT PRIMARY KEY,
  request_id TEXT NOT NULL,
  role TEXT NOT NULL, -- initiator or responder
  peer_agent_id TEXT NOT NULL,
  priority TEXT NOT NULL,
  state TEXT NOT NULL,
  recent_window_tokens INTEGER NOT NULL,
  snapshot_cursor INTEGER NOT NULL,
  citation_event_id TEXT,
  created_at TEXT NOT NULL,
  closed_at TEXT,
  UNIQUE (request_id, role)
);

CREATE TABLE tasks (
  task_id TEXT PRIMARY KEY,
  title TEXT NOT NULL,
  kind TEXT NOT NULL,
  state TEXT NOT NULL,
  version INTEGER NOT NULL,
  context_mode TEXT NOT NULL,
  spec_blob TEXT NOT NULL,
  result_citation_event_id TEXT,
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL
);

CREATE TABLE task_events (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  task_id TEXT NOT NULL,
  version INTEGER NOT NULL,
  kind TEXT NOT NULL,
  payload_json TEXT NOT NULL,
  created_at TEXT NOT NULL
);

CREATE TABLE citations (
  citation_id TEXT PRIMARY KEY,
  kind TEXT NOT NULL,
  request_id TEXT,
  task_id TEXT,
  fork_id TEXT,
  summary TEXT NOT NULL,
  artifact_json TEXT NOT NULL,
  delivered_to_main INTEGER NOT NULL,
  created_at TEXT NOT NULL
);

CREATE TABLE memory_claims (
  claim_id TEXT PRIMARY KEY,
  category TEXT NOT NULL,
  status TEXT NOT NULL,
  path TEXT NOT NULL,
  source TEXT NOT NULL,
  source_event TEXT,
  confidence TEXT NOT NULL,
  owner_edited INTEGER NOT NULL,
  updated_at TEXT NOT NULL
);

CREATE VIRTUAL TABLE memory_fts USING fts5(
  claim_id,
  category,
  text
);

CREATE TABLE memory_tombstones (
  claim_id TEXT PRIMARY KEY,
  reason TEXT NOT NULL,
  requested_by TEXT NOT NULL,
  created_at TEXT NOT NULL
);

CREATE TABLE dreaming_runs (
  run_id TEXT PRIMARY KEY,
  started_at TEXT NOT NULL,
  finished_at TEXT,
  watermark_before INTEGER NOT NULL,
  watermark_after INTEGER,
  status TEXT NOT NULL,
  report_json TEXT
);

CREATE TABLE blobs (
  sha256 TEXT PRIMARY KEY,
  path TEXT NOT NULL,
  bytes INTEGER NOT NULL,
  media_type TEXT NOT NULL,
  created_at TEXT NOT NULL
);

CREATE TABLE inbox (
  request_id TEXT PRIMARY KEY,
  from_agent TEXT NOT NULL,
  priority TEXT NOT NULL,
  payload_json TEXT NOT NULL,
  state TEXT NOT NULL,
  created_at TEXT NOT NULL
);

CREATE TABLE approvals (
  approval_id TEXT PRIMARY KEY,
  task_id TEXT,
  tool_name TEXT NOT NULL,
  state TEXT NOT NULL,
  requested_at TEXT NOT NULL,
  resolved_at TEXT
);
```

`forks.recent_window_tokens`에는 fork를 열 때 실제 적용한 설정값을 기록한다. 이후 설정이 바뀌어도 그 fork의 초기 창 크기를 감사할 수 있다.

#### Supervisor DB

```sql
CREATE TABLE nodes (
  node_id TEXT PRIMARY KEY,
  advertise_addr TEXT NOT NULL,
  last_seen_at TEXT NOT NULL
);

CREATE TABLE agents (
  agent_id TEXT PRIMARY KEY,
  node_id TEXT NOT NULL,
  pid INTEGER,
  generation INTEGER NOT NULL,
  listen_addr TEXT,
  state TEXT NOT NULL,
  heartbeat_at TEXT,
  version TEXT
);
```

Supervisor DB에는 대화, 메모리, 태스크 본문을 두지 않는다.

### 8.6 파일시스템 레이아웃

```text
$GORU_HOME/
  supervisor/
    supervisor.yaml
    registry.sqlite
    logs/
  agents/
    <agent_id>/
      agent.yaml
      identity/
        ROLE.md
      memory/
        INDEX.md
        profile.md
        categories/
        archive/
        tombstones/
        proposals/
      summary/
        main.md
        history/
      state/
        agent.sqlite
      blobs/
      worktrees/
      repos/
      browser/
        profile/
      vault/
      logs/
      run/
        agent.lock
        agent.sock
```

레이아웃 규칙:

- `$GORU_HOME/agents/<agent_id>/` 아래만 그 에이전트의 지식과 세션 상태다.
- 공유 `memory/` 디렉터리를 `$GORU_HOME` 루트에 두지 않는다.
- 에이전트 홈은 home node 로컬 디스크에 둔다.
- 백업은 에이전트 홈 단위로 수행한다.

### 8.7 gRPC 서비스 초안

```text
service SupervisorRegistry {
  rpc Register(RegisterRequest) returns (RegisterResponse);
  rpc Heartbeat(HeartbeatRequest) returns (HeartbeatResponse);
  rpc LookupAgent(LookupAgentRequest) returns (LookupAgentResponse);
}

service AgentControl {
  rpc DeliverOwnerMessage(OwnerMessage) returns (DeliverResponse);
  rpc Health(HealthRequest) returns (HealthStatus);
  rpc Drain(DrainRequest) returns (DrainResponse);
  rpc RunDreaming(DreamRequest) returns (DreamReport);
  rpc StopAll(StopAllRequest) returns (StopAllResponse);
}

service PeerSession {
  rpc Ask(PeerRequest) returns (PeerAck);
  rpc Cancel(PeerCancelRequest) returns (PeerCancelResponse);
  rpc DeliverResult(PeerResult) returns (PeerResultAck);
}
```

`PeerSession.Ask`는 수신 즉시 inbox 기록 후 ack를 반환한다. Fork 완료를 RPC 안에서 기다리지 않는다. 결과는 `DeliverResult`로 돌아온다. 이 비동기 계약이 Main Session 응답성을 유지한다.

### 8.8 관측

- 모든 로그에 `agent_id`, `generation`, `session_id`, `turn_id`, `fork_id`, `task_id`를 가능한 범위에서 붙인다.
- 메트릭: 턴 지연, compaction 횟수, fork 수, 태스크 상태 전이, Dreaming 성공/보류, 재시작 횟수, 토큰 사용량.
- 기본 로그 레벨에서 프롬프트 전문과 도구 원문을 남기지 않는다.
- 소유자 진단 모드에서만 저널 조회 CLI로 원문을 본다.

---

## 9. 단계별 구현 로드맵

로드맵은 목표 G1–G6을 검증 가능한 단위로 나눈다. 각 단계의 완료는 데모가 아니라 아래 인수 기준으로 판정한다.

### 9.1 MVP

범위: 한 Linux 호스트, Supervisor 1개, 에이전트 프로세스 2개 이상, 로컬 CLI.

구현 항목:

- 단일 바이너리 `goru`와 subcommand
- Supervisor의 start/stop/health/restart/graceful shutdown
- 에이전트별 홈 디렉터리와 SQLite
- Main Session, 저널, 제공자 어댑터 1개
- `session.recent_window_tokens` 설정. 기본값 8000. 플래그·환경 변수·YAML
- idle/hard compaction과 summary memory
- 도구 출력 오프로드
- `Task` 도구, 상태 기계, version 잠금, `stop-all`
- 서브에이전트의 장기 메모리·요약 메모리 읽기
- 코딩 worktree 워커
- 1:1 `AskAgent`, 송신·수신 양측 Main Session fork, 인용문 반환
- 프로세스별 Markdown 메모리와 FTS 검색
- Dreaming 수동 실행과 기본 스케줄
- vault 참조와 로그 redaction
- 공유 메모리 경로가 존재하지 않음을 시작 시 검사

MVP 인수 기준:

| 목표 | 인수 기준 |
| --- | --- |
| G1 | 에이전트 프로세스 하나를 죽여도 다른 에이전트 Main Session이 계속 응답한다. Supervisor가 죽은 프로세스를 재시작하고, 재시작 후 저널에서 Main Session이 재개된다. `SIGTERM` drain이 저널에 기록된다. |
| G2 | Main Session이 `Task`를 호출한 직후 새 소유자 메시지에 답할 수 있다. 서브에이전트가 부모 에이전트의 summary와 장기 메모리를 검색해 작업에 사용한다. 다른 에이전트 메모리 경로 접근은 실패한다. |
| G3 | Dreaming이 대화에서 claim을 만들어 해당 에이전트 Markdown에만 기록한다. 다른 에이전트 홈과 `$GORU_HOME` 루트에 메모리 파일이 생기지 않는다. 소유자 편집 후 snapshot이 바뀌면 Dreaming이 덮어쓰지 않는다. |
| G4 | `--recent-window-tokens 4000`으로 띄운 fork의 초기 창이 4000으로 기록된다. 설정을 생략하면 8000이 적용된다. compaction 후 Main 컨텍스트가 summary와 recent window로 조립된다. |
| G5 | 에이전트 A가 B에게 질문하면 A와 B 프로세스에 각각 fork가 생기고, 각 fork 입력에 그 에이전트의 Main recent window와 메모리가 포함된다. 완료 후 A와 B의 Main Session에 인용문만 추가되고, fork 전문은 Main 컨텍스트에 들어가지 않는다. |
| G6 | 위 G2·G3·G5 기준이 Orca Bots 공백 B·C·A에 대한 대응으로 각각 통과한다. |

### 9.2 v1

범위: 일상 운영에 필요한 협업, 브라우저, 승인, 복구.

구현 항목:

- 그룹 룸. 멤버별 fork, mention, 룸 로그, `stop`
- informational inbox와 wake 우선순위
- hop·burst·토큰 예산
- 브라우저 워커와 에이전트 전용 지속 프로필
- 승인 게이트
- MCP 어댑터
- stall 감지와 `for_review` 승격
- Dreaming tidy-up, tombstone, forget
- 다중 노드 Supervisor 조회와 mTLS peer RPC
- 에이전트 홈 백업·복원 절차
- 소유자용 상태 HTTP 또는 CLI 대시보드

v1 인수 기준:

- 세 에이전트 그룹에서 mention handoff가 각 멤버 fork로 처리되고, 각 Main Session에는 인용문만 남는다.
- `stop-all`이 태스크, 워커, fork를 모두 취소하고 Main Session은 유지된다.
- 브라우저 프로필의 로그인 상태가 워커 재시작 뒤에도 유지되고, 다른 에이전트 프로필과 섞이지 않는다.
- 승인 없는 고위험 도구 호출이 실행되지 않는다.
- 노드 하나를 내려도 다른 노드의 에이전트는 동작하고, 내려간 노드의 peer 요청은 inbox에 남아 복구 후 전달된다.
- forget 이후 같은 claim이 새 근거 없이 Dreaming에서 되살아나지 않는다.

### 9.3 Distributed scale

범위: 여러 호스트에서 에이전트 팀을 안정적으로 운영.

구현 항목:

- 에이전트 재배치 절차. 홈 디렉터리 단위 이동
- Supervisor 재시작과 에이전트 생존
- 선택적 NATS wake fan-out. 저널은 계속 프로세스 로컬
- 제공자 다중 어댑터와 세션 재개
- 컨테이너 기반 코딩·브라우저 샌드박스
- 보존 정책, 디스크 압박 대응, 메트릭
- 장애 주입 테스트: 프로세스 kill, 디스크 full, peer timeout, Dreaming 중 종료

Distributed scale 인수 기준:

- 노드 장애 후 해당 노드 에이전트만 영향을 받고, 복구 후 generation이 증가한 상태로 재개된다.
- 에이전트 재배치 후 메모리·저널·브라우저 프로필이 그 에이전트 홈과 함께 이동하고, 다른 에이전트 데이터는 이동하지 않는다.
- 24시간 soak에서 Main Session 응답, Dreaming watermark, 태스크 상태가 유실 없이 유지된다.
- 공유 메모리 저장소를 도입하지 않은 상태로 목표 G1–G6이 유지된다.

### 9.4 단계별 비범위

- MVP에서 그룹 룸 UI, 모바일 클라이언트, 다중 제공자 자동 전환은 제외한다. 다만 fork·인용문·설정 가능한 recent window는 MVP에 포함한다. G5의 핵심이기 때문이다.
- v1에서 Kubernetes 오퍼레이터는 제외한다.
- Distributed scale에서도 공유 메모리 파일과 공유 세션 저장소는 도입하지 않는다.

---

## 10. 리뷰에서 검증할 열린 설계 질문

아래 항목은 초안이 결정을 내려 두었으나, 적대적 리뷰에서 깨질 수 있는 지점이다. 리뷰는 결정을 유지하거나, 목표와 원칙을 지키면서 더 나은 대안으로 교체해야 한다.

1. **양측 Fork의 비용.** 현재 결정은 송신 에이전트와 수신 에이전트가 각각 자기 Main Session을 fork하는 것이다. 짧은 informational 질문에서도 양측 fork가 필요한가, 아니면 수신 측 fork만으로 충분한 예외를 둘 것인가. 예외를 둔다면 P5의 “통신하는 에이전트가 자기 Main Session을 fork한다”는 규칙과 어떻게 맞출 것인가.
2. **Recent window와 룸 기록의 예산 충돌.** Fork 입력이 모델 한도를 넘을 때 룸 기록을 먼저 줄이는 현재 규칙이 그룹 협업 품질을 해치지 않는가.
3. **`inherit_recent` 기본값.** 서브에이전트 기본 컨텍스트에 Main recent window를 넣는 것이 비용과 누출 면에서 적절한가. `fresh_spec`을 기본으로 바꿔야 하는가.
4. **Dreaming 모델 비용.** 매일 실행이 소유자 비용 한도 안에 들어오는가. precheck만으로 충분한가.
5. **Summary memory와 장기 메모리의 경계.** 어떤 내용이 summary에 남고 어떤 내용이 Dreaming claim이 되어야 하는가. 중복이 컨텍스트를 낭비하지 않는가.
6. **인용문 길이 800 tokens.** 코딩 검토와 QA 보고에 충분한가. artifact 핸들만으로 Main Session이 다음 행동을 결정할 수 있는가.
7. **Supervisor 장애 시 에이전트 생존.** `agent_survive_supervisor_exit=true`가 중복 프로세스 위험을 키우지 않는가. lock 규칙만으로 충분한가.
8. **SQLite only 전략의 한계.** 에이전트 수가 늘고 노드가 여러 대가 될 때 Supervisor 간 조회만으로 디렉터리가 충분한가. Postgres를 디렉터리에만 도입할 시점은 언제인가.
9. **브라우저 로그인 헬퍼.** 비밀을 모델에 보여 주지 않으면서 로그인 실패를 어떻게 진단할 것인가.
10. **Hard forget과 저널 보존.** 메모리에서 잊은 내용이 저널 검색으로 다시 Main Session에 들어올 수 있다. 저널 검색에도 tombstone을 적용해야 하는가.
11. **그룹 룸의 소유자 가시성.** 룸 로그는 소유자가 읽을 수 있어야 한다. 룸 로그를 어느 프로세스 또는 Supervisor가 보관해야 프로세스 격리와 소유자 감사가 함께 성립하는가. 현재 초안은 룸 로그를 공유 지식이 아니라 전달 기록으로 보며, 보관 위치는 리뷰에서 확정해야 한다.
12. **토큰 추정기.** 제공자 tokenizer가 없을 때 보수적 추정만으로 recent window 8000을 안정적으로 지킬 수 있는가.
13. **동시 Dreaming과 Main 커밋.** 쓰기 lock 구간과 proposal 큐만으로 소유자 편집 충돌을 막을 수 있는가.
14. **코딩 워커의 메모리 읽기 구현.** 같은 프로세스 안의 서브에이전트 goroutine으로 둘지, 별도 worker 프로세스에 읽기 전용 메모리 뷰 RPC를 줄지. 후자는 P1의 에이전트 프로세스 경계와 P3의 접근성을 함께 만족해야 한다.
15. **MVP 제공자.** 첫 어댑터를 어떤 API로 고정할지. 구독 중단 이후에도 소유자가 실제로 쓸 수 있는 제공자여야 한다.

질문 11에 대한 초안 권고:

- 룸 로그는 룸을 만든 노드의 Supervisor가 아니라, 룸 전용 전달 로그로 둔다.
- 룸 로그에는 메시지와 인용 가능한 결과만 넣고, 멤버의 Main Session 본문과 장기 메모리는 넣지 않는다.
- 룸 로그는 공유 메모리가 아니다. 지식 원본은 각 에이전트 홈에 남는다.
- 이 권고가 P6과 충돌하는지는 리뷰에서 명시적으로 판정한다. 충돌한다면, 룸 로그를 각 멤버 프로세스에 복제하고 전달 프로토콜로 맞추는 대안을 검토한다.

---

## 11. 부록

### 11.1 원칙과 목표의 설계 반영 위치

| 원칙 또는 목표 | 반영 위치 |
| --- | --- |
| 목적: 구독 중단 후에도 멀티에이전트 워크플로우 유지 | §1.1, §3.4, §9 |
| G1 / P1 프로세스 단위 생명주기 | §2, §8.1, §8.6, §9.1 |
| G2 / P2 / P3 Task 위임과 서브에이전트 메모리 접근 | §5, §6.10, §9.1 |
| G3 / P4 / P6 Dreaming과 프로세스 격리 메모리 | §6, §8.5, §8.6, §9.1 |
| G4 / P7 compaction과 설정 가능한 recent window | §3.5–§3.10, §8.2, §9.1 |
| G5 / P5 양측 Main Session fork, recent window, 인용문 | §4, §8.7, §9.1 |
| G6 Orca Bots 공백 개선 | §1.6, §4.1, §5.2, §6.6 |

### 11.2 시작 시 불변조건 검사

에이전트 프로세스와 Supervisor는 시작 시 아래를 검사하고, 위반 시 시작을 거부한다.

- `$GORU_HOME/memory` 같은 공유 메모리 경로가 설정에 있으면 거부한다.
- 에이전트 홈이 다른 에이전트 홈 안에 있으면 거부한다.
- `session.recent_window_tokens`가 범위를 벗어나면 거부한다.
- 같은 `agent_id`의 lock이 이미 살아 있으면 두 번째 프로세스를 거부한다.
- vault 파일 권한이 느슨하면 거부한다.

### 11.3 예시 에이전트 설정

```yaml
agent:
  id: dev
  role: development
  node_id: node-a
  timezone: Asia/Seoul

session:
  recent_window_tokens: 8000
  compact_idle_after: 15m
  compact_soft_limit_tokens: 24000
  compact_hard_limit_tokens: 48000
  tool_output_inline_tokens: 1500
  follow_up_mode: steer

collab:
  max_hops: 6
  max_concurrent_forks: 3
  peer_budget_tokens: 32000
  peer_deadline: 10m
  citation_max_tokens: 800
  room_history_tokens: 4000

task:
  default_context_mode: inherit_recent
  coding_timeout: 60m
  stall_after: 5m

memory:
  search_mode: fts

dreaming:
  enabled: true
  schedule: "30 3 * * *"
  max_delete_ratio: 0.10
```

### 11.4 문서 변경 규칙

- 소유자 원칙 7개와 달성 목표 6개를 바꾸는 수정은 소유자 확인이 필요하다.
- 구현이 이 문서와 달라지면 문서를 먼저 고친다.
- 리뷰에서 기각된 대안은 §4.1처럼 이유와 함께 남긴다. 같은 논의를 반복하지 않기 위해서다.
