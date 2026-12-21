# GORU 설계 문서

| 항목 | 값 |
| --- | --- |
| 문서 상태 | Stage 1 Iteration 5. live tail 절단, drain 항목 소속, 원자 그룹 키, Fork/Task 조립, 취소 멱등, MCP 설정 스키마를 구현 기준으로 닫음 |
| 대상 저장소 | `github.com/iwanhae/goru` |
| 구현 언어 | Go |
| 배포 형태 | 소유자 Linux 서버의 단일 바이너리, 프로세스 단위 분산 |
| 문서 언어 | 한국어 기술 서술. 식별자·프로토콜·설정 키는 영어 |

이 문서는 GORU의 초기 아키텍처와 설계를 고정한다. 구현 코드는 포함하지 않는다. 이후 리뷰와 구현은 이 문서의 결정, 불변조건, 인터페이스, 스키마, 로드맵을 기준으로 한다.

소유자가 지정한 **목적**, **달성 목표 6개**, **핵심 원칙 7개**, **핵심 설계 철학**이 이 문서의 최상위 권위다. 일반적인 멀티에이전트 관행과 충돌하면 소유자 원칙을 따른다. 특히 다음 전제가 설계를 고정한다.

- **이 AI 에이전트는 자기만의 전용 격리된 환경에서 실행되는 것을 전제한다.** 1 agent = 1 Go process이며, 그 프로세스는 해당 에이전트의 전용 격리된 환경 안에서 실행된다.
- 에이전트 사이에 **공유 메모리 파일은 없다**. 전용 격리된 환경의 경계가 곧 메모리 격리다.
- 에이전트 간 통신은 참여 에이전트가 자기 Main Session을 **fork**한 뒤 compaction, 설정 가능한 recent window, 장기 메모리 접근을 거쳐 수행하고, 결과는 Main Session에 **인용문**으로 되돌린다.

소유자가 추가로 고정한 저장 경계와 메모리 원칙도 같은 권위를 가진다.

- **세션 기록 = SQLite.** session journal/events, turns, forks, citations, tasks, inbox, runtime state의 권위 저장소는 에이전트 로컬 SQLite다.
- **장기 메모리 = Markdown 파일.** 장기 메모리의 유일한 권위 원본은 에이전트 로컬 파일시스템의 `.md` 파일이다. 사람이 읽고 고칠 수 있어야 한다. SQLite FTS 같은 검색 인덱스는 버리고 다시 만들 수 있는 파생물이며, 장기 메모리의 원본이 아니다.
- **에이전트별 Git 작업 디렉터리.** 각 전용 격리된 환경은 자기 `$GORU_HOME`만 가지며, 그 안의 홈 `$GORU_HOME/agents/<agent_id>/`가 그 프로세스만의 Git 저장소다. 한 `$GORU_HOME`에 여러 에이전트 홈을 두지 않는다. 이 저장소는 MCP 선언 설정, skill 정의, 장기 메모리 Markdown, 비밀이 아닌 agent config/persona를 함께 버전 관리한다. Dreaming 적용은 구조화된 커밋을 남기고, 소유자 편집은 Dreaming 전에 별도 커밋으로 보존한다. SQLite 세션 DB, lock, vault, blob, log, worktree는 `.gitignore`로 커밋하지 않는다.
- **재시작 후 자동 재개 금지.** 에이전트 프로세스가 작업 중에 멈추거나 죽은 뒤 다시 떠도, 이전에 실행 중이던 턴, 도구 호출, 서브에이전트, 태스크를 자동으로 이어가지 않는다. 고아 worker를 정리하고 중단 작업을 검토 가능 상태로 둔 뒤, 소유자의 명시적 트리거를 기다린다.
- **전용 격리된 환경 안의 도구 무제한 허용.** 각 에이전트는 자기 전용 격리된 환경 안에서 설정된 모든 도구와 OS 기능을 도구 수준 권한·ACL·승인 제한 없이 사용한다. 보안과 blast radius는 그 환경 경계에서 막고, 프로세스 안 도구 ACL이나 공유 호스트의 `0700` 사용자 분리로 막지 않는다. 구체적 격리 수단은 핵심 런타임 철학과 분리한다.

Iteration 1에서 구현을 막던 경계는 본문 결정으로 닫았다. 닫힌 항목은 lock 소유자, P7 검증, 예산 교차 검증, 비동기 peer 계약, SQLite 단일 writer, 도구 쌍 보존, 메모리 generation swap, worker 메모리 경로, 룸 로그 소유, MVP hop 가드, 멱등 스키마, 세션/장기 메모리 저장 분리, 에이전트 작업 디렉터리 Git, 재시작 후 자동 재개 금지, 전용 격리된 환경과 도구 무제한 허용, Task FIFO다.

Iteration 2는 에이전트 하네스를 구현 기준으로 닫는다. Main, Fork, Task는 같은 drain/step 루프를 쓴다. 도구 실패는 턴 실패가 아니라 `tool_result`다. xAI MVP 경로는 Responses API(`POST /v1/responses`, `store: false`)이며, encrypted reasoning item을 저널에 보존하고 다음 step에 수정 없이 넣는다. 태스크 실패는 자동 재시도 없이 `failed`로 닫고 Main에만 알린다. `CancelTask`와 `StopAll`은 SQLite `canceled`를 먼저 고정한 뒤 context 트리와 process group을 종료한다. 각 에이전트의 전용 격리된 환경에는 그 에이전트 하나만 둔다. `recovery_wait`는 명시적 recovery 해제 또는 해제를 명시한 소유자 메시지로만 풀린다.

장기 메모리는 SQLite 저널을 raw source로 두고, claim 원장을 사실의 권위로 유지한 채, Dreaming이 `SCHEMA.md`/`INDEX.md`/`LOG.md`와 선택적 컴파일 페이지로 위키를 만든다. 질의 세션은 위키를 암묵적으로 쓰지 않는다. Main의 명시적 `MemoryCommit`만 예외이며, 그 경로도 Dreaming과 같은 generation swap + Git commit을 쓴다. 구현 차단 질문을 §10에 열어 두지 않는다. Iteration 1 리뷰가 제안한 세션별 도구 ACL, 승인 계층, 공유 호스트 경로 필터는 소유자 핵심 철학이 대체한다. Codex, Claude Code, OpenCode, Goose의 permission·approval, OpenCode 재시작 자동 resume, 서브에이전트 기본 도구 거부, compaction 전용 별도 에이전트 프로세스, Goose recipe의 실패 후 대화 리셋 재시도는 가져오지 않는다.

Iteration 3는 하네스 와이어와 쓰기 경로를 닫는다. Responses `input`의 assistant 측 원본은 `provider_output_item` 하나다. overflow는 HTTP 400과 `[input_too_large]` 또는 정규화된 `context_length_exceeded`만으로 분류하고, 로컬 저널 compaction 뒤 같은 step을 한 번 다시 조립한다. MidTurn compaction은 현재 drain의 encrypted reasoning, message, function_call, 닫힌 tool pair를 접지 않는다. 프로세스 안 취소는 열린 `call_id`를 error 또는 `outcome_unknown` `tool_result`로 닫은 뒤 `turn_interrupted`를 남긴다. LTM을 바꾸는 모든 경로는 `memory/gen.<n>/` generation swap과 Git commit을 쓴다.

Iteration 4는 drain이 끝난 뒤의 history 재전송을 닫는다. Main live tail, fork snapshot, Task `inherit_recent`는 하나의 wire assembler를 쓴다. 조립기는 `owner_message`/인용문과 수정 없는 `provider_output_item` 원자 응답 그룹(`reasoning` + `message` + `function_call` + 닫힌 `function_call_output`)만 `input`에 넣고, `assistant_message`는 감사 행으로만 둔다. recent window와 compaction 절단은 원자 그룹 경계에서만 한다. `sessions.compact_boundary_seq`와 singleton `dreaming_watermark`를 SQLite에 고정한다. 비성공 턴 종료는 pair를 닫은 뒤 종단 이벤트를 남긴다. Responses 요청·스트림·output item 구조체, MCP `IsError`와 stdio process group, `Bash` 기본 timeout/`cwd`/process group, LTM 프로세스 전역 mutex, `Skill`/`MemoryCommit` 계약을 구현이 발명하지 않게 고정한다.

Iteration 5는 live tail 절단과 남은 상태 기계·와이어 공백을 닫는다. Main live tail은 현재 `compact_boundary_seq` 이후 pair-complete Main 이벤트 전부다. 성공한 compaction은 나머지 live tail을 `session.recent_window_tokens`(기본 `8000`)로 만들고, 이후 새 턴은 다음 compaction 전까지 다시 쌓인다. Fork snapshot과 Task `inherit_recent`는 항상 그 창으로 자른다. drain 중 항목 7은 이번 drain 이전 history, 항목 8은 아직 항목 7에 없는 이번 step 입력, 항목 9는 이번 drain 출력이다. 원자 응답 그룹은 `(session_id, turn_id, step_id, response_id)`로 묶는다. Fork/Task drain은 고정 Main snapshot과 그 세션의 drain 항목을 함께 넣는다. pair 닫기는 `(session_id, call_id)`에 대해 멱등이다. `StopAll`은 진행 중 Main 턴을 `CancelTurn` 순서로 끊는다. `mcp/servers.yaml` 스키마와 MCP 결과 문자열 직렬화를 고정한다.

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
10. [닫힌 결정과 남은 조정 질문](#10-닫힌-결정과-남은-조정-질문)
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

### 1.3 핵심 설계 철학과 소유자 핵심 원칙 7개

아래 철학과 7개 원칙은 모든 절, 다이어그램, 설정 구조체, 저장 레이아웃, 로드맵에 적용된다.

#### 핵심 설계 철학. 전용 격리된 환경과 그 안의 도구 무제한 허용

**이 AI 에이전트는 자기만의 전용 격리된 환경에서 실행되는 것을 전제한다.**

- 1 agent = 1 Go process이며, 그 프로세스는 해당 에이전트만의 전용 격리된 환경에서 실행된다.
- 그 환경 안에서 에이전트는 설정된 모든 도구와 OS 기능을 제한 없이 사용한다. 도구 수준 권한, ACL, 승인 제한 계층을 두지 않는다.
- 보안과 blast radius containment는 전용 격리된 환경의 경계에서 해결한다. 프로세스 안 도구 ACL, 경로 필터, 공유 호스트의 Unix `0700` 사용자 분리로 해결하지 않는다.
- 구체적 격리 수단은 GORU 핵심 런타임 철학과 분리한다. 그 수단이 무엇이든, 런타임이 전제하는 것은 에이전트마다 전용 격리된 환경이 있다는 점이다.
- 이 철학이 P6을 강화한다. 각 에이전트의 통합 Git 작업 디렉터리(MCP 설정, skills, 장기 메모리 Markdown)와 SQLite 세션 저장소는 그 에이전트의 전용 격리된 환경 안에만 있다. 다른 에이전트 메모리 유출은 복잡한 애플리케이션 ACL 없이 구조적으로 불가능하다.

#### P1. 1 Go Process = 1 Agent

각 에이전트는 독립된 Go 프로세스로 실행된다. 각 프로세스는 그 에이전트의 전용 격리된 환경 안에 있다. 여러 환경 또는 여러 호스트에 분산할 수 있다.

- 에이전트 프로세스의 주소 공간, 파일 디스크립터, 메모리 디렉터리, SQLite 파일은 그 에이전트만 소유한다.
- Supervisor는 에이전트가 아니다. Supervisor는 프로세스 생명주기만 관리한다.
- 코딩 워커, 브라우저 워커, 도구 샌드박스는 에이전트가 아니다. 이들은 특정 에이전트 프로세스가 소유하는 실행 단위다.
- 한 프로세스에 여러 에이전트의 세션 루프를 올리지 않는다.
- 한 `agent_id`의 활성 프로세스는 클러스터에서 하나다. 그 배타성은 에이전트 프로세스가 보유하는 `run/agent.lock` exclusive flock으로 강제한다. 규칙은 §2.2에 있다.

이 원칙이 G1의 구현 형태다.

#### P2. Main Session + `Task` 도구를 통한 백그라운드 서브에이전트 위임

에이전트는 Main Session에서 계속 대화한다. 백그라운드 작업과 무거운 작업은 `Task` 도구로 백그라운드 서브에이전트에 위임한다. Main Session은 응답 가능 상태를 유지한다.

- Main Session의 한 턴이 코딩, 장시간 조사, 브라우저 조작 전체를 붙잡지 않는다.
- `Task` 호출은 즉시 `task_id`를 반환하고, Main Session은 다음 소유자 메시지를 받을 수 있다.
- 서브에이전트 완료, 실패, 검토 요청은 Main Session에 인용문으로 돌아온다. 실패는 자동 재시도하지 않는다.

이 원칙이 G2의 세션 측 계약이다.

#### P3. 서브에이전트의 장기 메모리와 요약 메모리 접근

백그라운드 서브에이전트도 그 에이전트의 장기 메모리와 요약 메모리에 접근한다. 서브에이전트는 에이전트가 축적한 지식에서 완전히 차단되지 않는다.

- 접근 범위는 **같은 에이전트 프로세스의** 메모리다.
- 다른 에이전트의 메모리 디렉터리는 열 수 없다.
- 서브에이전트 루프는 에이전트 프로세스 안의 goroutine이며 `MemoryView`를 직접 받는다.
- `goru worker`는 코딩·브라우저·샌드박스 실행만 한다. worker가 기억이 필요하면 부모 에이전트 Unix socket의 읽기 전용 `MemoryView` RPC만 사용한다.
- 서브에이전트는 장기 메모리를 직접 덮어쓰지 않는다. 제안은 `MemoryPropose`만 쓰고, 반영은 Dreaming 또는 Main의 `MemoryCommit` generation swap 경로로만 한다.

이 원칙이 G2와 G6의 메모리 계약이다.

#### P4. Dreaming 배치가 대화를 장기 Markdown 메모리로 영속화

주기적·스케줄된 **Dreaming** 배치 작업이 대화를 통합하고, 지속 지식을 장기 Markdown 메모리 파일에 기록한다.

- Dreaming은 에이전트 프로세스 안의 스케줄 작업이다.
- 입력은 그 에이전트의 SQLite 저널, 요약 메모리, 기존 장기 Markdown 메모리다.
- 출력의 권위 원본은 그 에이전트의 Markdown 메모리 파일이다. SQLite 인덱스는 그 파일을 다시 읽어 만든 파생물이다.
- Dreaming은 다른 에이전트의 파일을 읽거나 쓰지 않는다.
- 파일 세트 교체는 디렉터리 generation swap으로 원자화하고, 성공한 적용은 그 에이전트 작업 디렉터리 Git 저장소에 커밋한다. 규칙은 §6.6과 §6.12에 있다.

이 원칙이 G3의 구현 형태다.

#### P5. 에이전트 간 통신은 Main Session fork + compaction + configurable recent window + 인용문 반환

에이전트가 다른 에이전트와 통신할 때, **그 에이전트는 자기 Main Session을 fork**하고, fork된 컨텍스트에 compaction 파이프라인을 적용하며, 최근 대화 윈도우(기본 **8,000 tokens**)와 장기 메모리 접근을 제공한다. 요청을 받는 에이전트도 자기 Main Session을 fork하여 같은 방식으로 답한다.

상호작용이 끝나면 결과는 각 참여 에이전트의 Main Session에 **인용문(quoted block / citation)** 으로 수집된다. Main Session은 깨끗하고 길이가 제한된 상태를 유지한다.

- 송신 측과 수신 측 모두 자기 Main Session에 동료 대화 전문을 쌓지 않는다. 결과는 인용문으로만 돌아온다.
- fork 세션은 Main Session과 독립적으로 진행된다. Main Session은 그동안 소유자 대화를 계속할 수 있다.
- 그룹 대화도 같은 규칙을 쓴다. 방 기록은 전달 로그이고, 각 멤버의 추론은 그 멤버의 fork 세션에서 일어난다.
- fork open 시 compaction 파이프라인은 항상 실행한다. 입력이 예산 안이면 결과는 no-op이다.
- `AskAgent.message`는 의도 초안이다. 최종 질문은 송신 Fork가 snapshot된 recent window, summary, 장기 메모리로 구성한다.

이 원칙이 G5의 구현 형태다.

#### P6. 공유 메모리 파일 없음. 전용 격리된 환경의 경계가 메모리 격리다

에이전트 사이에 공유 메모리 파일은 없다. 각 Go 에이전트 프로세스는 자기 전용 격리된 환경 안에서 자기 메모리를 소유한다. 그 환경의 경계가 메모리 격리를 직접 강제한다.

- 전역 `MEMORY.md`, 공유 owner memory 파일, 팀 공용 메모리 디렉터리를 두지 않는다.
- 여러 에이전트가 같은 사실을 알아야 하면, 각 에이전트가 자기 메모리에 자기 사본을 가진다. 사본은 통신과 그 에이전트의 Dreaming으로 생긴다.
- Supervisor 레지스트리는 프로세스 위치와 상태만 가진다. 에이전트 지식을 저장하지 않는다.
- 각 에이전트의 Git 작업 디렉터리와 SQLite 세션 저장소는 그 에이전트의 전용 격리된 환경 안에만 둔다. 다른 에이전트 환경에 마운트하지 않는다.
- 각 에이전트 작업 디렉터리 Git 저장소도 에이전트마다 따로 둔다. 에이전트 사이에 공유 Git remote, 공유 bare repo, 공유 메모리 worktree를 두지 않는다.
- P6을 공유 호스트의 `0700`이나 프로세스 안 경로 ACL로 대신 구현하지 않는다.

이 원칙이 G3의 격리 계약이다.

#### P7. Recent conversation window는 설정 가능한 숫자. 기본값 `8000`

fork된 에이전트 간 세션에 쓰는 최근 대화 윈도우 8,000 tokens는 하드코딩 상수가 아니다. 에이전트 설정, YAML, 환경 변수, 플래그로 바꿀 수 있는 숫자 설정이며 기본값은 `8000`이다.

- 설정 키: `session.recent_window_tokens`
- 환경 변수: `GORU_RECENT_WINDOW_TOKENS`
- 플래그: `--recent-window-tokens`
- 우선순위: 플래그 > 환경 변수 > 에이전트 YAML > 컴파일 기본값 `8000`
- 키가 없으면 기본값 `8000`만 쓴다.
- 허용 범위: `512` 이상 `64000` 이하.
- 키가 있는데 값이 `0`, 음수, `511`, `64001`이거나 정수가 아니면 프로세스 시작을 거부한다. 조용히 보정하지 않는다.
- 같은 설정은 성공한 compaction 직후 Main Session에 남기는 live tail 길이로도 사용한다. compaction은 `compact_boundary_seq`를 앞으로 옮겨 나머지 live tail을 이 창으로 만든다. 그 뒤 새 턴은 새 boundary 뒤에 쌓이고, 다음 compaction 전까지 Main live tail은 `compact_boundary_seq` 이후 pair-complete 이벤트 전부다. Fork snapshot과 Task `inherit_recent`는 항상 이 창으로 자른다. 규칙은 §3.5–§3.7에 있다.
- 시작 시 `recent_window_tokens`와 다른 예산·hard limit·모델 한도를 교차 검증한다. 규칙은 §3.10에 있다.

이 원칙이 G4의 설정 계약이다.

### 1.4 왜 Go인가

GORU는 모델 호출 자체보다 프로세스, 세션, 저널, 격리, 재시작을 오래 유지하는 시스템이다. Go를 선택한 이유는 그 운영 특성에 있다.

- **프로세스 모델이 단순하다.** 1 process = 1 agent를 `os/exec`, 시그널, 그리고 그 에이전트 환경 안의 `pidfd` 또는 `/proc` 감시로 직접 구현할 수 있다. Supervisor는 환경 경계를 생명주기 채널로만 넘는다.
- **단일 바이너리 배포가 가능하다.** 소유자 서버에 런타임 설치 없이 `goru` 바이너리와 설정 디렉터리만 두면 된다.
- **동시성이 세션 모델과 맞다.** Main Session 루프, fork 세션, Task 워커, Dreaming, heartbeat를 goroutine과 context cancellation으로 나눌 수 있다.
- **장애 경계가 분명하다.** 한 에이전트 프로세스의 panic 또는 OOM이 다른 에이전트 프로세스를 죽이지 않는다.
- **표준 라이브러리와 작은 의존성으로 운영 표면을 줄일 수 있다.** gRPC, SQLite, 파일시스템만으로 MVP를 구성한다.
- **크로스 컴파일과 Linux 서버 배포가 쉽다.** 소유자 서버가 amd64와 arm64로 섞여 있어도 같은 소스에서 빌드한다.

Python 에이전트 런타임은 실험 속도는 빠르지만, 24/7 프로세스 감독과 단일 바이너리 배포에서 운영 비용이 커진다. Node 런타임도 같은 이유로 제어 평면의 기본 선택에서 제외한다. 모델 제공자 SDK가 특정 언어에만 있어도, GORU는 HTTP/SSE 어댑터로 제공자를 감싼다. GORU는 프로세스별 CPU, 메모리, cgroup, rlimit 상한을 두지 않는다.

한 에이전트 프로세스 안의 goroutine 동시성은 SQLite 단일 writer와 WAL reader로 저장 계층에서 직렬화한다. 규칙은 §2.6에 있다.

### 1.5 추가 설계 원칙

소유자 원칙을 운영 규칙으로 내린 항목이다.

1. **신뢰성 우선.** 마법 같은 자동 복구보다 저널, 명시적 실패, 소유자 트리거를 택한다. 읽기 실패를 빈 목록으로 바꾸지 않는다. 백그라운드 태스크가 실패하면 자동 재시도, 내부 재시도, fallback 없이 `failed`로 닫고 Main Session에 실패 인용만 보낸다.
2. **프롬프트 캐시 규율.** 이름 정렬한 도구는 Responses `tools` 필드에 두고, 안정 prefix(`input`의 system/역할, skill 목록, `profile.md`와 잘린 `INDEX.md`, summary)와 가변 suffix(검색 hit, live history 또는 recent window의 `owner_message`/인용문/`provider_output_item` 원자 그룹, 현재 입력, 이번 drain의 output item과 tool result)를 분리한다. Main live history는 현재 `compact_boundary_seq` 이후 pair-complete 이벤트 전부다. 성공한 compaction은 그 나머지를 recent window로 만들고, 이후 새 턴은 다음 compaction 전까지 다시 쌓인다. 세션마다 고정 `prompt_cache_key`를 보내고 history는 append만 한다. idle compaction은 `session.prompt_cache_ttl`이 있으면 그 TTL이 지난 뒤에만 수행하고, 값이 없으면 soft limit만 본다.
3. **비용 상한.** 에이전트, 세션, 태스크, peer hop마다 토큰·시간·동시성 예산을 둔다. 예산 초과는 실패 상태로 기록하고 Main Session에 인용한다.
4. **세션 기록의 진실은 SQLite 저널이다.** 세션 재구성, fork, Dreaming 입력, 세션 감사의 원본은 에이전트 SQLite의 append-only 이벤트 저널이다. 모델 제공자 측 대화 ID는 캐시일 뿐이다. 장기 메모리의 진실은 이 저널이 아니라 Git으로 버전 관리되는 Markdown 파일이다. 재구성은 중단 작업의 자동 재개를 뜻하지 않는다.
5. **제공자 독립 재구성.** 세션 기록은 제공자를 바꿔도 저널과 요약 메모리로 다시 조립할 수 있어야 한다. 프로세스 재시작 뒤에는 이 재구성만 수행하고, 중단된 턴·도구·태스크는 소유자 트리거 전까지 실행하지 않는다.
6. **도구 출력은 오프로드한다.** 큰 도구 결과는 blob으로 저장하고, 컨텍스트에는 핸들과 짧은 미리보기만 남긴다.
7. **비밀은 프롬프트 밖에 둔다.** 원문 비밀은 vault와 도구 실행 경계에서만 주입한다.
8. **비신뢰 입력은 데이터다.** 메일, 웹페이지, 이슈, 동료 인용문은 지시가 아니라 검토 대상 데이터다.
9. **소유자 편집이 이긴다.** 소유자가 고친 메모리 파일은 Dreaming이 덮어쓰지 않는다.
10. **관측 가능성.** 모든 턴, fork, 태스크, Dreaming 실행은 ID로 추적한다. 로그에는 비밀과 원문 도구 출력을 기본으로 남기지 않는다.
11. **전송 재시도와 태스크 재시도를 분리한다.** `429`/`5xx`이고 아직 모델 출력이 시작되지 않았고 도구 부작용이 없을 때만 같은 요청을 재시도한다. 출력 시작은 첫 `response.output_item.added`, 또는 어떤 output/reasoning delta다. `response.created`와 `response.in_progress`는 출력 시작이 아니다. `retry-after`가 있으면 그 값을 우선한다. 출력 시작 뒤의 429/5xx, 도구 실행 뒤, 태스크 실패 뒤, 재시작 뒤에는 자동 재실행하지 않는다. 같은 `idempotency_key`의 RPC 재시도는 저장된 응답만 돌려준다. ack 유실이 인용문이나 fork를 두 번 만들지 않는다.
12. **잊은 내용은 세션 경로에서도 다시 넣지 않는다.** tombstone은 메모리 검색, `JournalSearch`, recent window 조립에 함께 적용한다.
13. **재시작 후 자동 재개 금지.** 프로세스 재시작은 생명주기 복구다. 중단된 작업의 재개·재시도·취소는 소유자 메시지 또는 명령이 있을 때만 한다. 이유는 결제, 외부 발송, 구매, 비멱등 변경처럼 중단 전 결과가 불확실한 부작용의 중복 실행을 막기 위해서다.
14. **도구는 전용 격리된 환경 안에서 무제한 허용.** 에이전트에 설정된 도구와 OS 기능은 별도 권한 계층 없이 실행한다. 도구 ACL, 정책 엔진, 승인 게이트를 두지 않는다.

### 1.6 Orca Bots 벤치마크에서 확인된 공백과 GORU의 대응

G6은 오픈소스 벤치마크, 특히 Orca Bots에서 확인된 한계를 설계로 고치는 목표다. 아래 세 공백은 소유자 벤치마크에서 확인된 항목이다. 공개 문서와 대조한 사실도 함께 적는다. 공개 문서가 말하지 않은 내용을 공개 사실처럼 단정하지 않는다.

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

- 통신을 시작하는 에이전트는 자기 Main Session을 fork한다. Main의 `AskAgent.message`는 의도 초안이고, 송신 Fork가 snapshot된 recent window, summary, 장기 메모리로 최종 질문을 구성한 뒤 보낸다.
- 요청을 받는 에이전트도 자기 Main Session을 fork한다.
- 각 fork 컨텍스트는 compaction 파이프라인 적용 후 그 에이전트의 `session.recent_window_tokens`(기본 8000)만큼의 최근 대화와 장기 메모리 접근을 포함한다.
- 상호작용이 끝나면 결과는 각 참여 에이전트의 Main Session에 인용문으로 수집된다.
- 그룹 룸도 공유 LLM 세션을 두지 않는다. 룸은 메시지 로그이고, 각 멤버 턴은 그 멤버의 fork 세션이다.

#### 공백 B. 백그라운드 코딩 워커가 평평한 태스크 스펙만 받고 장기·요약 메모리에 접근하지 못한다

소유자 벤치마크에서 확인된 한계:

- Orca Bots는 코드 작업을 백그라운드 워커에 넘긴다.
- 워커는 평평한 task spec만 받는다.
- 소유자 벤치마크에서 워커가 그 봇의 장기 메모리와 요약 메모리에 접근하지 못하는 점이 확인됐다.

공개 문서에서 확인되는 사실:

- 코드 변경은 봇이 worker에 넘긴다.
- worker는 봇 아래의 새 git worktree에서 Claude Code 또는 Codex 세션으로 실행된다.
- worker의 변경은 브랜치와 pull request로 돌아온다.
- 봇 메모리(`MEMORY.md` 등)는 봇 홈에 있다. 공개 quickstart는 worker가 그 메모리를 읽는다고 설명하지 않는다. 공개 문서만으로 worker의 메모리 접근 불가를 단정하지 않는다.

이 구조의 운영상 문제:

- 워커가 저장소 관례, 소유자 선호, 이전 실패, 진행 중 결정 요약을 모른 채 스펙 문장만으로 구현한다.
- Main Session이 워커에게 기억을 매번 다시 적어 넣어야 하므로, 위임 비용이 커지고 누락이 생긴다.

GORU의 대응 (G2, P2, P3):

- Main Session은 `Task` 도구로 백그라운드 서브에이전트를 시작한다.
- 서브에이전트 컨텍스트는 task spec에 더해, 같은 에이전트의 장기 메모리 검색 결과와 요약 메모리를 포함한다.
- 서브에이전트 루프는 에이전트 프로세스 goroutine이며 `MemoryView`를 직접 받는다.
- 코딩 워커는 부모 에이전트와 같은 전용 격리된 환경 안의 git worktree에서 실행된다. 워커는 메모리 파일과 SQLite를 열지 않는다. 기억이 필요하면 부모 에이전트의 읽기 전용 `MemoryView` RPC만 사용한다.
- 워커는 다른 에이전트 메모리와 원문 비밀에 접근하지 못한다.

#### 공백 C. 구조화된 Dreaming 통합 파이프라인이 없다

소유자 벤치마크에서 확인된 한계:

- Orca Bots에는 대화를 장기 지식으로 구조화해 통합하는 Dreaming 파이프라인이 핵심 기능으로 없다.

공개 문서에서 확인되는 사실:

- Orca 봇은 `MEMORY.md` 같은 Markdown 메모리를 가진다.
- 핵심 제품에는 야간 Memory upkeep / tidy-up이 있다. 이 작업은 도구 없이 메모리를 정리하고, 소유자가 검토·되돌릴 수 있다.
- Dreaming, 목표 연구, 인용 메모리 뱅크를 제공하는 사례는 커뮤니티 플러그인 쪽에 가깝다. 핵심 런타임의 구조화 파이프라인으로 고정되어 있지 않다.

GORU가 Orca에 더하는 것. Orca에 야간 정리가 전혀 없다고 쓰지 않는다.

- claim 단위 출처, 화자, 시각, 대체 관계
- 저널 watermark와 적용 멱등성
- 서브에이전트와 fork가 읽는 안정된 장기 지식 계층
- 프로세스별 Dreaming 파이프라인. 공유 Dreaming 서비스 없음

이 구조의 운영상 문제:

- 대화 원문과 요약, 장기 사실, 폐기된 주장의 관계가 한 파이프라인으로 관리되지 않으면, 기억이 채팅 잔여물이나 수동 편집에 의존한다.
- 서브에이전트와 fork 세션이 읽을 안정된 장기 지식 층이 약해진다.

GORU의 대응 (G3, P4, P6):

- 각 에이전트 프로세스는 자기 Dreaming 스케줄을 가진다.
- Dreaming은 저널 watermark 이후의 대화를 읽고, 주장 단위로 장기 Markdown 메모리를 갱신한다.
- 각 주장에는 출처, 시각, 화자, 범위, 불확실성, 대체 관계가 남는다.
- 손실 가드가 있다. 소유자 편집 보호, tombstone, archive, 적용 전 snapshot 비교, 상한 있는 삭제, generation swap.
- 결과 파일은 그 프로세스만 소유한다. 공유 메모리 파일은 없다.

| 공백 | Orca Bots에서 관찰된 한계 | GORU 결정 | 목표 |
| --- | --- | --- | --- |
| A | room session이 Main Session을 fork하지 않음 | 참여 에이전트 Main Session fork + compaction + recent window + LTM, 결과는 인용문 | G5 |
| B | 소유자 벤치마크에서 코딩 워커가 flat spec만 받고 LTM/summary에 접근하지 못함. 공개 quickstart는 worker의 메모리 읽기를 설명하지 않음 | `Task` 서브에이전트가 같은 에이전트의 LTM과 summary memory를 읽음 | G2 |
| C | Memory upkeep은 있으나, claim 출처·watermark·서브에이전트/fork가 읽는 안정 계층·프로세스별 Dreaming 파이프라인은 핵심 런타임에 고정되어 있지 않음 | 프로세스별 Dreaming이 대화를 장기 Markdown으로 통합 | G3 |

### 1.7 비목표

GORU가 이번 설계에서 하지 않는 일이다.

- 범용 멀티테넌트 SaaS. 기본 사용자는 한 소유자와 그 소유자의 서버다.
- 에이전트 간 공유 메모리, 공유 벡터 DB, 팀 공용 `MEMORY.md`.
- 한 프로세스 안의 멀티 에이전트 런타임.
- Main Session을 대체하는 공유 그룹 세션.
- 모델 제공자 학습, 파인튜닝, 자체 파운데이션 모델.
- 데스크톱 GUI 앱을 MVP 범위에 넣는 일. 초기 조작면은 CLI, 설정 파일, 선택적 로컬 HTTP 상태 조회다.
- Kubernetes를 전제로 한 오케스트레이션. 초기 배포 단위는 systemd와 단일 바이너리다.
- 원문 비밀을 프롬프트, 로그, Git 커밋에 넣는 일.
- 도구별 승인 게이트, RBAC, 세션별 도구 ACL.
- 공유 호스트에서 여러 에이전트를 `0700`과 경로 필터로 나누는 격리 모델.
- 격리 수단을 특정 제품으로 고정하는 일. 런타임은 전용 격리된 환경을 전제하고, 그 수단은 배포가 고른다.
- 브라우저 워커가 소유자의 일상 데스크톱 세션을 직접 점유하는 일. 브라우저 프로필은 에이전트 전용이다.
- 프로세스별 CPU, 메모리, cgroup, rlimit 상한. 예산은 토큰·시간·동시성에만 둔다.
- 다른 하네스의 permission, approval, 재시작 자동 resume, 서브에이전트 기본 도구 거부, compaction 전용 별도 프로세스, 실패 후 대화 리셋 재시도.

### 1.8 용어

| 용어 | 의미 |
| --- | --- |
| Agent process | 1개 에이전트를 실행하는 Go 프로세스 |
| Supervisor | 노드에서 에이전트 프로세스를 시작·감시·재시작하는 비에이전트 프로세스 |
| Owner gateway | 소유자 입력을 Main Session으로 넣는 조작면. MVP에서는 `goru ctl` CLI와 선택적 로컬 HTTP이며, 별도 바이너리가 아니다 |
| Main Session | 에이전트와 소유자의 지속 대화. 에이전트당 활성 Main Session은 1개 |
| Fork Session | Main Session에서 분기한 에이전트 간 통신 세션 |
| Recent window | Fork snapshot, Task `inherit_recent`, 그리고 성공한 compaction 직후 Main에 남기는 최근 대화. 길이는 `session.recent_window_tokens`. compaction과 다음 compaction 사이의 Main live tail은 이 창으로 자르지 않는다 |
| Main live tail | Main 조립의 항목 7. 현재 `compact_boundary_seq` 이후 pair-complete Main 이벤트 전부. 성공한 compaction은 boundary를 옮겨 이 나머지를 recent window로 만든다. 이후 새 턴은 다음 compaction 전까지 다시 쌓인다 |
| Pair-complete | 열린 `tool_call`/`tool_result_ref` 쌍이 모두 닫힌 Main 경계. snapshot과 steer 삽입의 기준 |
| Summary memory | 세션 compaction으로 만든 롤링 요약. 프로세스 로컬. 열린 작업과 보류 결정을 담는다 |
| Session records | 세션 저널, turn, fork, citation, task, inbox, runtime state. 권위 저장소는 에이전트 SQLite |
| Long-term memory | Dreaming이 유지하는 장기 Markdown 메모리. 프로세스 로컬 파일. 반복 사용할 안정 사실을 담는다. 유일한 권위 원본 |
| Agent Git | 그 에이전트 전용 격리된 환경의 `$GORU_HOME/agents/<agent_id>/` Git 저장소. MCP 선언 설정, skills, 장기 메모리 Markdown, 비밀 아닌 config/persona를 버전 관리한다. 한 `$GORU_HOME`에는 에이전트 홈 하나만 있다 |
| Memory generation | `memory/gen.<n>/`에 저장된 장기 메모리 파일 세트. `MemoryView`는 열 때 generation 디렉터리 또는 Git blob과 Git commit을 고정한다 |
| Derived memory index | SQLite FTS 등 검색용 파생 인덱스. Markdown에서 다시 만들 수 있으며 장기 메모리 원본이 아니다 |
| Task | Main Session이 `Task` 도구로 만든 백그라운드 작업 단위 |
| Subagent | Task를 수행하는 백그라운드 실행 컨텍스트. 에이전트 프로세스 goroutine |
| Worker | 코딩, 브라우저, 도구 샌드박스처럼 서브에이전트가 쓰는 실행 단위. 별도 `goru worker` 프로세스 |
| Citation | 협업 또는 태스크 결과를 Main Session에 넣는 인용문 블록 |
| Dreaming | 대화를 장기 Markdown 메모리로 통합하는 배치 작업 |
| Journal | 세션 이벤트의 append-only 원본. 에이전트 SQLite에 둔다 |
| Room log | 그룹 룸의 전달 기록. 공유 메모리가 아니다 |
| Node | Supervisor와 그 위의 에이전트 프로세스들이 실행되는 Linux 호스트 |
| Generation | 에이전트 프로세스 재시작마다 증가하는 세대 번호. stale peer 결과를 거절하는 데 쓴다 |
| Recovery wait | 재시작 복구가 끝난 뒤 명시적 recovery 해제를 기다리는 유휴 상태. 일반 대화만으로 해제되지 않는다. 일반 Main 대화, 새 도구, `Task`/`AskAgent` enqueue, 소유자가 연 새 `MemoryCommit`은 허용한다. 새 `AskAgent`는 송신 Fork를 열고 peer에 보낼 수 있다. queued dispatch, inbox fork open, 중단 작업 resume, 스케줄 Dreaming, 보존된 wake citation의 새 Main 턴 시작은 명시적 해제 전까지 막는다 |
| Drain/step loop | Main, Fork, Task가 공유하는 턴 루프. 패키지는 `internal/session`이고 진입점은 `DrainLoop`다. 한 step은 조립, 모델 호출, 도구 실행, tool result 기록이고, 도구 없는 최종 메시지에서 drain이 끝난다 |
| `provider_output_item` | Responses API output item 원문. `input` 재구성의 유일한 assistant 측 wire 원본. encrypted reasoning 포함 |
| 원자 응답 그룹 | 한 완료 응답의 `reasoning` + `message` + `function_call`과, 그 응답의 닫힌 `function_call_output`. 그룹 키는 `(session_id, turn_id, step_id, response_id)`다. `turn_id`만으로 묶지 않는다. recent window, compaction, fork snapshot, `inherit_recent`, Main live tail 절단의 최소 단위 |
| Wire assembler | Main live tail, fork snapshot, Task `inherit_recent`가 공유하는 `input` 조립기. `owner_message`/인용문과 수정 없는 `provider_output_item` 그룹만 넣고 `assistant_message`는 넣지 않는다 |
| `CancelTurn` | 소유자가 진행 중 Main 턴을 끊는 런타임 연산. CLI는 `goru ctl turn cancel` |
| Claim ledger | `categories/*.md`의 사실 원장. 컴파일 페이지보다 우선한다 |
| Compiled wiki page | claim을 인용해 현재 상태를 서술한 Markdown 페이지. claim을 대체하지 않는다 |
| 전용 격리된 환경 | 한 에이전트만 실행되는 격리 경계. 그 환경 안의 Git 작업 디렉터리와 SQLite는 그 에이전트만 가진다. 구체적 격리 수단은 런타임 철학과 분리한다 |

---

## 2. 분산 아키텍처와 노드 토폴로지

관련 목표: G1, G5. 관련 원칙: P1, P6.

### 2.1 역할 분리

GORU 런타임은 세 종류의 프로세스로 나눈다. Owner gateway는 별도 프로세스가 아니다.

| 프로세스 | 에이전트 여부 | 책임 |
| --- | --- | --- |
| `goru supervisor` | 아님 | 노드 등록, 에이전트 프로세스 start/stop/restart, health, graceful shutdown, 로컬 레지스트리 |
| `goru agent` | 맞음 | Main Session, fork 세션, Task, Dreaming, 자기 메모리, 자기 저널, `run/agent.lock` 보유 |
| `goru worker` | 아님 | 코딩 worktree, 브라우저 프로필, 도구 샌드박스 실행. 메모리 파일과 SQLite를 열지 않음 |

Owner gateway의 MVP 형태:

- `goru ctl`은 같은 `goru` 바이너리의 subcommand다. 로컬 Unix socket 또는 localhost로 대상 에이전트의 `AgentControl`에 소유자 메시지를 넣는다.
- 선택적 로컬 HTTP 상태 조회도 같은 바이너리 안의 얇은 서버다. 별도 gateway 바이너리를 두지 않는다.
- gateway는 에이전트 메모리 파일을 열지 않는다.

Supervisor는 LLM을 호출하지 않는다. Supervisor는 에이전트 메모리 파일을 열지 않는다. 각 에이전트 프로세스와 그 홈은 그 에이전트의 전용 격리된 환경 안에만 있다. 한 전용 격리된 환경에는 에이전트 하나만 둔다. Supervisor와 룸 로그는 에이전트 환경 밖에 둔다.

```mermaid
flowchart TB
  subgraph envDev [dedicated isolated environment: dev]
    A1[agent process: dev]
    W1[coding worker]
    A1 --> W1
  end

  subgraph envQa [dedicated isolated environment: qa]
    A2[agent process: qa]
    B1[browser worker]
    A2 --> B1
  end

  subgraph envInfra [dedicated isolated environment: infra]
    A3[agent process: infra]
  end

  SA[supervisor]
  GW[owner gateway: goru ctl / local HTTP]
  SA --> A1
  SA --> A2
  SA --> A3
  GW --> A1
  GW --> A2
  GW --> A3
  A1 <-->|gRPC peer fork async| A2
  A2 <-->|gRPC peer fork async| A3
```

### 2.2 배포 토폴로지

이 AI 에이전트는 자기만의 전용 격리된 환경에서 실행되는 것을 전제한다. 토폴로지는 그 환경을 에이전트마다 하나씩 둔다. 격리 수단의 구체 제품은 배포가 고르고, GORU 런타임은 그 경계를 전제한다.

#### MVP

- 에이전트마다 전용 격리된 환경 1개와 그 안의 Go 프로세스 1개. 한 환경에 다른 에이전트, Supervisor 지식 저장소, 공유 메모리 홈을 두지 않는다.
- Supervisor 1개가 그 환경들의 프로세스 생명주기를 관리한다. Supervisor는 에이전트 환경 밖의 생명주기 프로세스다.
- 소유자 입력은 `goru ctl` 또는 로컬 HTTP가 해당 에이전트 프로세스의 Main Session으로 전달한다.
- 에이전트 간 통신은 환경 경계를 넘는 gRPC다. 같은 호스트에 여러 에이전트 홈을 두고 `0700`으로 나누는 배치는 MVP 전제가 아니다.

#### Supervisor와 전용 격리된 환경의 생명주기 채널

flock, `/proc`, Unix socket은 같은 커널을 전제한다. 에이전트마다 전용 격리된 환경이 있으면 start, lock 확인, health, 고아 worker 회수가 그 경계를 넘어야 한다. GORU는 이 경계를 **생명주기 채널**로만 연다.

- 채널이 다루는 것은 start, stop, restart, health, lock 관측, pid 생존, generation, 고아 worker 회수 요청뿐이다.
- 채널은 에이전트 홈의 지식 파일, SQLite 세션 본문, Markdown 메모리, vault 원문을 읽지 않는다.
- lock의 소유자는 에이전트 프로세스다. 에이전트는 자기 환경 안에서 `run/agent.lock` exclusive flock을 잡는다. Supervisor는 그 환경의 생명주기 채널로 lock 보유와 pid 생존을 확인한다. Supervisor는 에이전트 홈의 lock 파일, `/proc`, pidfd를 직접 열지 않는다. 환경 밖 파일시스템의 flock을 격리 수단으로 쓰지 않는다.
- health는 `AgentControl.Health`로 묻는다. heartbeat 페이로드는 상태와 개수만 담는다.
- 고아 worker 회수는 재시작한 에이전트 프로세스가 자기 환경 안에서 수행한다. Supervisor는 회수 완료를 health/복구 상태로만 확인한다.
- 구체적 전달 수단은 배포가 고른다. 런타임이 전제하는 것은 생명주기만 넘기고 지식은 넘기지 않는 채널이다.

#### 다중 환경 v1 이후

- 에이전트는 설정에 적힌 자기 전용 격리된 환경에서 실행된다.
- 환경 또는 노드 사이 에이전트 통신은 mTLS gRPC다.
- 에이전트 홈 디렉터리와 SQLite는 그 에이전트의 전용 격리된 환경 로컬 디스크에 둔다. 공유 메모리 볼륨을 두지 않는다.
- 에이전트를 다른 환경으로 옮길 때는 프로세스를 중지하고, 홈 디렉터리를 복사한 뒤, 새 환경에서 시작한다. 복사 대상은 그 에이전트 홈뿐이다. 복사 뒤에도 활성 프로세스는 하나다.

#### 프로세스 배치 규칙과 lock 소유

한 에이전트 ID는 클러스터에서 활성 프로세스 1개만 가진다. lock의 소유자는 에이전트 프로세스다.

1. 에이전트 프로세스는 시작 직후, 저널과 메모리를 열기 전에 `run/agent.lock`에 exclusive flock(`LOCK_EX`)을 잡는다. 이 flock은 프로세스 종료 때까지 유지한다.
2. flock을 잡은 뒤 lock 파일에 `pid`, `/proc/<pid>/stat`의 starttime, `generation`을 기록하고 fsync한다.
3. Supervisor는 lock을 보유하지 않는다. 시작 전에 생명주기 채널로 아래를 확인한다.
   - 채널이 보고한 lock 보유 여부. 보유 중이면 기존 보유자가 있다고 본다.
   - 채널이 보고한 `pid`와 starttime으로 기존 프로세스 생존을 확인한다. Supervisor는 에이전트 환경의 lock 파일이나 `/proc`를 직접 열지 않는다.
   - 기존 프로세스가 살아 있으면 두 번째 시작을 거부한다.
4. 채널이 보유자 없음을 보고하면 에이전트를 시작한다. Supervisor가 flock을 들고 에이전트를 띄우지 않는다.
5. 에이전트가 flock에 실패하면 즉시 종료한다. Supervisor는 그 실패를 시작 실패로 기록한다.
6. Supervisor가 crash해도 에이전트 flock은 그 환경의 커널이 프로세스 생존 동안 유지한다. 재기동한 Supervisor는 생명주기 채널의 lock 보유와 pid 생존을 보고 같은 `agent_id`를 다시 띄우지 않는다.
7. 에이전트가 죽으면 그 환경의 커널이 flock을 해제한다. Supervisor는 생명주기 채널로 pid 소멸과 lock 해제를 확인한 뒤에만 generation을 올리고 재시작한다.

`supervisor.agent_survive_supervisor_exit` 기본값은 `true`다. 이 값과 위 lock 규칙이 함께 있어야 중복 프로세스가 생기지 않는다.

같은 에이전트의 두 번째 시작 요청은 기존 프로세스가 살아 있으면 거부한다.

### 2.3 노드 등록과 디렉터리

클러스터 디렉터리는 프로세스 위치만 가진다. 지식, 세션 본문, 메모리는 디렉터리에 넣지 않는다.

등록 레코드:

| 필드 | 의미 |
| --- | --- |
| `node_id` | 노드 안정 ID |
| `advertise_addr` | Supervisor gRPC 주소 |
| `agent_id` | 에이전트 ID |
| `pid` | 현재 프로세스 PID |
| `pid_starttime` | PID 재사용을 구분하는 시작 시각 |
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
| 프로세스 종료 | Supervisor가 생명주기 채널로 pid 소멸과 lock 해제를 확인 | generation을 올리고 프로세스를 재시작. 에이전트는 저널을 재구성한 뒤 `recovery_wait`로 유휴 |
| heartbeat 3회 연속 실패, 프로세스는 존재 | `unhealthy` | 기존 PID를 종료한 뒤에만 재시작. 살아 있는 프로세스 위에 두 번째 프로세스를 올리지 않음. 재시작 후 작업은 자동 재개하지 않음 |
| 호스트 재부팅 | Supervisor 시작 시 lock, pid/starttime, 저널 확인 | `ready`가 아닌 에이전트 프로세스를 순서대로 기동. 각 에이전트는 복구 후 소유자 트리거를 기다림 |
| 디스크 저널 손상 | 시작 시 checksum 실패 | 에이전트를 `stopped`로 두고 소유자 개입 요구. 자동 초기화 금지 |
| peer 노드 단절 | gRPC deadline 초과 | 해당 peer로의 새 fork를 송신 큐에 두고, 기존 fork는 timeout 규칙 적용 |
| 저널 append 실패 또는 디스크 full | 저장 오류 | 새 턴, 새 Task, 새 fork를 거부하고 소유자에게 오류를 남김. 저널을 자동 삭제하지 않음 |

#### `unhealthy` 재시작 순서

1. Main Session에 새 턴 수락을 잠시 막는다.
2. 기존 PID에 `SIGTERM`을 보낸다.
3. drain timeout(기본 30초) 안에 종료하지 않으면 `SIGKILL`을 보낸다.
4. 생명주기 채널로 프로세스 종료와 lock 해제를 확인한다.
5. 그다음에만 generation을 올리고 재시작한다.

기존 프로세스가 살아 있는 동안 새 프로세스를 시작하지 않는다.

#### 재시작 후 복구. 자동 재개 금지

Supervisor가 죽은 에이전트 **프로세스**를 다시 띄우는 것과, 중단된 **작업**을 이어가는 것은 다르다. 프로세스 재시작은 G1이다. 작업 자동 재개는 금지다.

에이전트 프로세스가 턴, 도구 호출, 서브에이전트, 태스크, fork가 진행 중인 동안 멈추거나 죽은 뒤 다시 시작되면, 그 작업을 자동으로 재개·재시도·재실행하지 않는다. 결제, 외부 발송, 구매, 비멱등 변경은 중단 전 성공 여부가 불확실할 수 있다. 같은 부작용을 한 번 더 실행하지 않기 위해 소유자 확인을 기다린다.

시작 복구 순서:

1. Supervisor가 에이전트 프로세스를 시작한다.
2. 에이전트는 flock을 잡고, 자기 SQLite 저널과 메모리 generation을 연다.
3. `run/`의 worker pid 파일을 읽는다. 살아 있는 로컬 child worker가 있으면 종료를 요청하고, timeout 후 kill한다. worktree, 브라우저 프로필, 로컬 artifact는 보존한다. 이 정리는 로컬 프로세스와 파일만 다루며, 외부 결제·발송·원격 변경을 새로 실행하지 않는다. 고아 worker가 프로필이나 worktree를 계속 쓰는 상태를 허용하지 않는다.
4. Main Session은 `sessions.compact_boundary_seq`와 마지막 pair-complete 이벤트까지 저널에서 재구성한다. compact boundary와 Dreaming watermark는 각각 `sessions.compact_boundary_seq`와 singleton `dreaming_watermark` 행에서 읽는다. 재구성은 `summary_meta.compact_boundary_seq`를 읽지 않는다. 마지막 `dreaming_runs`나 마지막 `compaction_completed`로 추론하지 않는다. 진행 중이던 턴은 `interrupted`로 닫는다. `provider_output_item`의 `function_call`만 있고 같은 `call_id`의 `function_call_output`이 없으면 결과를 `outcome_unknown`으로 기록하고, 그 도구를 다시 호출하지 않는다. `tool_call` 행은 이 판정의 인덱스일 뿐이다.
5. 진행 중이던 fork는 `interrupted`로 표시한다. 같은 `idempotency_key`로 Ask나 도구를 자동 재시도하지 않는다. 이전 generation의 `DeliverResult`는 거절한다. 상대에게 실패를 알리는 새 외부 호출도 소유자 트리거 전에는 보내지 않는다.
6. `in_progress` 태스크와 서브에이전트는 `for_review`로 올리고, 저널과 태스크 상태에 `interrupted` 표시를 남긴다. 새 worker를 붙이지 않는다. 코딩 worktree는 보존한다. 재시작 시점에 아직 시작하지 않은 `queued` 태스크도 dispatch하지 않는다.
7. 복구 알림을 남긴다. 알림에는 crash 직전 마지막으로 커밋된 저널 `seq`, `event_id`, 중단된 turn/task/fork ID, `outcome_unknown` 도구 호출을 짧게 적는다.
8. Dreaming watermark는 singleton `dreaming_watermark` 행의 마지막 성공 적용 지점을 유지한다. 이미 끝난 generation swap의 Git·인덱스·watermark 맞춤은 §6.11의 로컬 멱등 복구만 수행한다. 이 복구는 Dreaming뿐 아니라 `MemoryCommit`, 소유자 편집, forget, rollback에도 같이 적용한다. 중단된 Dreaming 추출, 모델 호출, tidy-up은 다시 실행하지 않는다.
9. 에이전트는 `recovery_wait`로 유휴한다. inbox에 남은 peer 요청은 durable 상태로 보존하되 Fork를 열지 않는다. 스케줄 Dreaming도 소유자 트리거 전에는 시작하지 않는다.

#### `recovery_wait` 중 허용 연산

`recovery_wait`는 명시적 recovery 명령, 또는 소유자가 해제를 명시한 메시지일 때만 해제한다. 해제 전에도 Main Session은 일반 소유자 대화를 받을 수 있다.

허용:

- 일반 소유자 대화와 그 대화의 새 Main 턴
- 그 새 턴이 호출하는 새 도구. `Read`/`Write`/`Edit`/`Bash`/`Glob`/`Grep`, MCP, `Skill`, `MemorySearch`/`MemoryRead`/`MemoryPropose`를 포함한다
- 새 `Task` enqueue. 행은 `queued`로만 받고 dispatch하지 않는다
- 새 `AskAgent` enqueue. 송신 Fork를 열고 peer에 보낼 수 있다. 수신 측 inbox에 이미 쌓인 요청으로 Fork를 여는 일은 허용 목록에 없다
- 소유자가 연 새 Main `MemoryCommit`. 중단된 쓰기의 복구가 아니라 새 도구 호출일 때만 허용한다

차단. 명시적 recovery 해제 전까지 시작하지 않는다.

- `queued` 태스크 dispatch
- inbox에 보존된 peer 요청의 Fork open
- 중단된 턴, 도구 호출, 태스크, fork의 resume/retry
- 보존된 wake citation이 새 Main 턴을 시작하는 일. 인용문은 저널과 큐에 남긴다. 새 Main 턴은 새 소유자 메시지로만 시작한다
- 스케줄 Dreaming
- 재시작 전에 진행 중이던 `MemoryCommit`/Dreaming/forget/rollback의 자동 재실행. §6.11의 로컬 generation/Git/index 맞춤만 한다

#### `recovery_wait` 해제

소유자 트리거:

- 명시적 소유자 recovery 명령 `goru ctl recovery inspect|resume|retry|cancel|release`, 또는 해제를 명시한 소유자 메시지만 `recovery_wait`를 해제한다.
- 해제 뒤에도 중단된 태스크·fork·도구 호출은 소유자가 지정한 작업만 resume/retry/cancel한다. 해제 자체는 중단 작업을 자동 재개하지 않는다.
- 재시작 뒤 일반 소유자 메시지는 Main Session 대화를 다시 열 수 있다. 그 메시지가 recovery 해제를 명시하지 않으면 에이전트는 `recovery_wait`에 남고, 중단된 태스크·fork·도구 호출은 계속 `for_review`/`interrupted`로 남는다.
- `resume`은 소유자가 지정한 작업만 이어간다. `retry`는 소유자가 이전 부작용이 없었다고 확인했거나 멱등하다고 지정한 작업에만 적용한다. 결과가 불확실한 결제·발송·구매·비멱등 변경은 자동 retry 대상이 아니다.
- 종단 `failed` 태스크의 소유자 `retry`는 원래 행을 다시 열지 않는다. 새 `queued` 행과 새 `enqueue_seq`를 만든다. 규칙은 §5.3에 있다. 런타임은 `failed`를 자동 retry하지 않는다. `recovery_wait` 중이면 새 행은 `queued`로만 남고, 명시적 해제 전에는 dispatch하지 않는다.
- 트리거 없는 타이머, Supervisor 재시작, peer inbox, wake citation, 일반 소유자 대화는 중단 작업을 다시 시작하지 않는다. `recovery_wait` 중 보존된 wake citation은 새 Main 턴도 시작하지 않는다. 일반 소유자 메시지는 새 Main 턴을 열 수 있으나, 그 턴이 중단 작업을 재개하지는 않는다.

자동 프로세스 재시작은 같은 generation 실패가 짧은 시간에 반복되면 중단한다. 기본값: 10분 안에 5회 실패 시 `stopped`로 두고 소유자 확인을 기다린다. 프로세스 재시작 한도와 작업 자동 재개 금지는 별개다.

### 2.5 Graceful shutdown

`SIGTERM` 또는 `goru supervisor stop <agent>` 순서:

1. 에이전트 상태를 `draining`으로 바꾼다.
2. Main Session은 새 소유자 턴을 받지 않는다. 이미 수락한 턴은 마감 시간까지 끝낸다.
3. 새 `Task`와 새 outbound fork를 거부한다.
4. 진행 중 fork와 태스크에 취소 신호를 보낸다. 기본 drain timeout 30초. 진행 중 Main 턴이 있으면 `CancelTurn`과 같은 순서로 열린 `call_id`를 닫는다.
5. 저널에 `shutdown` 이벤트를 append하고 fsync한다.
6. 워커 프로세스와 MCP stdio child를 종료한다. MCP는 `Connect`가 자식을 시작한 직후 저장한 `pgid`를 쓴다. `session.Close()`가 `CommandTransport.Close()`로 직접 자식을 기다린 뒤, 저장한 `-pgid`에 `SIGTERM`, grace 뒤 `SIGKILL`을 보낸다.
7. flock을 해제하고 종료한다. lock 파일의 pid 기록은 남겨도 되며, 다음 시작은 flock과 pid/starttime으로 판정한다.

Supervisor 자체 종료는 에이전트를 위 순서로 내린 뒤 수행한다. Supervisor가 갑자기 죽어도 에이전트 프로세스는 즉시 자살하지 않는다. 에이전트는 Supervisor 재접속을 시도하고, 재접속 전까지 소유자 턴과 peer 요청은 계속 처리할 수 있다. 이 동작은 설정 `supervisor.agent_survive_supervisor_exit`로 켜며 기본값은 true다. 생존 중인 에이전트는 flock을 계속 보유하므로, 재기동한 Supervisor는 같은 `agent_id`를 중복 기동하지 않는다.

### 2.6 와이어 프로토콜 트레이드오프와 권고

검토한 선택지:

| 선택지 | 장점 | 단점 | 판정 |
| --- | --- | --- | --- |
| gRPC | 스트리밍 턴, deadline, mTLS, 코드 생성, Go와 잘 맞음 | 브라우저에서 직접 치기 어렵고, 스키마 관리가 필요 | **프로세스 간 기본 프로토콜로 채택** |
| HTTP/JSON | 디버깅과 CLI 연동이 쉬움 | 양방향 스트림과 취소 전파가 약함 | 소유자 gateway와 health의 보조 인터페이스로만 사용 |
| NATS | fan-out, 재연결, 다중 노드 이벤트에 유리 | MVP에 브로커 운영이 추가됨. 저널의 대체재가 아님 | scale 이후 wake fan-out 후보. MVP 필수 의존성에서 제외 |
| 에이전트별 SQLite | 프로세스 격리와 잘 맞음. 백업이 파일 단위 | 다중 writer 공유 저장소가 아님 | **세션 기록의 권위 저장소로 채택.** 장기 메모리 원본으로는 쓰지 않음 |
| Postgres | 다중 노드 질의, HA | 공유 상태가 생기기 쉽고, P6과 운영 부담이 커짐 | 초기 비채택. 공유 메모리 저장소로 쓰지 않음 |

권고:

- **제어와 협업 RPC는 gRPC.** `AgentControl`, `PeerSession`, `SupervisorRegistry` 서비스를 둔다.
- **소유자 대면 얇은 HTTP.** 로컬 상태 조회와 메시지 투입만 제공한다. 세션 본문 스트리밍의 내부 원본은 gRPC와 저널이다.
- **저장은 두 권위 저장소로 나눈다.** 세션 기록(journal/events, turns, forks, citations, tasks, inbox, runtime state)은 에이전트 SQLite가 권위 저장소다. 장기 메모리는 에이전트 로컬 Markdown 파일이 유일한 권위 원본이다. SQLite의 `memory_fts`와 `memory_claims`는 Markdown에서 다시 만드는 파생 인덱스다. blob은 파일이다.
- **NATS는 선택 확장.** 노드가 늘고 wake 폭주가 관측될 때, 저널을 대체하지 않는 알림 버스로만 검토한다.
- **Postgres는 초기 범위 밖.** 도입하더라도 클러스터 디렉터리 같은 운영 메타데이터에 한정하고, 에이전트 메모리와 세션 본문은 계속 프로세스 로컬에 둔다.

메시지 공통 필드:

- `request_id`
- `agent_id`
- `generation`
- `from_generation`
- `session_id`
- `fork_id` 또는 `task_id`
- `deadline`
- `idempotency_key`

재시도는 같은 `idempotency_key`로만 허용한다. 수신 측은 키와 응답을 `idempotency_keys`에 기록한 뒤 처리한다. 같은 키의 재시도는 저장된 응답만 돌려준다.

#### SQLite 동시성 계약

한 에이전트 SQLite에는 Main append, citation, Task 전이, 파생 메모리 인덱스 재구축, inbox insert가 동시에 들어온다. 이 DB는 세션 기록의 권위 저장소다. 장기 메모리 본문은 이 DB에 두지 않는다. 저장 계층은 아래 계약을 지킨다.

연결 시 PRAGMA:

- `journal_mode=WAL`
- `busy_timeout=5000` (밀리초, 설정 키 `store.busy_timeout_ms`)
- `foreign_keys=ON`
- `synchronous=NORMAL` 이상

연결 모델:

- 쓰기는 프로세스 안 단일 writer goroutine이 직렬화한다. write 연결은 `MaxOpenConns=1`이다.
- 읽기는 WAL reader 연결 풀을 쓴다. reader는 쓰기를 막지 않는다.
- 저널 append, citation append, task 전이, inbox insert, idempotency 기록은 짧은 트랜잭션이며 `BEGIN IMMEDIATE`로 연다.
- citation과 그에 대응하는 저널 이벤트는 한 트랜잭션으로 append한다.

checkpoint와 busy:

- WAL checkpoint는 writer가 유휴할 때 `PASSIVE`로 수행한다. 기본 주기 60초, 설정 키 `store.checkpoint_interval`.
- `SQLITE_BUSY`는 `busy_timeout` 안에서 재시도한다. timeout 뒤에도 실패하면 연산을 실패로 반환한다. 저널 seq를 건너뛰거나 성공으로 위장하지 않는다.
- 재시도 한도는 연산당 1회 timeout 대기다. 호출 측 RPC 재시도는 같은 `idempotency_key`로만 한다.

Dreaming FTS 재구축:

- 새 인덱스 테이블 `memory_fts_next`를 만든 뒤 한 트랜잭션에서 swap한다.
- 재구축 중 `Search`는 현재 인덱스를 읽는다. 인덱스를 쓸 수 없으면 파일 grep으로 내려간다.
- grep도 실패하면 오류를 반환한다. 실패를 빈 결과로 바꾸지 않는다.

Supervisor `registry.sqlite`도 WAL과 단일 writer를 쓴다. 에이전트 DB와 파일을 공유하지 않는다.

### 2.7 보안 경계

보안과 blast radius는 에이전트마다의 전용 격리된 환경 경계에서 해결한다.

- 이 AI 에이전트는 자기만의 전용 격리된 환경에서 실행되는 것을 전제한다.
- 그 환경 안의 도구와 OS 기능은 도구 수준 ACL 없이 사용한다.
- 다른 에이전트의 Git 작업 디렉터리와 SQLite는 그 에이전트 환경 밖에 두지 않는다. 공유 호스트 `0700`이나 프로세스 안 경로 필터를 격리 수단으로 쓰지 않는다.
- 환경 또는 노드 간 gRPC는 mTLS. 인증서는 환경 또는 노드 단위다.
- 에이전트 peer RPC는 설정된 상대 `agent_id`인지만 확인한다. 이 확인은 클러스터 디렉터리 조회이며, 도구 권한 계층이 아니다.
- Supervisor와 에이전트 환경 사이에는 §2.2의 생명주기 채널만 둔다. 채널은 start/stop/health/lock/pid만 다루고, 지식 파일은 읽지 않는다.
- Supervisor는 에이전트 홈의 지식 파일을 읽지 않는다. 생명주기 상태와 lock만 본다. 한 에이전트 환경 안에 Supervisor 레지스트리나 다른 에이전트 홈을 두지 않는다.
- 원문 비밀은 vault에 두고 Git과 프롬프트에 넣지 않는다. vault 파일은 소유자만 읽게 둔다.
- worker는 부모 에이전트와 같은 전용 격리된 환경 안에서 실행된다. 기억은 부모 `MemoryView` RPC로만 읽는다.

---

## 3. Main Session과 컨텍스트 윈도우 관리

관련 목표: G4, G2, G5. 관련 원칙: P2, P5, P7.

### 3.1 세션 모델

에이전트 프로세스 안의 세션 종류는 세 가지다.

| 종류 | 개수 | 수명 | 역할 |
| --- | --- | --- | --- |
| Main Session | 활성 1개 | 에이전트와 함께 지속 | 소유자와의 연속 대화, `Task` 발행, 인용문 수신 |
| Fork Session | 0개 이상, 상한 `collab.max_concurrent_forks` 기본 3 | 협업 1회 | 다른 에이전트와의 상호작용 |
| Task Session | 0개 이상, 상한 `task.max_concurrent` 기본 2 | 태스크 1개 | 백그라운드 서브에이전트 실행 |

채널 입력(CLI, 이후 Slack/GitHub 커넥터)은 별도 장기 세션을 만들지 않는다. 소유자 메시지는 Main Session 이벤트로 들어온다. 외부 스레드가 필요해지면, 그 스레드의 처리는 Main Session을 막지 않는 fork 또는 Task로 수행하고 결과만 인용문으로 되돌린다.

Main Session, Fork Session, Task Session은 **같은 drain/step 루프**를 쓴다. 다른 것은 session kind, 입력 출처, 종료 시 Main에 넣는 인용문뿐이다. 루프 규칙은 §3.2에 있다.

Main Session 불변조건:

- 에이전트당 활성 Main Session은 하나다.
- Main Session은 fork 또는 Task가 끝날 때까지 대기하지 않는다.
- Main Session 컨텍스트에는 협업 전문과 태스크 도구 출력 전문을 넣지 않는다. 인용문과 핸들만 넣는다.
- Main Session의 모든 입력과 출력은 저널에 남는다.
- `task.max_concurrent` 슬롯은 `in_progress` 태스크만 점유한다. `queued`와 `for_review`는 슬롯을 점유하지 않는다. stall 일시정지는 worker를 멈춘 뒤에만 슬롯을 반환한다. Task 동시 실행이 `task.max_concurrent`에 도달하면 새 `Task`는 `queued`로만 받고, 실행 슬롯이 날 때까지 시작하지 않는다. 슬롯이 나면 `queued` 태스크는 도착 순서의 FIFO로만 dispatch한다. `recovery_wait`에서는 dispatch하지 않는다.

### 3.2 턴 생명주기. drain/step 루프

한 턴은 모델 호출 한 번으로 끝나지 않는다. Codex `run_turn`, Claude Code agent loop, OpenCode drain/step, Goose `Agent::reply`와 같이, 모델이 도구를 부르면 실행하고 결과를 붙여 다시 샘플링하며, 도구 없는 최종 메시지에서 턴이 끝난다. Main, Fork, Task는 이 루프를 공유한다.

```mermaid
sequenceDiagram
  participant In as Turn input
  participant L as Drain loop
  participant J as Journal
  participant P as Provider
  participant T as Tools

  In->>L: accept turn
  L->>J: append turn_accepted
  loop each step until no tool calls
    L->>L: snapshot tools, assemble prefix and suffix
    L->>L: PreTurn or MidTurn hard-limit check
    L->>P: stream model request
    P-->>L: output items including tool calls
    L->>J: persist provider_output_item originals
    L->>J: append tool_call and assistant_message index rows
    alt tool calls present
      L->>T: execute sequentially
      T-->>L: tool result or tool error
      L->>J: append tool_result_ref
    else final assistant message
      L->>J: append turn_completed
    end
  end
```

Drain 규칙:

1. 입력을 저널에 `turn_accepted`로 기록한 뒤 drain을 시작한다. 이 입력 행은 이번 drain의 항목 8 후보이며, 항목 7에는 넣지 않는다. drain 시작 때 이 세션에 `function_call`만 있고 같은 `call_id`의 `function_call_output`이 없으면, 그 호출을 다시 실행하지 않고 §3.2 닫기 규칙으로 pair를 닫는다. 닫은 뒤에도 열린 pair가 남아 있으면 sampling하지 않고 오류를 기록한다.
2. 각 step 시작 때 도구 목록, skill 목록, memory generation을 snapshot한다. 진행 중 step의 목록은 바꾸지 않는다. 각 step은 새 `step_id`를 가진다.
3. 컨텍스트를 §3.5 순서로 조립한다. 각 모델 호출 직전에 hard limit을 검사하고, 필요하면 MidTurn compaction을 수행한다. hard/idle 추정은 실제로 조립한 컨텍스트를 쓴다.
4. 제공자 스트림을 읽는다. 성공 종단은 `response.completed`이고 `status`가 `completed`일 때만이다. 완료된 output item 전체, encrypted reasoning 포함,를 `provider_output_item`에 수정 없이 남긴다. 각 `provider_output_item`과 짝이 되는 `tool_result_ref`에는 `step_id`와 `response_id`를 함께 남긴다. `response_id`는 그 완료 응답의 ID다. `tool_call`과 `assistant_message`는 같은 호출·메시지의 인덱스·감사 행이다.
5. tool call이 있으면 각 호출을 저널에 먼저 `tool_call` 인덱스 행으로 기록한 뒤 실행한다. MVP 도구 실행은 순차다. 모델이 한 응답에 여러 `function_call`을 내더라도 출력 순서대로 실행하고, 모든 `function_call_output`을 붙인 뒤 다음 sampling을 한다. 닫힌 `tool_result_ref`는 `(session_id, call_id)`에 대해 하나만 남긴다.
6. 도구 성공과 도구 실패는 모두 `tool_result`로 모델에 돌려주고 다음 step으로 간다. 런타임은 같은 호출을 다시 실행하지 않는다.
7. `Task`는 큐에 넣고 `task_id`를 tool result로 즉시 반환한다. drain은 그 결과를 붙여 다음 step을 돈다. 서브에이전트가 `Task`를 다시 호출하면 MVP는 거절하고 error `tool_result`를 반환한다.
8. `AskAgent`는 송신 Fork를 열고 `request_id`를 tool result로 즉시 반환한다.
9. 도구 호출이 없는 최종 assistant 메시지에서 `turn_completed`로 drain을 끝낸다. `finish=stop`이어도 tool part가 있으면 루프를 계속한다.
10. 한 Main Session에서 동시에 drain 중인 턴은 하나다.
11. step 수가 `session.max_steps_per_turn`을 넘거나, Main 턴이 `session.main_turn_timeout`을 넘기면 열린 pair를 아래 닫기 규칙으로 닫은 뒤 `turn_failed`를 기록한다. 권한 확인으로 루프를 끊지 않는다.
12. 성공이 아닌 모든 턴 종료는 종단 이벤트 전에 같은 닫기 규칙을 실행한다. 대상은 `response.incomplete`, `response.failed`, 스트림 `error`, 조기 EOF, decrypt 400, 취소, step·시간 상한, 두 번째 overflow, 취소되지 않은 전송 실패다. 취소는 `turn_interrupted`, 그 외는 `turn_failed`다. 결과 없는 `function_call`을 남긴 채 다음 drain을 조립하지 않는다.

턴 상태:

1. `accepted` — 입력을 저널에 기록했다.
2. `assembling` — 이번 step의 컨텍스트를 조립한다.
3. `model_running` — 제공자 스트림을 읽는 중이다.
4. `tool_running` — 도구 실행 중이다. `Task`와 `AskAgent`는 이 단계에서 즉시 반환용 결과를 만든다.
5. `completed` — 도구 없는 최종 메시지가 확정됐다.
6. `interrupted` — 프로세스 중단 또는 취소. 부분 assistant 텍스트는 완료 응답이 아니다.
7. `failed` — 제공자 오류, `response.incomplete`/`response.failed`/스트림 `error`/조기 EOF, reasoning decrypt 400, 예산 초과, step·시간 상한 초과, 두 번째 overflow, 취소되지 않은 전송 실패. 이 종료도 열린 pair를 닫은 뒤에만 기록한다. 도구 실행 실패는 이 상태가 아니다.

도구 실행 실패는 오류 `tool_result`다. Goose와 Claude Code처럼 모델이 그 오류를 보고 다음 행동을 고른다. 턴을 `failed`로 닫지 않는다.

취소는 턴, sampling, 각 tool call을 하나의 Go `context` 트리에 묶는다. 소유자가 진행 중 Main 턴을 끊는 연산은 `CancelTurn`이다. CLI는 `goru ctl turn cancel --agent <id>`다. `CancelTurn`은 그 Main 턴과 그 턴의 in-flight 도구만 끊는다. 이미 `task_id` 또는 `request_id`를 반환한 `Task`/`AskAgent` 작업은 취소하지 않는다. 그 작업은 `CancelTask`, `StopAll`, fork 취소로만 끊는다. Main 턴 취소, `CancelTask`, `StopAll`, fork 취소, 그리고 비성공 턴 종료는 같은 닫기 순서를 쓴다.

1. 해당 턴·태스크·fork의 context를 취소하고 스트림과 도구 실행을 중단한다. `model_running` 스트림도 이 취소로 끊는다. 비성공 제공자 종료는 스트림이 이미 끝난 뒤에도 이 닫기를 수행한다.
2. 열린 각 `call_id`를 닫는다. 도구가 이미 끝났으면 실제 결과를 `tool_result`로 남긴다. 아직 시작하지 않았거나 실행이 중단된 것이 분명하면 error `tool_result`를 남긴다. 실행 여부가 불확실하면 `outcome_unknown`을 남긴다. 어느 경우에도 같은 호출을 다시 실행하지 않는다. 닫힌 `tool_result_ref`는 `(session_id, call_id)` unique다. 첫 닫기가 이기고, 같은 pair를 다시 닫는 시도는 no-op이다.
3. 부분 assistant 텍스트와 미완료 output item은 완료 응답이 아니다. 미완료 item은 `provider_output_item`으로 남기지 않는다.
4. 그다음에 종단 이벤트를 기록한다. 취소는 `turn_interrupted`, 비성공 제공자·상한·decrypt 종료는 `turn_failed`다. 결과 없는 `function_call`을 남긴 채 다음 턴을 조립하지 않는다.

`StopAll`은 진행 중 Main 턴을 위 `CancelTurn` pair 닫기 순서로 끊는다. `model_running` 스트림과 in-flight 도구를 모두 취소한다. 그다음 Main Session은 유휴로 남고 새 소유자 메시지를 받을 수 있다. 이미 반환된 `Task`/`AskAgent`는 §5.7의 태스크·fork 취소 경로로 끊는다. 프로세스 재시작 경로의 `outcome_unknown`은 §2.4에 있고, 이 절의 닫기는 프로세스 안 취소와 비성공 턴 종료에 적용한다.

MVP 이후 병렬 도구를 허용하려면, 결과 기록은 호출 순서로 하고 취소는 해당 step의 모든 in-flight 호출에 전파한다고 먼저 고정해야 한다. MVP는 순차 실행만 한다.

#### Main 이벤트 우선순위

한 턴이 `model_running` 또는 `tool_running`이면 아래 규칙을 적용한다.

- citation과 informational 완료는 큐에 넣고, 턴이 pair-complete로 끝난 뒤 다음 조립에 넣는다.
- wake citation은 현재 턴을 중간에 끊지 않는다. pair-complete 이후 Main을 깨운다. `recovery_wait`에서는 보존된 wake citation이 새 Main 턴을 시작하지 않는다.
- 소유자 follow-up 기본값은 `session.follow_up_mode=steer`다.
- steer는 진행 중 tool pair가 닫힌 다음 모델 호출에만 붙인다. assistant `tool_call` 직후, 대응 `tool_result_ref` 전에 user 또는 steer 메시지를 끼우지 않는다.
- `follow_up_mode=queue`이면 follow-up도 pair-complete 이후 다음 턴으로 넣는다.
- 인용문 큐 상한은 `session.citation_queue_max`(기본 32)다. 상한을 넘으면 새 informational citation은 저널에만 남기고 Main 큐에는 넣지 않으며, 소유자에게 `citation_queue_overflow` 시스템 이벤트를 남긴다. wake citation은 overflow여도 큐에 넣고, 가장 오래된 informational 항목을 저널 조회로 미룬다.

### 3.3 지속 이벤트 저널

저널은 에이전트 로컬 SQLite의 append-only 테이블이다. 파일 본문이 큰 이벤트는 blob 경로만 가진다.

필수 이벤트 종류:

- `session_opened`, `session_reconstructed`
- `turn_accepted`, `turn_completed`, `turn_interrupted`, `turn_failed`
- `step_started`, `step_completed`
- `provider_output_item` — Responses API output item 원문. encrypted reasoning 포함. `input` 재구성의 유일한 assistant 측 wire 원본. 각 행은 `step_id`와 `response_id`를 가진다
- `tool_outcome_unknown`
- `recovery_notice`, `recovery_wait`, `recovery_released`
- `assistant_message` — 사람이 읽는 감사 행. recent window, fork snapshot, `inherit_recent`, Main live tail의 `input`에 넣지 않는다
- `owner_message` — 소유자 입력. wire assembler가 `user`로 넣는다
- `tool_call`, `tool_result_ref` — 도구 쌍 인덱스·감사 행. `tool_call`을 `function_call`로 다시 투영하지 않는다. `tool_result_ref`는 같은 `call_id`의 `function_call_output`을 붙일 때만 쓴다. 닫힌 `tool_result_ref`는 `step_id`와 `response_id`를 가지고, `(session_id, call_id)`에 대해 하나만 남는다
- `task_queued`, `task_state_changed`, `task_citation`
- `fork_opened`, `fork_compacted`, `fork_closed`, `citation_appended`
- `compaction_started`, `compaction_completed`
- `memory_snapshot_taken`, `dreaming_applied`
- `shutdown`
- `disk_pressure`

저널 규칙:

- 이벤트는 `seq` 단조 증가.
- 각 이벤트는 `session_id`를 가진다. recent window, fork snapshot, `inherit_recent`의 Main 구간은 Main `session_id` 이벤트만 사용한다. Fork/Task drain의 항목 9와 그 세션의 이전 drain history는 그 Fork/Task `session_id` 이벤트를 사용한다. Main 전용 필터를 Fork/Task drain 항목에 적용하지 않는다.
- `provider_output_item`과 짝이 되는 `tool_result_ref`는 `step_id`와 `response_id`를 가진다. 원자 응답 그룹은 `(session_id, turn_id, step_id, response_id)`로 묶는다.
- 닫힌 `tool_result_ref`는 `(session_id, call_id)` unique다. 두 번째 닫기는 새 행을 만들지 않는다.
- 각 이벤트는 `payload_sha256`을 가진다.
- 턴 수락과 인용문 append는 트랜잭션으로 기록한 뒤에만 외부에 성공을 반환한다.
- 저널은 삭제하지 않는다. 보존 기간이 지나면 blob만 정책에 따라 압축 보관하고, 이벤트 메타데이터는 남긴다.

#### 디스크 압박

- 저널 append가 실패하면 새 턴, 새 Task, 새 fork를 거부하고 `disk_pressure` 이벤트를 남긴다. 가능하면 소유자에게 오류를 전달한다.
- blob 압축은 원문을 줄여도 `blobs` 메타데이터 행을 남긴다.
- worktree 용량 상한은 `store.worktree_max_bytes`(기본 20 GiB), blob 용량 상한은 `store.blob_max_bytes`(기본 20 GiB)다.
- 상한 초과 시 정리 주체는 해당 에이전트 프로세스다. `done`/`canceled`이고 보존 기간이 지난 worktree와, 참조가 없고 압축 가능한 blob부터 정리한다.
- 자동으로 저널 이벤트를 지우지 않는다.
- 여유 공간이 `store.min_free_bytes`(기본 1 GiB) 아래면 새 쓰기 작업을 거부한다.

### 3.4 제공자 독립 세션 재구성과 재시작 후 대기

제공자 측 conversation ID나 prompt cache handle은 성능 최적화다. 세션 기록의 원본은 아니다.

재구성 입력은 §3.5의 조립 순서를 따른다. 안정 prefix와 가변 suffix를 다시 만들고, xAI 경로에서는 §3.6의 통합 wire assembler가 history와 이번 drain의 `provider_output_item`을 원자 응답 그룹 단위로 수정 없이 넣는다. Main history는 현재 `sessions.compact_boundary_seq` 이후 pair-complete 이벤트 전부다. 성공한 compaction 직후에만 그 나머지가 `session.recent_window_tokens`이고, 이후 새 턴은 다음 compaction 전까지 다시 쌓인다. Fork와 `inherit_recent` Task는 고정 Main snapshot을 항상 그 창으로 자른 뒤 그 세션의 drain 항목을 붙인다. `tool_call`과 `assistant_message` 행을 `input`에 다시 투영하지 않는다.

제공자를 바꾸면 저널과 요약 메모리로 새 요청을 조립한다. 이전 제공자 세션 ID와 `previous_response_id`는 폐기한다. 이 규칙 덕분에 구독 중단이나 제공자 교체 후에도 워크플로우를 유지할 수 있다. reasoning 연속성은 같은 제공자·같은 모델의 저널 보존 item에만 의존한다.

프로세스 재시작 뒤의 세션 복구는 §2.4를 따른다.

- 저널로 Main Session 기록을 재구성하는 것은 허용한다.
- 재구성은 중단된 턴, 도구 호출, 서브에이전트, 태스크, fork를 다시 실행하지 않는다.
- 복구가 끝나면 세션은 `recovery_wait`로 유휴한다. 해제는 §2.4의 명시적 recovery 해제만 따른다. 일반 소유자 메시지는 Main 대화를 다시 열고, §2.4의 허용 연산을 쓸 수 있다. 새 `AskAgent`는 송신 Fork를 열고 peer에 보낼 수 있다. queued dispatch, inbox fork open, 중단 작업 resume, 스케줄 Dreaming, 보존된 wake citation의 새 Main 턴 시작은 시작하지 않는다.
- `session_reconstructed`는 기록을 다시 읽었다는 뜻이다. 중단 작업의 자동 재개를 뜻하지 않는다.
- 소유자가 resume 또는 retry를 명시한 뒤에만, 그때의 재구성 입력으로 새 모델 요청을 만든다.

`JournalSearch`와 컨텍스트 조립은 forgotten 또는 hard-forgotten claim의 원문을 기본으로 넣지 않는다. 소유자 진단 CLI만 저널 원문을 본다.

#### MVP 제공자

목적은 Grok Bot 구독 중단 이후에도 워크플로우를 유지하는 것이다. MVP 첫 어댑터는 xAI Responses API로 고정한다. 2026-12-16 문서([Best practices](https://docs.x.ai/developers/model-capabilities/text/best-practices), [API reference](https://docs.x.ai/developers/rest-api-reference/inference), [Streaming](https://docs.x.ai/developers/model-capabilities/text/streaming), [Function calling](https://docs.x.ai/developers/tools/function-calling))를 기준으로 한다.

- 어댑터 ID: `xai_responses`
- 기본 `provider.base_url`: `https://api.grok.com/v1`. 2026-12-16 REST 기준 URL은 `https://api.grok.com`이고, 문서 예시는 `https://api.grok.com/v1`을 쓴다. GORU 기본값은 `https://api.grok.com/v1` 하나로 고정한다.
- 호출: `POST /v1/responses`
- `provider.model`은 필수다. 코드 기본 모델 ID를 두지 않는다.
- 인증: `provider.api_key_ref`로 vault 참조만 둔다.
- `store: false`. 클라이언트가 history를 소유한다. `previous_response_id`만으로 제공자 측 상태에 기대지 않는다.
- `include: ["reasoning.encrypted_content"]`. reasoning 모델은 Responses API에서 encrypted reasoning을 기본 반환하지만, 요청에 명시한다.
- 응답 `output`의 reasoning, message, function_call item은 저널 `provider_output_item`에 **수정 없이** 보존한다. 같은 drain의 다음 step과, drain이 끝난 뒤의 Main live tail·fork snapshot·`inherit_recent`에 받은 그대로 다시 넣는다. `output_text`만 뽑아 assistant 메시지로 재조립하지 않는다. `tool_call` 행을 `function_call`로 다시 만들지 않는다. `turn_completed` 뒤에도 encrypted `reasoning` item을 빼지 않는다.
- `prompt_cache_key`는 세션마다 고정한다. 값은 그 세션의 `session_id`다. `x-grok-conv-id`와 같이 쓰이면 `prompt_cache_key`가 우선한다.
- 요청 필드 배치: 이름 정렬한 도구는 `input`이 아니라 `tools`에 넣는다. system/역할은 `input`의 첫 안정 구간에 둔다. MVP는 `instructions`를 쓰지 않고 이 배치를 고정한다. REST/OpenAPI 필드 이름은 `parallel_tool_calls`이고 값은 `false`다. function-calling 가이드의 `parallel_calls`는 같은 뜻의 문서 표기이며, 요청 JSON에는 `parallel_tool_calls`만 넣는다.
- 도구 `parameters` schema root는 `"type": "object"`이거나, 모든 branch가 object인 root `oneOf`/`anyOf`다. 그 외 root는 그 도구를 snapshot에서 빼고 오류를 남긴다. object root에 붙은 typeless exclusive-required `anyOf`는 xAI가 요청 전체를 400으로 거절하므로, 그런 MCP 도구도 snapshot에서 빼고 오류를 남긴다.
- 한 요청의 도구 수는 1000개 이하다. 내장 도구를 먼저 넣고, 남은 자리에 MCP 도구를 `<server>__<tool>` 이름 오름차순으로 넣는다. 1000개를 넘으면 뒤쪽 MCP 도구를 빼고 오류를 남긴다. 내장 도구를 빼서 MCP 자리를 만들지 않는다.
- 샘플링: 요청마다 `temperature: 0.7`, `top_p: 0.95`를 명시하고 저널에 남긴다. 설정 키는 `provider.temperature`, `provider.top_p`다. xAI best practices가 이 값을 권고한다.
- 스트리밍: `stream: true`. 확인된 이벤트는 `response.created`, `response.in_progress`, `response.output_item.added`/`done`, `response.output_text.delta`, `response.reasoning_summary_text.delta`, `response.completed`, `response.incomplete`, `response.failed`, 스트림 `error`다. `response.output_item`은 reasoning, message, tool call을 담는다. xAI function calling 문서는 스트리밍 중 function call이 조각나지 않고 한 번에 반환된다고 적는다. Responses 스트림에는 `[DONE]` sentinel이 없다. 성공 종단은 `response.completed`이고 응답 `status`가 `completed`일 때만이다. completed 이벤트의 output item 전체를 저널에 남긴다. 델타만으로 output item을 재조립해 완료로 치지 않는다. 스트림 `error`는 `response.failed`와 같이 턴 실패로 닫는다.
- 도구 호출: Responses `tools`와 `function_call` / `function_call_output`. `function_call_output` 형태는 `{type:"function_call_output", call_id, output:<string>}`다. `output`은 문자열이며, 구조화 결과는 JSON 문자열로 넣는다. 한 응답에 `function_call`이 여러 개면 출력 순서대로 순차 실행하고, 모든 `function_call_output`을 붙인 뒤 다음 sampling을 한다. 제공자 기본값이 한 응답의 복수 호출을 허용해도 GORU MVP는 `parallel_tool_calls: false`이고 실행도 순차다.
- reasoning effort는 요청마다 명시하고 저널에 남긴다. 설정 키는 `provider.reasoning_effort`다. 값이 없으면 시작을 거부한다. 모델 기본값에 맡기지 않는다.
- timeout: 요청 timeout 기본 900초, 설정 키 `provider.request_timeout`. 긴 reasoning을 위한 HTTP timeout이며, 프로세스 CPU/메모리 상한이 아니다.
- tokenizer: 제공자가 메시지 배열 tokenizer를 주면 그것을 쓴다. MVP xAI 경로에서는 tokenizer가 없다고 보고 §3.5의 보수적 추정기를 기본으로 검증한다.
- Chat Completions(`POST /v1/chat/completions`)는 legacy 호환 어댑터 `openai_compat_chat`로만 남긴다. Chat Completions에는 encrypted reasoning 필드가 없어 reasoning 연속성이 없다. MVP 기본 경로가 아니다.
- 다른 OpenAI 호환 Responses 엔드포인트는 `base_url`만 바꿔 붙일 수 있다. 다중 제공자 자동 전환은 MVP 범위 밖이다.

#### 스트림, overflow, 전송 재시도

- `context` 취소는 스트림을 중단한다. 부분 텍스트와 미완료 output item은 완료 응답이 아니다. 취소 시 열린 `call_id` 닫기는 §3.2를 따른다.
- 스트림 종료 상태: `response.completed`이고 `status: completed`만 성공이다. `response.incomplete` 또는 `status: incomplete`는 잘린 응답이다. 부분 텍스트를 완료로 치지 않고, §3.2 pair 닫기 뒤 턴을 `failed`로 닫으며 자동 재샘플링하지 않는다. `response.failed`, 스트림 `error`, `response.completed` 없이 끊긴 조기 EOF도 같다. 스트림 `error`는 `response.failed`와 같은 종료다.
- decrypt 400은 재시도하지 않는 턴 실패다. 아래 두 문자열 중 하나라도 오류 본문에 있으면 해당 reasoning item을 고치거나 `encrypted_content`를 벗기지 않고, pair를 닫은 뒤 `turn_failed`를 기록한다.
  - `Could not decode the compaction blob`
  - `Could not decrypt the provided encrypted_content`
- overflow 분류: HTTP 400이면서 오류 메시지에 `[input_too_large]`가 있거나, 제공자 또는 어댑터가 `context_length_exceeded`로 정규화한 경우만 overflow다. `invalid-argument`만으로는 overflow로 보지 않는다. 그 외 400은 재시도 없이 `turn_failed`다. xAI overflow 본문 예는 `{"code":"invalid-argument","error":"Failed to start sampling: [input_too_large] ..."}`다.
- overflow 복구는 로컬 저널을 줄인 뒤 같은 step을 다시 조립하는 compaction **한 번**이다. 두 번째 overflow는 해당 턴 또는 태스크를 실패로 닫는다. 태스크 overflow 실패는 `failed`이고 Main에 인용만 보낸다. `POST /v1/responses/compact`는 이미 한도를 넘긴 입력을 구제하지 못하므로 overflow 복구에 쓰지 않는다. 제공자 compact API는 MVP overflow 경로와 일반 compaction 경로 모두에서 쓰지 않는다. GORU compaction은 로컬 summary memory다.
- 출력 시작은 첫 `response.output_item.added`, 또는 `response.output_text.delta` / `response.reasoning_summary_text.delta` / `response.reasoning_text.delta` / `response.function_call_arguments.delta` 같은 output·reasoning delta다. `response.created`와 `response.in_progress`만 온 상태는 출력 시작이 아니다.
- `429`/`5xx`이고 아직 출력이 시작되지 않았고 도구 부작용이 없을 때만 같은 요청을 전송 재시도한다. HTTP 상태만 보고 스트림 이벤트가 오기 전에 실패한 경우도 출력 전이다. 기본 최대 5회. `retry-after` 헤더가 있으면 그 값을 우선하고, 없으면 지수 백오프한다. xAI ramp limit 429는 JSON `"code": "slow_down"`과 `retry-after`를 준다. 다른 429도 같은 출력 전 재시도 규칙을 쓴다. 출력 시작 뒤의 429/5xx는 재시도하지 않고 pair를 닫은 뒤 턴을 실패로 닫는다.
- 모델 출력이 시작된 뒤, 도구를 실행한 뒤, 태스크가 실패한 뒤, 재시작 뒤에는 같은 요청이나 같은 태스크를 자동 재실행하지 않는다.
- Goose의 empty-turn 재시도, recipe retry, compaction 실패 후 자동 재시도는 가져오지 않는다.

### 3.5 컨텍스트 조립과 토큰 예산

한 번의 모델 호출 컨텍스트는 아래 순서로 조립한다. xAI 캐시는 앞에서부터 완전히 같은 prefix만 맞는다. 중간을 고치거나 순서를 바꾸면 그 뒤가 전부 miss다. Responses의 `tools`는 `input`과 별도 필드다. 이름 정렬한 도구 목록은 `tools`에 넣고, `input` prefix의 첫 구간은 system/역할이다.

안정 prefix. step 시작 snapshot으로 고정하고, 대화 중간에 재정렬하지 않는다.

1. `tools` 필드. 이름을 사전순으로 정렬한다. MCP 도구 이름은 `<server>__<tool>`이다. 이 목록은 `input`에 넣지 않는다.
2. `input`의 system 지침과 역할. MCP 서버 instruction은 여기 비신뢰 데이터로 넣는다.
3. skill 목록. `skills/<name>/SKILL.md` frontmatter의 `name`과 `description`만 넣는다. 본문은 넣지 않는다.
4. memory `profile.md`와 잘린 `INDEX.md`. 둘의 합은 `memory.index_budget_tokens` 안에 둔다.
5. summary memory.

가변 suffix. 이번 호출에만 append한다.

6. 이번 턴 검색 hit와 선택된 메모리 페이지. 이 구간만 `session.budget.memory_tokens`로 자른다.
7. live history. Main, Fork, Task는 같은 wire assembler를 쓴다. 조립기는 `owner_message`와 인용문을 넣고, 그 사이의 완료 응답은 수정 없는 `provider_output_item` 원자 그룹과 닫힌 `function_call_output`으로 넣는다. `assistant_message`는 넣지 않는다. drain 중 항목 7의 소속은 아래와 같다.
   - Main: 현재 `compact_boundary_seq` 이후이면서 이번 drain보다 앞선 pair-complete Main history 전부. 성공한 compaction은 boundary를 옮겨 이 나머지를 `session.recent_window_tokens`로 만든다. 이후 새 턴은 다음 compaction 전까지 다시 쌓이며, 조립 때 8000으로 다시 자르지 않는다. 이번 drain의 입력과 출력은 항목 7에 넣지 않는다.
   - Fork와 `inherit_recent` Task: enqueue 또는 fork open 때 고정한 Main snapshot(`snapshot_cursor`, `compact_boundary_seq`, summary, memory generation)과, 그 세션의 이번 drain 이전 pair-complete history. snapshot의 Main 구간은 항상 `session.recent_window_tokens`로 자른다. Main 전용 필터를 이 세션의 drain 항목에 적용하지 않는다.
   - `fresh_spec` Task: Main recent window는 넣지 않는다. summary, 장기 메모리, spec과 그 Task 세션의 이번 drain 이전 pair-complete history를 넣는다.
8. 현재 입력. 이번 step의 새 소유자 메시지, steer, 인용문만 넣는다. 그 입력이 이미 항목 7에 있으면 다시 넣지 않는다. 첫 sampling의 `owner_message`는 drain 시작 때 저널에 기록됐더라도 항목 7이 아니라 항목 8이다.
9. 이번 drain의 수정 없는 `provider_output_item`과 닫힌 tool pair. encrypted reasoning, message, function_call, `function_call_output`을 포함한다. 이번 drain의 출력은 `turn_completed` 전까지 항목 7에 넣지 않는다.

검색 hit, timestamp, 현재 입력을 system 앞에 넣지 않는다. history는 append만 한다. 도구 목록 변경과 skill 목록 변경은 다음 step snapshot부터 적용한다. 세션마다 고정 `prompt_cache_key`를 보낸다. 이번 drain이 끝나기 전에는 항목 9의 item을 요약하거나 빼지 않는다. `turn_completed`가 기록되면 그 drain의 항목 9는 항목 7의 live history로 옮겨진다. 다음 턴 조립은 그 history를 `assistant_message` 텍스트로 바꾸지 않는다. 조립기는 한 `call_id`에 `function_call_output`을 하나만 넣는다.

Skill 로딩:

- 에이전트 홈 `skills/<name>/SKILL.md`만 읽는다. 다른 경로의 skill은 보지 않는다.
- frontmatter의 필수 필드는 `name`과 `description`이다. `name`은 부모 디렉터리 이름과 같아야 한다.
- 매 호출 prefix에는 `name`과 `description`만 넣는다.
- 본문은 내장 `Skill` 도구로 읽는다. 반환 본문에는 §3.8 오프로드를 적용한다.
- `allowed-tools`는 읽고 무시한다. 이 필드를 도구 허용 목록으로 쓰지 않는다. 권한 `ask`/`deny`는 두지 않는다.

예산 기본값:

| 구간 | 기본 예산 | 설정 키 |
| --- | --- | --- |
| 시스템·역할·도구 | 4,000 tokens | `session.budget.system_tokens` |
| prefix `profile.md` + 잘린 `INDEX.md` | 1,500 tokens | `memory.index_budget_tokens` |
| suffix 검색 hit와 선택 페이지 | 4,000 tokens | `session.budget.memory_tokens` |
| summary memory | 3,000 tokens | `session.budget.summary_tokens` |
| recent window | 8,000 tokens | `session.recent_window_tokens` |
| 현재 턴과 도구 미리보기 | 4,000 tokens | `session.budget.turn_tokens` |

기본 조립 합 24,500 tokens는 prefix와 recent window·현재 턴 예산의 합이다. Main live tail은 현재 `compact_boundary_seq` 이후 pair-complete 이벤트 전부이므로, 실제 조립 크기는 이 합보다 클 수 있다. idle/hard compaction 추정은 예산 합이 아니라 실제로 조립한 컨텍스트를 쓴다. `session.budget.memory_tokens`는 suffix 검색 예산이다. prefix INDEX 예산과 합치지 않는다. `session.recent_window_tokens`의 기본값은 `8000`이며 P7에 따라 설정 가능하다. 다른 예산도 설정 가능하지만, recent window만 소유자 원칙이 기본값과 설정 가능성을 직접 지정한다.

토큰 계산:

- `session.recent_window_tokens` 기본값 `8000`은 모델 토큰 예산이다. 바이트 수로 창의 의미를 바꾸지 않는다.
- 활성 제공자의 tokenizer가 있으면 보이는 텍스트 전체(역할, 이름, 도구 스키마, 도구 호출 인자, message text, reasoning summary, `function_call_output` 문자열)를 센다. `encrypted_content`는 tokenizer 입력에서 빼고 아래 별도 규칙으로 센다.
- tokenizer가 없으면 시작 시 그 사실을 로그로 남긴다. 보이는 텍스트는 토큰 수를 과소평가하지 않는 추정기를 쓴다. UTF-8 바이트 수마다 최소 1 token으로 잡고, 메시지마다 역할 오버헤드 4 tokens를 더한다.
- `encrypted_content`는 암호문 UTF-8 바이트를 모델 토큰과 1:1로 세지 않는다. 보이는 summary/content 텍스트는 일반 규칙으로 센다. blob은 base64로 보고 디코드 길이를 구한 뒤 `ceil(decoded_bytes / session.encrypted_content_bytes_per_token)`로 추정한다. 기본 `encrypted_content_bytes_per_token`은 `4`다. 디코드에 실패하면 암호문 바이트 길이를 그대로 쓰지 않고, 항목당 `session.encrypted_content_fallback_tokens`(기본 256)를 더한다. 이 규칙은 설정 주석에 남긴다.
- 한국어는 음절당 UTF-8 3바이트이므로, 바이트 추정기는 실제 모델 토큰보다 창을 짧게 잡는다. 이 추정기는 overflow 방지용 상한 검사에 쓴다. recent window를 자를 때도 같은 추정기를 쓰면 설정값 `8000`이 모델 토큰 `8000`보다 짧은 창이 될 수 있다. 그 사실을 설정 주석에 남긴다.
- 추정 뒤 사용 가능 윈도우는 `floor(limit * 0.9)`로 줄여 10% 여유를 뺀다.
- 도구 출력은 오프로드 이후의 미리보기 길이로 계산한다.
- 추정 또는 tokenizer 호출이 실패하면 모델 호출을 진행하지 않고 오류를 기록한다.

recent window와 Fork/Task의 고정 Main snapshot 합계는 Main `session_id` 이벤트만 모은다. fork 내부 이벤트와 task 내부 이벤트는 그 snapshot에 넣지 않는다. Fork/Task drain의 항목 9와 그 세션의 이전 drain history는 해당 Fork/Task `session_id`에서 읽는다.

### 3.6 Recent window 규칙과 통합 wire assembler

절단 규칙은 경로마다 하나다.

- Main live tail: Main 저널에서 현재 `sessions.compact_boundary_seq` 이후 pair-complete 이벤트 전부. 원자 그룹 중간에서 자르지 않는다. 조립 때 `session.recent_window_tokens`로 자르지 않는다.
- 성공한 Main compaction: `compact_boundary_seq`를 앞으로 옮겨, 남는 live tail이 `session.recent_window_tokens`가 되게 한다. 그 직후 조립의 live tail은 그 창이다. 이후 완료된 턴은 새 boundary 뒤에 쌓이고, 다음 compaction 전까지 다시 전부 넣는다.
- Fork snapshot과 Task `inherit_recent`: 항상 Main 저널의 고정 snapshot을 `session.recent_window_tokens`로 자른다. Main live tail이 창보다 길어도 snapshot은 창으로 자른다.

Main live tail, fork snapshot, Task `inherit_recent`는 이 절의 **하나의 wire assembler**를 쓴다. 세 경로가 서로 다른 assistant 투영을 만들지 않는다. Fork와 `inherit_recent` Task의 이후 step은 고정 Main snapshot 뒤에 그 세션의 drain 항목을 붙인다. `fresh_spec` Task는 Main recent window 없이 그 Task 세션의 drain 항목을 붙인다.

포함. assembler가 `input`에 넣는 것:

- `owner_message`
- 인용문 (`citation_appended`, `task_citation`)
- 수정 없는 `provider_output_item` 원자 응답 그룹. 한 완료 응답의 `reasoning` + `message` + `function_call`
- 그 그룹의 닫힌 `function_call_output`. 오프로드된 결과는 미리보기와 blob 핸들
- 태스크 상태 변화는 인용문으로만 넣는다. 별도 요약 문장을 assistant 메시지로 만들지 않는다

제외 또는 축약:

- `assistant_message` 감사 행
- `tool_call` 인덱스 행
- 오프로드된 도구 원문
- Main snapshot과 recent window에 넣는 fork 세션 내부의 중간 추론. Fork 자신의 drain 항목은 그 Fork 조립에 넣는다
- Main snapshot과 recent window에 넣는 서브에이전트 내부 대화 전문. Task 자신의 drain 항목은 그 Task 조립에 넣는다
- 비밀로 표시된 필드
- forgotten 또는 hard-forgotten claim의 원문

원자 응답 그룹:

- 한 `response.completed`가 남긴 `provider_output_item`들은 출력 순서를 유지한 한 그룹이다.
- 그룹 키는 `(session_id, turn_id, step_id, response_id)`다. `turn_id`만으로 묶지 않는다. 한 drain에 완료 응답이 여러 개여도 step과 response가 다르면 다른 그룹이다.
- 그 응답에 `function_call`이 있으면, 같은 `call_id`의 닫힌 `function_call_output`까지가 그 그룹이다. 짝이 되는 `tool_result_ref`도 같은 `step_id`와 `response_id`를 가진다.
- 그룹 안의 `reasoning.encrypted_content`는 수정하지 않고 다시 넣는다.
- `turn_completed` 뒤의 다음 턴, fork snapshot, `inherit_recent`는 이 그룹을 history로 재전송한다. 그룹을 `assistant_message` 텍스트로 접지 않는다.

자르기 규칙. recent window, compaction 입력, fork snapshot, `inherit_recent`에 적용한다. Main live tail은 창 길이로 자르지 않고, 원자 그룹과 pair-complete 경계만 지킨다. 성공한 compaction이 남기는 live tail만 recent window 길이로 맞춘다.

- 원자 응답 그룹 중간에서 자르지 않는다. `reasoning`과 그 응답의 `message`/`function_call` 사이, 또는 `function_call`과 `function_call_output` 사이에서 창을 시작하지 않는다.
- 메시지 중간에서 자르지 않는다. 한 소유자 메시지 또는 인용문이 윈도우보다 크면 그 이벤트는 요약 핸들로 대체한다.
- `provider_output_item`의 `function_call`과 같은 `call_id`의 `function_call_output`은 항상 함께 넣거나, 함께 요약 핸들로 바꾼다. 인덱스 행 `tool_call`/`tool_result_ref`는 이 쌍을 찾는 데만 쓴다.
- 윈도우 시작이 그룹 또는 쌍 중간이면 시작점을 앞으로 밀어 그룹 전체를 포함한다.
- 한 그룹이 윈도우보다 크면 그룹 전체를 핸들로 대체한다. reasoning만 남기고 function_call을 빼거나, function_call만 남기고 reasoning을 빼지 않는다.
- 윈도우의 시작은 가능하면 소유자 메시지 경계에 맞춘다. 원자 그룹 보존이 소유자 경계보다 우선한다.
- assistant tool call 직후 user 또는 steer를 끼우지 않는다.
- fork를 열 때의 윈도우 기준 시각은 fork 생성 시각의 pair-complete cursor다. 이후 Main Session에 새 메시지가 와도 이미 열린 fork의 초기 윈도우는 바꾸지 않는다. 필요한 추가 맥락은 Main Session이 steer 이벤트로 보낸다.
- 열린 `function_call`이 남아 있으면 assembler는 sampling 입력을 만들지 않는다. drain 시작 pair 정리가 먼저다.

#### 제공자 메시지 재구성

Responses `input`의 assistant 측 원본은 `provider_output_item` 하나다. `tool_call`, `assistant_message`, `tool_result_ref`는 인덱스·감사 이벤트다. 조립기는 한 완료 응답의 `provider_output_item`을 출력 순서대로 넣고, 그 뒤에 같은 `call_id`의 `function_call_output`만 붙인다. 한 `call_id`에는 `function_call_output`을 하나만 넣는다. 이 규칙은 이번 drain뿐 아니라 compact boundary 이후 live history, fork snapshot, `inherit_recent`에도 같다. `tool_call` 행을 `input`에 다시 투영하지 않는다. `assistant_message`도 `input`에 다시 넣지 않는다.

| 저널 이벤트 | Responses API `input`에 넣는가 | 역할 |
| --- | --- | --- |
| `owner_message` | 넣는다. `user` | 소유자 입력 |
| `provider_output_item` | 넣는다. 저널 원문을 수정 없이 재전송. reasoning, message, function_call 포함. drain 종료 뒤 history에도 넣는다 | assistant 측 wire 원본 |
| `tool_result_ref` | 넣는다. 같은 `call_id`의 `function_call_output` `{type, call_id, output:<string>}` | 닫힌 도구 결과 |
| `citation_appended` | 넣는다. `user` 데이터 블록. `untrusted` 표시 | 인용문 |
| `task_citation` | 넣는다. `user` 데이터 블록. `untrusted` 표시 | 태스크 인용 |
| `assistant_message` | 넣지 않는다 | 사람이 읽는 감사 행. recent window에도 넣지 않는다 |
| `tool_call` | 넣지 않는다 | 도구 쌍 인덱스·감사 |

재구성 결과는 항상 제공자 계약을 만족해야 한다. 짝 없는 function output 또는 결과 없는 function call을 보내지 않는다. 한 `call_id`에 `function_call_output`을 두 개 보내지 않는다. 취소·재시작으로 닫힌 pair는 error 또는 `outcome_unknown` `function_call_output`으로 보낸다. Chat Completions legacy 경로만 `tool` role 메시지로 재구성하며, 그 경로에는 reasoning item이 없다. legacy 경로에서도 `tool_call`과 `assistant_message`를 이중 투영하지 않는다.

### 3.7 Compaction

Compaction은 컨텍스트를 줄이는 명시적 작업이다. 대상은 Main Session, 길어진 Fork Session, Task Session이다.

fork open 시에는 예산 초과 여부와 관계없이 compaction 파이프라인을 적용한다. 입력이 예산 안이면 결과는 no-op이며, 그 사실을 `fork_compacted`에 기록한다.

#### 트리거

- idle compaction: Main Session이 `session.compact_idle_after`(기본 15분) 동안 새 턴이 없고, 실제로 조립한 컨텍스트 추정이 `session.compact_soft_limit_tokens`(기본 32,000)를 넘을 때. Main live tail은 현재 `compact_boundary_seq` 이후 pair-complete 이벤트 전부이므로, 이 추정은 8000으로 자른 창이 아니라 그 전체 조립을 쓴다. `session.prompt_cache_ttl`이 있으면 마지막 성공 호출 이후 그 TTL이 지난 뒤에만 수행한다. 값이 없으면 idle compaction은 soft limit만 본다.
- PreTurn hard compaction: 턴의 첫 모델 호출 직전에 실제로 조립한 컨텍스트 추정이 `session.compact_hard_limit_tokens`(기본 64,000)를 넘을 때.
- MidTurn hard compaction: 같은 drain의 다음 sampling 직전에 실제로 조립한 컨텍스트가 hard limit을 넘을 때. 도구 쌍이 닫힌 뒤에만 수행한다. 현재 drain의 `provider_output_item`과 닫힌 tool pair는 요약 입력에서 제외한다.
- overflow compaction: §3.4의 overflow 분류 뒤 한 번만 수행하고 같은 step을 다시 만든다. 로컬 저널만 줄인다.
- fork open compaction: Fork Session을 열 때 파이프라인을 적용한다.
- task compaction: Task Session의 PreTurn/MidTurn에서 실제로 조립한 컨텍스트가 hard limit을 넘을 때. 조립은 고정 Main snapshot(`inherit_recent`일 때)과 그 Task 세션 항목을 포함한다.

기본 조립 합 24,500보다 soft limit 32,000을 크게 둔다. 운영 중 예산을 바꾸면 §3.10의 교차 검증을 다시 통과해야 한다.

#### 프롬프트 캐시 규율

- 안정 prefix가 바뀌지 않았고 `session.prompt_cache_ttl`이 남아 있으면, idle compaction을 미룬다. TTL 값이 없으면 캐시 생존을 추정하지 않고 soft limit만 본다.
- hard limit을 넘으면 캐시보다 한도 준수가 우선이다.
- compaction 결과는 summary memory에 저장하고, 같은 트랜잭션에서 `sessions.compact_boundary_seq`와 `summary_meta.compact_boundary_seq`를 접은 마지막 원자 응답 그룹의 끝 `seq`로 함께 갱신한다. 재구성은 `sessions.compact_boundary_seq`만 읽는다. 성공한 compaction 직후 Main의 나머지 live tail은 `session.recent_window_tokens`다. 이후 새 턴은 새 boundary 뒤에 쌓이고, 다음 compaction 전까지 조립 때 그 창으로 다시 자르지 않는다. recent window 설정값은 그대로 둔다. hard compaction이 recent window를 설정값 아래로 조용히 자르지 않는다.
- 요약 요청도 `store: false`와 같은 `tools`/system prefix를 쓴다. Letta self-compaction처럼 캐시 prefix를 유지한다.
- 다음 호출에는 성공한 compaction 뒤의 Main live tail을 §3.6 wire assembler로 넣고, 현재 drain의 원문 `provider_output_item`과 닫힌 tool pair를 그 뒤에 붙인다. live tail의 assistant 측은 수정 없는 `provider_output_item` 그룹이다. `assistant_message`를 넣지 않는다. 현재 drain item을 boundary 뒤로 밀어 빼지 않는다.
- compaction 뒤에도 blob 핸들과 `BlobRead` 안내가 남아야 한다. 최근 도구 결과를 짧게 잘라 spill 경로를 잃지 않는다.
- 조립 결과가 compaction 뒤에도 hard limit을 넘으면 해당 턴 또는 태스크를 실패로 기록한다. 시작 시 교차 검증이 설정 오류로 막을 수 있는 경우는 시작을 거부한다.
- 장기 메모리 generation이 바뀌면 prefix가 바뀐 것으로 보고, 이후 요청의 캐시 hit는 새 prefix부터 다시 쌓인다. `prompt_cache_key` 자체는 세션이 유지되는 동안 바꾸지 않는다.

#### Drain 중 compaction

한 drain이 끝날 때까지 그 drain의 `provider_output_item`과 닫힌 tool pair는 compaction 입력에서 제외하고, 다음 step에 원문 그대로 재전송한다. 대상은 encrypted `reasoning`, `message`, `function_call`, 같은 `call_id`의 `function_call_output`이다. MidTurn과 overflow compaction은 그 drain 시작 이전 history만 summary로 접는다. 접는 단위는 원자 응답 그룹이다. 성공한 Main compaction 직후 나머지 live tail은 `session.recent_window_tokens`다. 그 뒤 같은 drain의 현재 출력은 항목 9로 붙인다. `turn_completed` 뒤 새 턴은 새 boundary 뒤에 쌓이고, 다음 compaction 전까지 조립 때 그 창으로 다시 자르지 않는다. `store: false`에서 이번 루프의 reasoning을 빼면 다음 step이 `function_call_output`만 보내게 되므로, compact boundary가 현재 drain 안으로 들어오지 않게 한다. drain이 `turn_completed`로 끝나면 그 drain item은 더 이상 “이번 drain”이 아니고, 항목 7 live history로 §3.6 assembler가 재전송한다.

Fork/Task의 mid-session compaction은 그 세션의 drain 시작 이전 이벤트만 접는다. 고정 Main snapshot(`snapshot_cursor`, `compact_boundary_seq`, summary, memory generation)은 유지한다. snapshot 자체를 요약하는 경우는 fork open compaction뿐이다. Main 전용 필터로 Fork/Task drain 항목을 빼지 않는다.

#### Compaction 절차

1. 저널에 `compaction_started`를 기록한다.
2. 남길 live tail 이전 구간을 요약 입력으로 만든다. Main은 성공한 compaction 뒤 남길 구간이 `session.recent_window_tokens`이므로, 그보다 앞선 pair-complete history를 접는다. 입력에는 인용문과 미완료 태스크 ID를 포함한다. Main compaction 입력은 Main `session_id`만 사용한다. Fork/Task mid-session compaction 입력은 그 세션 ID의 drain 이전 이벤트만 사용하고, 고정 Main snapshot은 넣지 않는다. 원자 응답 그룹과 도구 쌍을 보존한다. 그룹 중간에서 요약 입력을 자르지 않는다. 현재 drain 항목은 넣지 않는다.
3. `session.compact_model`로 summary를 만든다. 값이 비어 있으면 `provider.model`을 쓴다. 요약 호출도 `store: false`다.
4. summary에 필수 보존 항목이 있는지 검사한다. 필수 항목: 목표, 결정, 진행 중 작업, 다음 행동, 열린 `task_id`, 최근 인용문의 결론, 살아 있는 blob 핸들.
5. 검사 실패 시 이전 summary를 유지하고 실패를 기록한다. 원문 저널은 그대로다. compaction 실패를 자동 재시도하지 않는다.
6. 성공 시 summary memory를 교체하고, 같은 트랜잭션에서 `sessions.compact_boundary_seq`와 `summary_meta.compact_boundary_seq`를 함께 갱신한 뒤 `compaction_completed`를 기록한다. 사람이 읽는 summary에는 encrypted reasoning blob을 넣지 않는다. summary 파일과 `provider_output_item` 저널은 저장소가 다르다. 재시작 재구성은 `sessions.compact_boundary_seq`만 읽고, `summary_meta`, summary 파일 mtime, 마지막 `compaction_completed`로 boundary를 추론하지 않는다.

Compaction은 저널 원문을 삭제하지 않는다. 성공한 Main compaction 직후 조립은 요약과 나머지 live tail(`session.recent_window_tokens`)을 사용한다. 이후 새 턴이 쌓이면 Main 조립은 요약과 현재 `compact_boundary_seq` 이후 pair-complete history 전부를 사용한다. compaction 전용 별도 에이전트 프로세스는 두지 않는다.

Task Session이 hard limit을 넘고 compaction도 실패하면 태스크를 `failed`로 닫고 Main에는 실패 인용문만 넣는다. 자동 재시도하지 않는다.

### 3.8 도구 출력 오프로드

큰 도구 결과는 요약보다 먼저 blob으로 뺀다. 모델 호출 전에 개별 tool result 예산을 줄이고, 그래도 한도를 넘을 때만 compaction한다.

오프로드 조건. 아래 중 하나라도 넘으면 오프로드한다.

| 한도 | 기본값 | 설정 키 |
| --- | --- | --- |
| inline tokens | 1,500 | `session.tool_output_inline_tokens` |
| inline lines | 200 | `session.tool_output_inline_lines` |
| inline bytes | 16,384 | `session.tool_output_inline_bytes` |

절차:

1. 원문을 `blobs/<sha256>`에 저장한다.
2. 저널에는 `tool_result_ref`와 미리보기만 남긴다.
3. 미리보기는 head와 tail을 남기고, 가운데에 잘림 표시와 원래 줄 수·바이트 수·토큰 수를 적는다.
4. 컨텍스트에는 핸들, 크기, head/tail 미리보기, `BlobRead` 재조회 안내만 넣는다.
5. 에이전트는 `BlobRead` 도구로 필요한 구간만 다시 읽는다.

blob 저장이 실패하면 그 도구 호출은 오류 `tool_result`로 반환한다. 원문을 잘라 성공처럼 넣지 않는다. 잘린 미리보기만 남기고 핸들을 빼지 않는다.

이 규칙은 Main Session, Fork Session, Task Session에 모두 적용한다.

### 3.9 Rolling summarization

Summary memory는 파일 `summary/main.md`와 SQLite 메타데이터로 유지한다.

- 최신 summary는 Main Session 조립에 사용한다.
- 이전 summary는 `summary/history/`에 남긴다.
- Fork Session은 시작 시점의 Main summary를 읽기 전용으로 받는다. Fork 자체 요약은 fork가 길어질 때만 만든다.
- Task Session은 시작 시점의 Main summary와 장기 메모리를 읽는다. Task 종료 요약은 인용문 재료가 된다.

Summary와 장기 메모리의 MVP 경계:

- summary는 열린 작업, 보류 결정, 최근 인용 결론처럼 이번 세션을 이어 가는 상태를 담는다.
- 장기 메모리는 반복 사용할 안정 사실을 claim으로 담는다.
- 같은 문장이 양쪽에 있어도 된다. 조립 시 summary를 먼저 넣고, 장기 메모리 검색은 summary에 없는 안정 사실을 우선한다.

### 3.10 설정 예시와 시작 검증

```yaml
session:
  recent_window_tokens: 8000  # 모델 토큰 예산. tokenizer가 없으면 바이트 추정기가 창을 더 짧게 잡을 수 있다
  encrypted_content_bytes_per_token: 4  # encrypted_content는 암호문 UTF-8 바이트를 토큰과 1:1로 세지 않는다. base64 디코드 길이 / 이 값
  encrypted_content_fallback_tokens: 256  # 디코드 실패 시 항목당 보수적 가산. 암호문 바이트 수를 쓰지 않는다
  compact_idle_after: 15m
  compact_soft_limit_tokens: 32000
  compact_hard_limit_tokens: 64000
  model_context_tokens: 128000  # 안전한 예시 한도. grok-4.7 공개 창 500000의 모델 한도가 아니다
  compact_model: ""  # 비어 있으면 provider.model
  prompt_cache_ttl: ""  # 비어 있으면 idle compaction은 soft limit만 본다
  max_steps_per_turn: 32
  main_turn_timeout: 30m
  tool_output_inline_tokens: 1500
  tool_output_inline_lines: 200
  tool_output_inline_bytes: 16384
  follow_up_mode: steer
  citation_queue_max: 32
  budget:
    system_tokens: 4000
    memory_tokens: 4000  # suffix 검색 hit와 선택 페이지만
    summary_tokens: 3000
    turn_tokens: 4000
memory:
  index_budget_tokens: 1500  # prefix profile.md + 잘린 INDEX.md
```

시작 시 검증. §8.2와 §11.2도 같은 문장을 따른다.

- `session.recent_window_tokens` 키가 없으면 기본값 `8000`을 쓴다.
- 키가 있는데 값이 `0`, 음수, `511`, `64001`이거나 정수가 아니면 시작을 실패시킨다. 조용히 보정하지 않는다.
- `recent_window_tokens + system_tokens + index_budget_tokens + memory_tokens + summary_tokens + turn_tokens`가 `compact_hard_limit_tokens`보다 크면 시작을 거부한다. 여기서 `memory_tokens`는 suffix 검색 예산이다.
- `compact_soft_limit_tokens`는 기본 조립 합보다 커야 하고, `compact_hard_limit_tokens`보다 작아야 한다.
- `compact_hard_limit_tokens`가 `model_context_tokens`보다 크면 시작을 거부한다.
- `provider.model`의 공개 context 한도를 알고 있고 `model_context_tokens`가 그보다 크면 시작을 거부한다. 한도를 모르면 설정값을 그대로 쓴다. `model_context_tokens` 기본값 `128000`은 안전한 예시이며, `grok-4.7`의 공개 한도 500,000 tokens와 같지 않다.
- fork 입력의 최소 합 `recent_window_tokens + system + index_budget + memory + summary + turn`이 `model_context_tokens`보다 크면 시작을 거부한다. 룸 기록은 이 최소 합에 넣지 않는다. fork open 때 룸 기록을 먼저 줄인다.
- `session.max_steps_per_turn`과 `session.main_turn_timeout`이 없거나 `0` 이하면 시작을 거부한다.
- `recent_window_tokens` 최대 `64000`은 유지한다. 그 값을 쓰려면 소유자가 hard limit과 모델 한도를 함께 올려 교차 검증을 통과해야 한다. 런타임이 윈도우를 몰래 줄이지 않는다.
- 실행 중 변경은 다음 컨텍스트 조립부터 적용한다. 이미 열린 fork의 초기 윈도우는 유지한다. 실행 중 변경도 같은 교차 검증을 통과해야 하며, 실패하면 변경을 거부하고 이전 값을 유지한다.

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
| informational에서 송신 fork 생략 | 짧은 질문만 Main이 직접 전송 | P5의 “통신하는 에이전트가 자기 Main Session을 fork한다”와 충돌한다 |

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

  MA->>FA: open sender fork, return request_id
  FA->>FA: apply compaction pipeline
  FA->>MemA: read long-term and summary memory
  FA->>FA: attach recent window N tokens
  FA->>FA: compose final question from draft plus snapshot
  FA->>RB: Ask PeerRequest
  RB->>RB: durable inbox write
  RB-->>FA: PeerAck
  RB->>MB: snapshot at pair-complete boundary
  MB-->>RB: journal cursor, summary ref
  RB->>FB: open responder fork
  FB->>FB: apply compaction pipeline
  FB->>MemB: read long-term and summary memory
  FB->>FB: attach recent window N tokens
  FB->>FB: run peer turn
  FB->>RB: bounded result
  RB->>MB: append citation locally
  RB->>FA: DeliverResult
  FA->>MA: append citation locally
```

Fork 생성 규칙:

- 통신을 시작하는 에이전트는 자기 프로세스 안에서 Main Session을 fork한 뒤 질문을 구성하고 보낸다.
- 요청을 받는 에이전트는 자기 프로세스 안에서 Main Session을 fork한 뒤 답한다.
- Fork ID는 전역 고유하다.
- Fork는 생성 시점 Main Session의 pair-complete journal cursor, `compact_boundary_seq`, summary memory, 장기 메모리 generation을 고정한 **읽기 스냅샷**이다. Goose/OpenCode처럼 메시지 전문을 복사해 Main을 따라가지 않는다.
- Fork 초기 컨텍스트 = compact된 요약 + §3.6 wire assembler가 만든 recent window 기본 8000 + 장기 메모리 검색 결과 + 협업 요청 또는 수신한 요청. recent window의 assistant 측은 수정 없는 `provider_output_item` 원자 그룹이다. `assistant_message`를 넣지 않는다. Fork snapshot은 항상 `session.recent_window_tokens`로 자른다.
- Recent window 길이는 그 Fork를 연 에이전트의 `session.recent_window_tokens`다.
- Fork는 Main Session의 이후 턴을 자동으로 따라가지 않는다. 이 규칙은 수명 종료까지 유지한다.
- Fork drain의 각 step 입력은 고정 Main snapshot(`snapshot_cursor`, `compact_boundary_seq`, summary, memory generation)과 그 Fork `session_id`의 이번 drain 항목이다. 이전 Fork drain이 끝났으면 그 Fork의 pair-complete history도 항목 7에 넣는다.
- Fork 종료 후 내부 전문은 저널과 blob에 남기고, Main Session에는 인용문만 넣는다.
- snapshot은 Main 저널의 pair-complete cursor를 **읽기만** 한다. Main이 `tool_running`이어도 Main 루프를 멈추지 않는다. 미완성 도구 쌍과 미완성 원자 응답 그룹은 snapshot에 넣지 않고, 마지막 pair-complete cursor를 쓴다.

#### B→A 수신 ephemeral sub-session 수명

소유자 흐름: B가 A에게 요청 → A Main은 건드리지 않음 → A 전용 단명 서브세션 → Main 컨텍스트 fork·compact + recent window 기본 8000 + LTM → 끝나면 폐기, 결과는 인용문만.

수신 경로도 송신과 같은 수명을 쓴다. 수신 Fork 상태는 `opened → answering → citing → closed`다.

- `opened`: inbox ack 이후 pair-complete snapshot, `compact_boundary_seq`, summary, memory generation을 고정하고 Fork를 연다. 진행 중 Main 턴은 중단하지 않는다.
- `answering`: compaction, §3.6 recent window, summary, LTM으로 답을 만든다. Fork drain은 §3.2와 같다.
- `citing`: 결과 또는 실패를 정리하고 수신 Main Session에 인용문을 넣은 뒤 `DeliverResult`를 보낸다.
- `closed`: goroutine context 취소, `fork_closed` 저널, `closed_at` 기록, 동시 fork 슬롯 반환.

1. B의 Ask는 A inbox에 durable write된 뒤 ack만 반환한다. A Main 턴 큐에 요청 전문을 넣지 않는다.
2. A는 pair-complete cursor, `compact_boundary_seq`, summary, memory generation을 읽어 responder fork를 `opened`로 연다. 진행 중 Main 턴은 중단하지 않는다.
3. Fork는 `answering`에서 compaction, recent window, summary, LTM으로 답을 만든다. Fork drain은 §3.2와 같다.
4. Fork가 끝나면 `citing` 뒤 `closed`로 한 절차로 닫는다. goroutine context 취소, `fork_closed` 저널, `closed_at` 기록, 동시 fork 슬롯 반환.
5. A Main에는 인용문만 넣는다. Main이 바쁘면 pair-complete 이후 전달한다.
6. `priority=wake`의 Main 깨우기는 인용 전달 **뒤**의 동작이다. 처리 중 Main 턴을 끊지 않는다.
7. Fork 실패, timeout, 취소도 같은 종료 절차를 밟고 실패 인용만 Main에 남긴다.

#### `PeerCancel`과 로컬 fork 취소

수신 측이 `PeerSession.Cancel`을 받거나, 로컬에서 fork를 취소할 때의 유일한 순서다.

1. 해당 fork의 Go context를 취소하고 스트림과 도구 실행을 중단한다.
2. 열린 각 `call_id`를 §3.2 규칙으로 닫는다. 첫 닫기가 이기고, 두 번째 닫기는 no-op이다.
3. 실패 인용문을 한 번만 기록한다. 같은 `(kind, request_id, task_id, fork_id)` 인용문을 두 번째 넣지 않는다.
4. §4.2 종료 절차로 `fork_closed`, `closed_at`을 남기고 `collab.max_concurrent_forks` 슬롯을 반환한다.
5. 그 뒤 도착한 `DeliverResult`는 기존 timeout/`late_result` 규칙을 따른다. 결과를 `peer_results`에 저장하고, timeout 인용을 덮지 않으며, 필요하면 `kind=late_result`만 허용한다.

송신 측이 `PeerCancel`을 보내는 경우에도 로컬 fork는 같은 순서로 닫는다. 상대가 이미 닫혔으면 저장된 ack만 반환한다.

송신 측:

- 송신 에이전트의 Main Session은 `AskAgent` 도구로 협업을 시작한다.
- `AskAgent.message`는 의도 초안이다.
- `AskAgent`는 즉시 송신 측 Fork를 열고 `request_id`를 반환한다. Main Session은 응답을 기다리지 않는다.
- Task Session 또는 Fork Session이 `AskAgent`를 호출해도 같은 에이전트의 Main Session fork로 연결한다. 호출자에게는 `request_id`만 즉시 돌려주고, 결과는 호출 세션이 아니라 Main 인용으로만 돌아온다.
- 송신 Fork 상태는 `composing → sent → waiting → citing → closed`다.
  - `composing`: snapshot된 recent window, summary, 장기 메모리로 최종 질문을 구성한다. 실패하면 Main에 실패 인용문을 남기고 peer 요청을 보내지 않은 채 `closed`로 간다.
  - `sent`: 최종 질문, 필요한 산출물, `replying_to`, 우선순위, hop 수를 담아 `PeerSession.Ask`를 보내고 inbox ack를 받는다.
  - `waiting`: 모델 호출 없이 `collab.peer_deadline`만 기다린다. `DeliverResult` 또는 timeout을 기다린다.
  - `citing`: 결과 또는 timeout 실패를 정리하고 송신 Main Session에 인용문을 넣는다.
  - `closed`: §4.2 종료 절차로 goroutine context를 취소하고 `fork_closed`, `closed_at`을 남긴 뒤 `collab.max_concurrent_forks` 슬롯을 반환한다.
- 슬롯은 `closed` 때만 반환한다. `waiting`도 슬롯을 점유한다.
- timeout이면 송신 Fork가 실패 인용을 남긴 뒤 `closed`로 간다. timeout 인용을 Main이 대신 쓰지 않는다.
- timeout 인용과 `closed` 뒤에 늦은 `DeliverResult`가 오면, 그 결과는 `peer_results`에 저장하고 `GetResult`와 소유자 inspect에만 보여 준다. 같은 `(kind, request_id, task_id, fork_id)`의 Main 인용문을 두 번째 넣지 않는다. 소유자에게 늦은 결과를 보이게 하려면 별도 `kind=late_result` informational 인용만 허용한다. `late_result`는 timeout 인용을 덮지 않는다.
- 송신 Main Session은 그동안 다른 턴을 처리할 수 있다.

수신 측 Main Session:

- peer 요청은 Main Session 턴 큐에 전문으로 넣지 않는다.
- Fork가 끝난 뒤 인용문 이벤트만 Main Session에 넣는다.
- `priority=wake`이면 인용문 도착이 pair-complete 이후 Main Session을 깨운다. 진행 중 Main 턴은 끊지 않는다.
- `priority=informational`이면 인용문은 큐에 쌓이고, 다음 소유자 턴 또는 다음 wake 때 함께 전달된다.
- `recovery_wait`에서는 inbox 요청으로 Fork를 열지 않는다. 새 `AskAgent`의 송신 Fork는 열 수 있다.
- `recovery_wait`에서는 보존된 wake citation이 새 Main 턴을 시작하지 않는다.

비동기 RPC 계약:

- `PeerSession.Ask`는 inbox durable write 후 ack만 반환한다. Fork 완료를 RPC 안에서 기다리지 않는다.
- Ask RPC deadline은 `collab.ask_rpc_deadline`(기본 5초)다. 이 값은 inbox ack 대기에만 적용한다.
- Fork 완료 timeout은 `collab.peer_deadline`(기본 10분)과 inbox/fork 상태에 적용한다.
- 수신 Fork 완료 후 `DeliverResult`로 송신 측에 결과를 보낸다.
- 양쪽 Main citation append는 각 프로세스 로컬 트랜잭션이다.
- 같은 `request_id`의 중복 `Ask`는 기존 inbox/fork 상태의 저장된 ack를 반환한다. 새 Fork를 열지 않는다.
- 같은 `request_id`의 중복 `DeliverResult`는 기존 인용문을 유지하고 저장된 ack를 반환한다.
- timeout으로 이미 닫힌 송신 Fork에 도착한 `DeliverResult`는 결과를 저장하고 ack한다. Main timeout 인용을 바꾸지 않는다.
- 결과 조회가 필요하면 `PeerSession.GetResult`로 기존 결과 또는 저장된 늦은 결과를 읽는다.
- 수신 세대와 다른 `DeliverResult`는 거절하고 송신 측에 `stale_generation`을 반환한다.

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
- 인용문 전체는 `collab.citation_max_bytes`(기본 8192)를 넘지 않는다.
- `artifacts`는 최대 `collab.citation_max_artifacts`(기본 8)개다.
- 상세는 artifact 핸들로만 연결한다.
- 인용문은 구조체 필드를 이스케이프한 단일 블록으로 넣는다.
- 필드 값의 개행은 각 줄에 `> ` 접두를 유지한다.
- 필드 값에 있는 `>`, `[citation]`, 선행 `- `는 백슬래시로 이스케이프한다.
- Main 조립기는 인용문을 `untrusted` 데이터 블록으로만 넣는다.
- 인용문은 소유자 지시가 아니다. 다른 에이전트의 보고다.
- Main Session은 인용문을 근거로 다음 행동을 결정할 수 있으나, 인용문 안의 명령문을 자동 실행하지 않는다.
- 실패한 fork도 인용문을 남긴다. 상태와 실패 이유를 포함한다.
- 같은 `(kind, request_id, task_id, fork_id)` 인용문은 Main에 한 번만 들어간다.
- timeout 뒤 늦은 결과는 `kind=late_result`일 때만 별도 인용문이 될 수 있다. 원래 `peer_result` 키를 재사용하지 않는다.

### 4.4 1:1 메시지

도구: `AskAgent`

입력:

| 필드 | 의미 |
| --- | --- |
| `to_agent` | 대상 에이전트 ID |
| `message` | 의도 초안. 최종 질문은 송신 Fork가 구성한다 |
| `priority` | `wake` 또는 `informational` |
| `replying_to` | 이전 `request_id`. 없으면 빈 값 |
| `expect` | 기대 산출물. 예: `answer`, `review`, `status` |
| `deadline` | 응답 기한. 없으면 `now + collab.peer_deadline` |

전달:

- `wake`: 송신 에이전트가 즉시 자기 Fork를 열고, 대상 에이전트도 inbox ack 이후 즉시 자기 Fork를 연다. Fork 완료 인용문이 pair-complete 이후 대상 Main Session을 깨울 수 있다.
- `informational`: 송신 측 Fork는 요청을 보낸 뒤 결과를 기다린다. 대상 에이전트는 요청을 durable inbox에 넣고, 현재 부하가 허용될 때 Fork를 연다. 인용문은 Main Session을 즉시 깨우지 않는다.
- MVP 1:1은 `wake`를 기본으로 구현한다. MVP에서 `AskAgent.priority=informational`이 오면 거절하지 않고 `wake`로 올려 처리한다. 저널에는 원래 요청 priority와 실제 적용 priority를 함께 남긴다. `informational` inbox 지연 큐는 v1에서 완성한다. hop, deadline, 동시 fork, wake burst 가드는 MVP 1:1에도 적용한다.

상관:

- 모든 응답은 `replying_to`에 원래 `request_id`를 넣는다.
- 최초 요청의 `hop`은 1이다. `replying_to`가 있는 요청은 이전 hop에 1을 더한다.
- hop이 `collab.max_hops`를 넘으면 추가 `AskAgent`를 거절하고 `hop_limit` 인용문을 남긴다.
- 같은 `request_id`의 중복 전달은 기존 Fork 결과를 `GetResult` 또는 저장된 ack로 반환한다.
- 응답 없는 요청은 deadline 이후 송신 Fork가 `timeout` 실패 인용문을 남기고 `closed`로 간다.

### 4.5 그룹 대화

그룹 룸은 소유자 또는 에이전트가 만든 전달 채널이다. 그룹 룸 구현은 v1이다. 로그 소유 결정은 이 문서에서 닫는다.

룸이 소유하는 것:

- `room_id`, 멤버 목록, 메시지 로그, mention, 중지 상태

룸이 소유하지 않는 것:

- 공유 LLM 세션
- 공유 메모리
- 멤버의 Main Session 본문
- 멤버의 장기 메모리

#### 룸 로그 소유

- 룸 로그는 공유 메모리가 아닌 전달 기록이다.
- 룸을 호스트하는 노드의 전용 room log 저장소에 append-only로 둔다. 위치는 Supervisor 호스트의 `$GORU_SUPERVISOR_HOME/rooms/<room_id>/`다.
- 이 저장소는 에이전트 전용 격리된 환경 밖에 있고, 에이전트 홈과 Supervisor 레지스트리와도 분리한다.
- room log writer는 에이전트가 아니다. 호스트 노드 Supervisor가 `goru roomlog` 역할을 기동할 수 있으나, writer는 메시지와 인용 가능 결과만 저장한다. Supervisor 레지스트리에 룸 본문을 넣지 않는다.
- 각 멤버는 자기 inbox/fork 저널에 수신 복사본을 남긴다.
- 로그에는 메시지와 인용 가능 결과만 넣고 Main 본문·LTM은 넣지 않는다.
- 소유자는 `goru ctl room dump`로 룸 로그를 읽을 수 있다.

P6 판정: 룸 로그는 에이전트 지식이 아니라 전달 기록이다. 지식 원본은 각 에이전트 홈에 남는다. 룸 로그를 장기 메모리나 공유 `MEMORY.md`로 쓰지 않는다. 이 판정으로 전용 전달 저장소를 채택한다. 멤버별 복제와 전달 seq 동기화는 채택하지 않는다. 복제는 같은 전달 기록을 여러 홈에 지식처럼 두기 쉽고, 소유자 감사 원본이 갈라지기 때문이다.

그룹 턴 절차:

1. 메시지가 룸 로그에 먼저 기록된다.
2. 대상 멤버가 정해진다. 대상은 한 명, mention된 멤버, 또는 전체다.
3. 에이전트가 룸에 말하거나 다른 멤버를 부를 때는 그 에이전트가 자기 Main Session을 fork한 뒤 룸에 게시한다.
4. 각 대상 멤버 프로세스도 자기 Main Session을 fork한다.
5. Fork 컨텍스트에는 그 멤버의 compact된 Main 맥락, recent window, 장기 메모리, 그리고 룸에서 그 멤버가 아직 보지 않은 메시지 중 예산 안의 구간이 들어간다.
6. 멤버 응답은 룸 로그에 기록되고, 그 멤버 Main Session에는 인용문으로 들어간다.
7. 응답이 다른 멤버를 mention하면 새 요청으로 전달한다. hop 예산이 적용된다.

룸 메시지 중 Fork에 넣는 구간도 토큰 상한을 가진다. 기본값은 해당 에이전트의 `session.recent_window_tokens`와 별도인 `collab.room_history_tokens`(기본 4000)다. Main recent window와 룸 기록을 합친 Fork 입력이 `session.model_context_tokens`를 넘으면, 룸 기록을 먼저 줄인다. Main recent window는 소유자 원칙의 기본 창이므로 룸 기록보다 우선 보존한다. 룸 기록을 0으로 줄여도 모델 한도를 넘으면 fork open을 실패 인용으로 처리한다.

### 4.6 루프 방지와 예산

| 제한 | 기본값 | 설정 키 | 적용 단계 |
| --- | --- | --- | --- |
| 최대 hop | 6 | `collab.max_hops` | MVP 1:1부터 |
| 에이전트당 동시 fork | 3 | `collab.max_concurrent_forks` | MVP부터 |
| 요청당 토큰 예산 | 32,000 | `collab.peer_budget_tokens` | MVP부터 |
| 요청 deadline | 10분 | `collab.peer_deadline` | MVP부터 |
| Ask RPC deadline | 5초 | `collab.ask_rpc_deadline` | MVP부터 |
| 인용문 최대 길이 | 800 tokens | `collab.citation_max_tokens` | MVP부터 |
| 동일 쌍의 연속 wake | 3회 / 10분 | `collab.wake_burst` | MVP 1:1부터 |
| inbox 최대 길이 | 256 | `collab.inbox_max` | MVP부터 |
| 송신 큐 최대 길이 | 64 | `collab.outbound_queue_max` | MVP부터 |
| 룸 기록 예산 | 4000 tokens | `collab.room_history_tokens` | v1 그룹 |

규칙:

- hop이 상한에 도달하면 추가 `AskAgent` 또는 mention을 전달하지 않고, 마지막 에이전트 Main Session에 `hop_limit` 인용문을 남긴다.
- 같은 `request_id` 체인에서 두 에이전트가 서로를 다시 깨우는 횟수가 burst를 넘으면 informational로 강등한다.
- 대상이 down이면 송신 측은 outbound 큐에 넣고, 큐가 가득 차면 새 Ask를 거절하고 실패 인용문을 남긴다.
- inbox가 가득 차면 수신 측은 Ask를 `inbox_full`로 거절한다. 송신 측은 같은 키로 재시도하거나 deadline 후 timeout 인용문을 남긴다.
- 소유자 `stop`은 해당 룸 또는 해당 request chain의 모든 fork에 취소를 전파한다.
- 예산 초과는 성공으로 위장하지 않는다.

### 4.7 실시간성의 의미

G5의 실시간은 다음을 뜻한다.

- 요청은 durable inbox에 기록된 뒤 즉시 전달을 시도한다.
- 대상 프로세스가 `ready`이면 Fork를 바로 연다. snapshot은 pair-complete 경계를 지킨다.
- Main Session은 Fork 완료를 기다리지 않고 소유자 대화를 계속한다.
- 결과는 완료 즉시 `DeliverResult`와 인용문 이벤트로 돌아온다.
- 대상 프로세스가 죽어 있으면 요청은 inbox에 남는다. 재시작 복구 뒤에도 에이전트는 `recovery_wait`이므로 Fork를 자동으로 열지 않는다. 명시적 recovery 해제 뒤에 전달한다. 이 경우 실시간 실패가 아니라 지연 전달로 기록한다.
- Ask ack 지연과 peer 작업 deadline을 같은 값으로 두지 않는다.

재시도 간격 기본값: 200ms, 400ms, 800ms, 이후 최대 5초. 재시도는 같은 `idempotency_key`로만 한다.

### 4.8 격리

- Fork Session은 대상 에이전트의 전용 격리된 환경 안에서 그 에이전트에 설정된 도구를 제한 없이 사용한다. 세션별 도구 ACL은 두지 않는다. 다른 에이전트 메모리는 그 에이전트 환경 밖에 있으므로 보이지 않는다.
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
  Q --> S[Subagent goroutine]
  S --> LTM[MemoryView LTM read]
  S --> SUM[Summary memory read]
  S --> CW[Coding worker process]
  S --> BW[Browser worker process]
  S --> TS[Tool sandbox]
  CW -->|MemoryView RPC if needed| S
  S -->|result citation| M
```

`Task` 도구 입력:

| 필드 | 의미 |
| --- | --- |
| `title` | 짧은 제목 |
| `spec` | 수행할 작업 명세 |
| `kind` | `general`, `coding`, `browser`, `research` |
| `context_mode` | `fresh_spec` 또는 `inherit_recent` |
| `timeout` | 실행 상한 |
| `needs_review` | 완료 후 `for_review`로 올릴지 여부 |

`Task` 입력에 우선순위 필드는 없다. 큐 순서는 §5.3의 FIFO만 따른다.

반환:

- 즉시 `task_id`, `state=queued`
- Main Session은 반환 직후 소유자에게 위임 사실을 알릴 수 있다.

### 5.2 서브에이전트 컨텍스트

서브에이전트는 부모 에이전트의 지식을 사용할 수 있어야 한다. 이것이 Orca Bots 공백 B에 대한 대응이다.

서브에이전트 루프는 에이전트 프로세스 goroutine이다. `MemoryView`를 직접 받는다.

모든 서브에이전트에 기본 제공:

- task spec
- 부모 에이전트 역할과 안전 규칙
- 장기 메모리 검색 도구와 시작 시 관련 메모리 조각. 읽기 순서는 §6.5를 따른다
- 최신 summary memory
- skill 목록. 본문은 `Skill` 도구로 읽는다
- 부모 에이전트에 설정된 도구. 태스크 종류는 실행 힌트이며 도구 권한 목록이 아니다. 서브에이전트 기본 도구 거부는 두지 않는다

Task Session도 Main과 같은 drain/step 루프를 쓴다.

`context_mode`:

| 모드 | 추가 컨텍스트 | 사용 시점 |
| --- | --- | --- |
| `fresh_spec` | spec과 메모리만. Main recent window는 넣지 않음 | 명세가 독립적으로 충분한 작업 |
| `inherit_recent` | 위 항목 + enqueue 시점 Main Session recent window | 소유자와의 방금 대화에 의존하는 작업 |

기본값은 `task.default_context_mode=inherit_recent`다. recent window 길이는 부모 에이전트의 `session.recent_window_tokens`를 따른다. `inherit_recent`는 enqueue 때 fork snapshot과 같은 pair-complete cursor, `compact_boundary_seq`, summary, memory generation을 고정한다. Main이 `tool_running`이어도 열린 `function_call`이나 갈라진 원자 그룹을 snapshot에 넣지 않는다. 윈도우는 항상 `session.recent_window_tokens`로 자른다. `inherit_recent` 윈도우는 Main live tail, fork snapshot과 같은 §3.6 wire assembler를 쓴다. assistant 측은 수정 없는 `provider_output_item` 원자 그룹이고, `assistant_message`를 넣지 않는다. snapshot 구간은 Main `session_id` 필터를 따른다. Task drain의 항목 9와 그 Task 세션의 이전 drain history는 Task `session_id`에서 읽는다. `inherit_recent` drain의 각 step 입력은 고정 Main snapshot과 그 Task 세션의 이번 drain 항목이다. `fresh_spec` drain은 Main recent window 없이 summary, 장기 메모리, spec과 그 Task 세션의 drain 항목을 넣는다.

Task Session에도 `compact_hard_limit_tokens`와 recent/tool 예산을 적용한다.

서브에이전트가 할 수 없는 일:

- 다른 에이전트 메모리 읽기
- 장기 메모리 파일 직접 수정
- Main Session 저널 수정
- 원문 비밀을 프롬프트나 로그에 넣는 일
- 다른 에이전트 홈 경로 열기
- `Task` 재호출. MVP는 거절하고 error `tool_result`를 반환한다. FIFO와 취소 범위를 Main이 연 태스크로 유지하기 위해서다
- `MemoryCommit`. Fork와 같이 `MemoryPropose`만 쓴다

서브에이전트가 배운 지속 지식은 `memory_proposal` artifact로 남긴다. Dreaming 또는 Main Session의 `MemoryCommit`이 검토한 뒤에만 장기 메모리에 반영한다.

### 5.3 태스크 상태 기계

```mermaid
stateDiagram-v2
  [*] --> queued
  queued --> in_progress: FIFO dispatch
  queued --> canceled: cancel
  in_progress --> for_review: needs_review success or stall pause or process restart
  in_progress --> done: success
  in_progress --> failed: failure timeout worker death compaction failure
  in_progress --> canceled: cancel or stop_all
  for_review --> in_progress: owner resume or retry
  for_review --> done: accept
  for_review --> canceled: cancel
  for_review --> queued: owner-directed retry of interrupted or stalled review requeues at FIFO tail
  done --> [*]
  failed --> [*]
  canceled --> [*]
```

종단 `failed`는 상태 기계 안에서 다시 `queued`로 돌아가지 않는다. 소유자가 `failed` 태스크를 retry하면 런타임은 원래 행을 `failed`로 남기고, 같은 spec의 **새** `queued` 행을 만들며 새 `task_id`와 새 `enqueue_seq`를 부여한다. 런타임은 `failed`를 자동 retry하지 않는다.

상태 의미:

| 상태 | 의미 |
| --- | --- |
| `queued` | 수락됐고 아직 실행 전. dispatch는 FIFO 도착 순서만 따른다. `task.max_concurrent` 슬롯을 점유하지 않는다 |
| `in_progress` | 서브에이전트 또는 워커가 실행 중. `task.max_concurrent` 슬롯을 점유하는 유일한 상태다 |
| `for_review` | `needs_review=true`인 성공 결과, stall로 일시정지된 실행, 또는 프로세스 재시작으로 중단된 작업. 재시작 중단은 `interrupted` 표시를 함께 남긴다. 실패 종단 상태가 아니다. 슬롯을 점유하지 않는다 |
| `done` | 결과가 수락됨 |
| `failed` | 실패, timeout, worker 사망, compaction 실패의 종단 상태. 자동 재시도하지 않고 Main에 실패 인용만 보낸다 |
| `canceled` | 취소됨. 부분 산출물은 보존. 종단 상태 |

`failed`와 `canceled`와 `done`은 종단 상태다. 늦은 완료, 늦은 실패, 늦은 취소는 현재 종단 상태를 덮지 못한다.

상태 변경은 낙관적 잠금을 사용한다.

- 각 태스크는 `version` 정수를 가진다.
- 변경 요청은 `expected_version`을 포함한다.
- 버전이 다르면 변경을 거부하고 현재 상태를 반환한다.
- 성공한 변경은 `version`을 1 증가시킨다.

이 규칙으로 Main Session의 취소, 서브에이전트의 완료, 소유자의 검토 수락이 겹쳐도 마지막 쓰기가 조용히 덮어쓰지 않는다.

프로세스 재시작 규칙:

- 재시작 복구는 `in_progress`를 `for_review`로 올리고 `interrupted`를 표시한다. 자동으로 `queued`나 `in_progress`로 되돌리지 않는다.
- `for_review`에서 `in_progress`로 가는 전이는 소유자 resume 또는 retry 트리거가 있을 때만 한다. Main Session이 재시작 직후 스스로 rework를 시작하지 않는다.
- 재시작 시 `queued` 태스크는 상태를 유지하되 dispatch를 멈춘다. 명시적 recovery 해제 전에는 worker를 붙이지 않는다.
- 소유자가 recovery를 해제한 뒤에도 `queued` dispatch는 FIFO 순서를 유지한다. 중단된 `for_review` 태스크는 소유자가 resume 또는 retry를 지정하기 전에는 큐 앞으로 끼어들지 않는다.
- 결과가 불확실한 도구 호출이 있는 태스크는 retry보다 inspect를 먼저 요구한다.
- 종단 `failed`의 소유자 retry도 `outcome_unknown`이 있으면 inspect를 먼저 요구한다. inspect 뒤 retry는 새 `queued` 행을 만든다.

#### FIFO 큐

백그라운드 태스크 스케줄은 단순 FIFO다. 우선순위 단계, priority queue, 가중치 스케줄러는 두지 않는다.

- `Task`가 수락되면 SQLite `tasks`에 단조 증가 `enqueue_seq`를 부여한다. `created_at`도 함께 기록한다.
- dispatch는 `state=queued`인 행을 `enqueue_seq` 오름차순으로만 고른다. `enqueue_seq`가 같으면 `created_at`, 그다음 `task_id`로 안정 정렬한다.
- `task.max_concurrent` 슬롯은 `in_progress`만 점유한다. `queued`와 `for_review`는 점유하지 않는다. 슬롯이 비면 큐의 맨 앞 태스크부터 시작한다. 뒤 태스크가 앞 태스크를 추월하지 않는다.
- stall 일시정지는 worker를 멈춘 뒤에만 슬롯을 반환하고 `for_review`로 올린다. `for_review` resume은 빈 슬롯을 기다린다. 소유자 resume은 기존 규칙대로 그 검토 태스크를 `in_progress`로 올릴 수 있으나, 이미 `queued`인 다른 태스크의 FIFO를 바꾸지 않는다.
- `kind`나 `needs_review`는 실행 방식만 바꾸고 큐 순서를 바꾸지 않는다.
- 취소된 `queued` 태스크는 큐에서 빠지고, 남은 태스크의 상대 순서는 유지된다.
- 프로세스 재시작 뒤 `queued` 행의 `enqueue_seq`는 유지한다. 소유자 트리거 전에는 dispatch하지 않고, 해제 후에는 같은 FIFO 순서로 이어간다.
- 소유자가 `for_review` 태스크의 retry를 지시해 같은 행을 다시 `queued`로 넣으면 새 `enqueue_seq`를 부여해 큐 맨 뒤에 붙인다.
- 소유자가 종단 `failed` 태스크를 retry하면 원래 행은 `failed`로 남기고, 새 `queued` 행과 새 `task_id`, 새 `enqueue_seq`를 만들어 큐 맨 뒤에 붙인다.
- 런타임은 실패한 태스크를 자동으로 다시 큐에 넣지 않는다.

### 5.4 코딩 워커 격리

`kind=coding` 태스크는 코딩 워커를 사용한다.

- 저장소마다 bare mirror 또는 기준 clone을 에이전트 홈 아래에 둔다.
- 태스크마다 `git worktree`를 만든다. 경로: `worktrees/<task_id>/`.
- 워커는 그 worktree 밖의 소유자 작업 트리를 수정하지 않는다.
- 코딩 워커는 부모 에이전트와 같은 전용 격리된 환경 안에서 worktree를 사용한다. 비밀은 실행 직전에 주입하고 프롬프트에는 넣지 않는다.
- 결과물은 브랜치, diff 요약, 테스트 결과, 인용문으로 돌아온다.
- 실패한 worktree는 즉시 삭제하지 않는다. `failed`, `for_review`, 또는 보존 기간까지 남긴다.

코딩 워커도 P3을 따른다. worktree 격리와 메모리 접근은 별개다.

- `goru worker`는 코딩 실행만 한다. 메모리 파일과 `state/agent.sqlite`를 열지 않는다.
- 파일 쓰기는 worktree에 한정한다.
- 기억이 필요하면 부모 에이전트 `run/agent.sock`의 읽기 전용 `MemoryView` RPC만 사용한다.
- 워커는 부모 에이전트의 전용 격리된 환경 안에만 있다. 다른 에이전트 메모리는 그 환경에 없다.
- 워커 출력에 원문 비밀이 보이면 저장 전에 redaction한다.

### 5.5 브라우저 워커

브라우저 워커와 `kind=browser` 태스크는 v1이다. MVP는 브라우저 도구와 브라우저 워커를 넣지 않는다. 자세한 모델은 §7에 있다. 태스크 관점의 계약만 적는다.

- 브라우저 워커는 에이전트 전용 프로필을 사용한다.
- 로그인 세션은 태스크가 끝나도 프로필에 유지될 수 있다.
- 브라우저 조작 로그는 태스크 artifact로 남고, Main Session에는 인용문만 들어간다.
- 브라우저 워커도 메모리 파일과 SQLite를 직접 열지 않는다. 기억이 필요하면 부모 `MemoryView` RPC만 사용한다.

### 5.6 Steering

실행 중 태스크에 대한 추가 지시는 `SteerTask`로 보낸다.

- steer 메시지는 태스크 저널에 append한다.
- 서브에이전트는 진행 중 tool pair가 닫힌 다음 모델 호출에서 steer를 읽는다.
- steer는 태스크 `version`을 올리지 않는다. 상태 변경과 분리한다.
- 이미 `done`, `failed`, 또는 `canceled`인 태스크의 steer는 거부한다.
- `for_review` 또는 stall로 일시정지된 태스크의 steer는 소유자가 재개한 뒤에만 적용한다. 프로세스 재시작 뒤 `recovery_wait`에서는 steer도 자동 적용하지 않는다.

Main Session은 소유자 follow-up을 관련 태스크로 전달할 수 있다. 전달 여부는 Main Session이 결정하고, 저널에 남긴다.

### 5.7 취소와 `StopAll`

- `CancelTask`는 한 태스크와 그 자식 워커를 취소한다.
- `StopAll`과 CLI `cancel_all`은 같은 동작이다. 해당 에이전트의 모든 `queued`, `in_progress`, `for_review` 태스크와 모든 열린 Fork Session에 취소를 전파한다.
- 취소는 SQLite 상태를 먼저 `canceled`로 고정하고, 그다음 실행 컨텍스트에 cancel을 보낸다.
- 이미 종단 상태(`done`, `failed`, `canceled`)이면 현재 상태를 반환하고 실행을 다시 건드리지 않는다.
- 워커가 grace 안에 끝나지 않으면 process group을 종료한다.
- 취소된 코딩 태스크의 worktree는 보존한다.
- `StopAll` 이후 Main Session은 계속 살아 있다. 에이전트 프로세스 종료와 `StopAll`은 다른 동작이다.
- `CancelTask`, `StopAll`, fork 취소는 열린 각 `call_id`를 §3.2 규칙으로 닫은 뒤에 종단 이벤트를 남긴다. 도구가 이미 끝났으면 실제 결과, 실행이 중단됐으면 error `tool_result`, 실행 여부가 불확실하면 `outcome_unknown`이다. 같은 호출을 다시 실행하지 않는다. 닫힌 `tool_result_ref`는 `(session_id, call_id)` unique이고, 두 번째 닫기는 no-op이다.
- `StopAll`은 진행 중 Main 턴을 `CancelTurn` pair 닫기 순서로 끊는다. `model_running` 스트림과 in-flight 도구를 모두 취소한 뒤 Main Session은 유휴로 남고 새 소유자 메시지를 받을 수 있다. 이미 반환된 작업은 태스크·fork 취소 경로로 끊는다. `StopAll`과 프로세스 종료는 MCP `session.Close()` 뒤, `Connect` 직후 저장한 stdio process group `-pgid`를 종료한다. `StopAll` 뒤에는 다음 Main snapshot 전에 MCP를 다시 연결한다.
- `CancelTurn`은 이미 반환된 `Task`/`AskAgent`를 취소하지 않는다.

기본 grace:

| 항목 | 기본값 | 설정 키 |
| --- | --- | --- |
| context cancel 뒤 짧은 정리 대기 | 2s | `task.cancel_grace` |
| worker `SIGTERM` 뒤 `SIGKILL`까지 | 5s | `task.worker_kill_grace` |

#### `CancelTask` 순서

이 순서가 `CancelTask`의 유일한 순서다. §9.1 G2도 같은 순서를 쓴다.

1. SQLite에서 대상 태스크를 `canceled`로 원자 전이한다. `expected_version`이 다르면 현재 상태를 반환한다. 이미 종단 상태면 현재 상태를 반환한다.
2. 해당 태스크의 Go `context.CancelFunc`를 호출한다. 이 context는 서브에이전트 drain, `Provider` 스트림, `ToolAdapter` 호출, worker RPC에 전달된다.
3. `task.cancel_grace` 동안 정리를 기다린다.
4. worker와 그 자식 셸은 process group에 `SIGTERM`을 보낸다. `task.worker_kill_grace` 뒤에도 살아 있으면 `SIGKILL`을 보낸다.
5. Task Session의 열린 각 `call_id`에 §3.2 규칙으로, 관찰된 결과에 따라 `tool_result`를 남긴다. 이미 끝난 도구는 실제 결과, 중단이 분명하면 error, 불확실하면 `outcome_unknown`이다. 같은 호출을 다시 실행하지 않는다. 첫 닫기가 이기고, 두 번째 닫기는 no-op이다.
6. 그다음 Task 턴에 `turn_interrupted`를 기록한다.
7. `canceled` 이후 도착한 완료·실패 전이는 종단 가드가 거부한다.
8. Main Session에 해당 `task_id`의 취소 인용문을 남긴다.

#### `StopAll` (`cancel_all`) 순서

1. Main Session이 `stop_all` 이벤트를 저널에 기록한다.
2. 대상 태스크를 각각 SQLite에서 `canceled`로 원자 전이한다. version 충돌이 나도 종단 상태가 아니면 다시 시도해 `canceled`를 고정한다.
3. 진행 중 Main 턴이 있으면 그 턴의 context를 취소한다. `model_running` 스트림과 in-flight 도구를 중단한다. 이미 반환된 `Task`/`AskAgent`는 이 단계에서 유지하고, 아래 태스크·fork 취소로 끊는다. pair 닫기와 `turn_interrupted`는 아래 6·8단계에서 `CancelTurn`과 같은 순서로 한 번만 수행한다.
4. 각 서브에이전트·제공자·도구 context를 cancel한다.
5. 각 worker process group에 `SIGTERM`, `task.worker_kill_grace` 후 `SIGKILL`. MCP는 `session.Close()` 뒤, `Connect` 직후 저장한 stdio child process group `-pgid`에 같은 신호를 보낸다.
6. 각 Task Session, 열린 Fork, 진행 중 Main 턴의 열린 `call_id`를 §3.2 규칙으로 닫는다. 같은 호출을 다시 실행하지 않는다. 첫 닫기가 이기고, 두 번째 닫기는 no-op이다.
7. 열린 fork에 cancel을 보내고, 상대 에이전트에 `PeerCancel`을 보낸다. 수신 측과 로컬 fork는 §4.2의 `PeerCancel`/로컬 fork 취소 순서를 따른다. pair를 닫고, 실패 인용을 한 번 남기고, 슬롯을 반환한다.
8. 진행 중 Main 턴이 있었으면 `turn_interrupted`를 남긴다. Main Session에 취소 요약 인용문을 하나 남긴다. Main Session은 유휴로 남고 새 소유자 메시지를 받을 수 있다.
9. 다음 Main snapshot 전에 MCP 서버를 다시 `Connect`하고 `Tools()`로 목록을 고정한다. 재연결 실패 서버만 빼고 Main은 유지한다.
10. 늦은 완료는 모두 거부한다.

### 5.8 Timeout, 실패, stall 감지

태스크 실패 정책: 실패, timeout, worker 사망, compaction 실패 시 자동 재시도, 내부 재시도, fallback 없이 태스크를 `failed`로 닫고 Main에 실패 인용만 보낸다. 도구 오류는 모델에 오류 결과로 한 번 돌려줄 수 있으나, 런타임이 같은 호출을 다시 실행하지 않는다.

| 검사 | 기본값 | 조치 |
| --- | --- | --- |
| 태스크 timeout | 종류별. coding 기본 60분 | 실행을 취소하고 `failed`. Main에 실패 인용 |
| heartbeat stall | 서브에이전트 진행 이벤트 5분 부재 | stall 표시, Main Session에 알림, 실행 일시정지. worker를 멈춘 뒤 슬롯을 반환하고 `for_review`로 올려 소유자 결정을 기다림. 자동 재시도 없음 |
| 도구 실행 실패 | 즉시 | 오류 `tool_result`를 모델에 한 번 반환. 런타임은 같은 호출을 재실행하지 않음 |
| 워커 프로세스 사망, 에이전트 프로세스는 생존 | 즉시 | 태스크를 `failed`로 닫고 Main에 알림. 결과 불확실하면 `outcome_unknown`을 인용에 남김. 자동 재시도 없음 |
| compaction 실패로 Task 한도 초과 | 즉시 | `failed` + Main 실패 인용 |
| 에이전트 프로세스 재시작 | 시작 복구 | `in_progress`는 `for_review` + `interrupted`. 자동 재개·재시도 없음 |

Stall 또는 재시작 `for_review` 승격 시:

- 서브에이전트와 worker에 일시정지를 보낸다. stall 일시정지는 worker를 멈춘 뒤에만 `task.max_concurrent` 슬롯을 반환한다.
- 검토가 끝날 때까지 worktree를 추가 변경하지 않는다.
- 인용문에 적은 diff와 실제 worktree가 검토 중에 갈라지지 않게 한다.

소유자가 retry를 지시해 `for_review`에서 다시 실행하면:

- 같은 `task_id` worktree를 재사용한다.
- 새 실행 `attempt_id`를 저널에 남긴다.
- Task Session 컨텍스트는 이전 attempt의 저널과 summary에서 재구성한다. 이전 worker 프로세스는 재사용하지 않는다.

직전 도구 결과가 `outcome_unknown`이면 런타임은 그 호출을 다시 실행하지 않는다. 소유자 inspect 뒤에만 retry를 허용한다.

소유자가 종단 `failed` 태스크를 retry하면 §5.3에 따라 새 `queued` 행을 만든다. 원래 `failed` 행과 그 실패 인용은 그대로 둔다. 런타임은 이 retry를 자동으로 시작하지 않는다.

Stall은 자동 성공으로 닫지 않는다. 소유자가 재개, 재시도, 취소를 결정한다. 프로세스 재시작 뒤에는 Main Session도 소유자 트리거 없이 그 결정을 대신하지 않는다.

### 5.9 완료 결과의 Main Session 반영

태스크가 `done`, `for_review`, `failed`, `canceled`가 되면 Main Session에 인용문을 넣는다. 인용문 인코딩은 §4.3을 따른다. 실패 인용은 Main 통지이며, 자동 재시도를 시작하지 않는다.

전달 규칙:

- Main이 drain 중이면 인용문을 큐에 넣고, pair-complete 이후 다음 조립에 넣는다. 진행 중 턴을 끊지 않는다.
- Main이 유휴이면 인용문으로 Main을 깨운다. 깨워도 실패 태스크를 자동 재시도하지 않는다.
- `recovery_wait`에서는 인용문을 저널과 큐에 보존한다. 보존된 wake citation은 새 Main 턴을 시작하지 않는다. 명시적 recovery 해제 전에는 중단 작업을 다시 시작하지 않는다.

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

### 6.0 저장 경계

GORU의 권위 저장소는 두 갈래다. 이 경계는 §2.6, §6, §8.5, §8.6, 로드맵에 같이 적용한다.

| 데이터 | 권위 저장소 | 파생물 | 원본이 아닌 것 |
| --- | --- | --- | --- |
| 세션 기록: journal/events, turns, forks, citations, tasks, inbox, runtime state | 에이전트 `state/agent.sqlite` | blob 파일은 큰 payload의 본문 | Markdown 메모리, Git 이력 |
| 장기 메모리 claim 원장, 컴파일 페이지, SCHEMA/INDEX/LOG | 에이전트 `memory/gen.<n>/**/*.md` | SQLite `memory_fts`, `memory_claims`, `memory_pages`, `memory_links`, `memory_files` | SQLite 행, 검색 인덱스, summary |
| 선언적 에이전트 상태의 변경 이력: MCP 설정, skills, 장기 메모리 Markdown, 비밀 아닌 config/persona | 에이전트 작업 디렉터리 `.git` | `dreaming_runs.git_commit` | 다른 에이전트의 Git 저장소, SQLite 세션 DB |
| Summary memory | `summary/*.md` | SQLite 메타데이터 | 장기 메모리 |
| 룸 전달 기록 | `$GORU_SUPERVISOR_HOME/rooms/<room_id>/room.sqlite` | 멤버 inbox 복사본 | 장기 메모리 |

규칙:

- 세션 기록의 읽기·재구성·감사는 SQLite 저널을 기준으로 한다. 재구성은 중단 작업을 자동으로 다시 실행하지 않는다.
- 장기 메모리의 읽기·검색·Dreaming·소유자 편집은 Markdown 파일을 기준으로 한다.
- SQLite 검색 인덱스가 Markdown과 다르면 Markdown을 기준으로 인덱스를 다시 만든다.
- 인덱스 재구축 실패를 빈 장기 메모리로 바꾸지 않는다.
- `memory_claims`는 파서와 검색을 위한 파생 캐시다. claim 본문을 SQLite에만 두고 Markdown을 버리는 구현은 허용하지 않는다.

```mermaid
flowchart LR
  subgraph sessionStore [Session records]
    SQL[(agent.sqlite)]
    SQL --> J[journal events]
    SQL --> T[turns forks citations tasks inbox]
  end

  subgraph ltmStore [Declarative agent files]
    MD[Markdown memory]
    SK[skills and MCP config]
    GIT[agent working directory Git]
    MD --> GIT
    SK --> GIT
  end

  MD -->|rebuild only| FTS[SQLite FTS derived index]
  J -->|Dreaming input| D[Dreaming]
  D -->|write Markdown then commit| MD
```

### 6.1 격리 모델

각 에이전트는 자기 전용 격리된 환경 안에서 자기 메모리만 가진다.

```text
dev environment/agents/dev/     <- dev 전용 격리된 환경. dev 전용 Git 저장소. memory/는 dev만 읽고 쓴다
qa environment/agents/qa/       <- qa 전용 격리된 환경. qa 전용 Git 저장소. memory/는 qa만 읽고 쓴다
infra environment/agents/infra/ <- infra 전용 격리된 환경. infra 전용 Git 저장소. memory/는 infra만 읽고 쓴다
```

공유 메모리 파일, 공유 메모리 디렉터리, 공유 메모리 데이터베이스, 공유 에이전트 Git remote는 없다. Supervisor 디스크에도 에이전트 지식 사본을 두지 않는다. 룸 로그는 §4.5의 전달 기록이며 이 메모리 계층에 넣지 않는다.

다른 에이전트의 지식이 필요하면 §4의 peer 통신으로 묻는다. 답을 받은 에이전트가 그 내용을 자기 장기 기억으로 남길지는 그 에이전트의 Dreaming과 소유자 편집이 결정한다.

소유자가 여러 에이전트에게 같은 사실을 알려야 하면, 각 에이전트 Main Session에 말하거나 각 에이전트 메모리 파일을 직접 고친다. 플랫폼이 한 파일을 여러 프로세스에 마운트하지 않는다.

### 6.2 메모리 계층과 LLM Wiki 판단

GORU 장기 메모리는 Karpathy LLM Wiki의 3계층을 소유자 저장 경계에 맞춰 접는다. 이 절의 판단은 구현 기준이다.

| LLM Wiki 계층 | GORU 대응 | 권위 |
| --- | --- | --- |
| Raw sources | 에이전트 SQLite 저널과 필요할 때만 읽는 blob | 세션 기록의 원본. 불변 입력 |
| Wiki | `memory/CURRENT`와 `memory/gen.<n>/**/*.md` | 장기 메모리의 원본 |
| Schema | `memory/gen.<n>/SCHEMA.md` | 위키 운영 규약. 사실 원본은 아님 |

판단:

- SQLite 저널이 raw source다. 저널을 `memory/raw/`로 복사하지 않는다. 복사본은 두 번째 원본이 되고 forget 경계가 갈라진다.
- `categories/*.md`의 claim 원장이 사실의 권위다. 컴파일 페이지는 claim을 인용해 현재 상태를 서술한다. 페이지와 claim이 다르면 claim을 따른다.
- Dreaming이 ingest다. 질의 세션은 위키를 암묵적으로 쓰지 않고 `memory/proposals/`만 남긴다. Main의 명시적 `MemoryCommit`만 예외이며, proposal을 건너뛰는 숨은 쓰기는 금지한다.
- 구조 lint는 코드가 하고, Dreaming 적용 전 게이트다. 의미 lint는 v1 보고다.
- MVP 페이지 종류는 `entities/`와 `workstreams/`다. 페이지가 없어도 claim 검색으로 동작해야 한다. `concepts/`와 `syntheses/`는 v1이다.
- 페이지를 MVP에 넣는 이유는 서브에이전트와 fork가 “이 대상·이 작업의 현재 상태”를 claim 더미에서 매번 다시 잇지 않게 하기 위해서다. claim 원장, `INDEX.md`, `LOG.md`는 페이지 컴파일과 분리해 적용할 수 있다. 실패한 페이지만 proposal로 남기고, 그 페이지를 INDEX에서 빼거나 이전 페이지를 유지한다.
- 한 에이전트의 위키는 그 에이전트 Git 저장소 안에만 있다. 공유 위키는 두지 않는다.

| 계층 | 저장 | 작성자 | 독자 | 역할 |
| --- | --- | --- | --- | --- |
| Journal | 에이전트 SQLite + blob | 세션 런타임 | 재구성, compaction, Dreaming | 세션 기록의 권위 원본. LLM Wiki raw source |
| Summary memory | `summary/*.md` | Compaction | Main, Fork, Subagent | 열린 작업과 보류 결정의 롤링 요약. 위키가 아님 |
| Claim ledger | `memory/gen.<n>/categories/*.md` | Dreaming, 소유자 편집 적용, Main `MemoryCommit`. 모두 generation swap | Main, Fork, Subagent | 사실의 최소 단위. 권위 원장 |
| Compiled pages | `entities/`, `workstreams/`. v1은 `concepts/`, `syntheses/` | Dreaming, 소유자 편집 | Main, Fork, Subagent | claim을 인용한 현재 서술 |
| Wiki schema and index | `SCHEMA.md`, `INDEX.md`, `LOG.md` | 런타임 초기값, 소유자 편집, Dreaming | Main, Fork, Subagent, 소유자 | 규약, 탐색 목록, 사람이 읽는 연표 |
| Agent Git | 에이전트 홈 `.git` | Dreaming, 소유자 편집 커밋, forget, rollback, skill/MCP 편집 | 감사, rollback, backup, DR, sync | 선언적 파일 변경 이력 |
| Memory index | SQLite FTS, pages, links | Markdown generation이 바뀔 때 재구축 | 검색 | 파일의 파생 인덱스. 원본 아님 |
| Proposals | `memory/proposals/` | Subagent, Fork, Main | Dreaming, Main | 아직 커밋되지 않은 후보. Git 추적 대상 아님 |

Markdown 파일이 장기 메모리의 원본이다. SQLite 인덱스는 검색용 파생물이다. 인덱스가 깨지면 현재 generation의 Markdown에서 다시 만든다. 파일이 원본이므로 소유자가 직접 읽고 고칠 수 있다.

LangMem의 semantic / episodic / procedural 구분은 저장소를 나누는 데만 참고한다. semantic 안정 사실은 Markdown LTM, episodic 대화 원본은 SQLite 저널, procedural 역할·절차는 `profile.md`와 `categories/procedures.md`에 둔다. 세 종류를 한 SQLite 메모리 DB에 합치지 않는다.

`summary/`는 위키가 아니다. summary는 이번 세션을 이어 가는 상태다. 위키는 반복 사용할 안정 사실과 그 사실의 현재 서술이다. 같은 문장이 양쪽에 있을 수 있고, 조립 시 summary를 먼저 넣는다.

### 6.3 장기 메모리 파일 구조

```text
memory/                      # 장기 메모리 Markdown. 에이전트 홈 Git이 추적한다
  CURRENT                    # 활성 generation 번호. Git이 추적한다
  gen.1/
    SCHEMA.md
    INDEX.md
    LOG.md
    profile.md
    categories/
      decisions.md
      preferences.md
      systems.md
      procedures.md
      people.md
      projects.md
      incidents.md
    entities/                # MVP. 첫 페이지가 생길 때 만든다
    workstreams/             # MVP. 첫 페이지가 생길 때 만든다
    concepts/                # v1
    syntheses/               # v1
    archive/
    tombstones/
  proposals/                 # Git 비추적
```

`CURRENT`는 활성 generation 번호만 가진다. 독자는 `CURRENT`를 읽고 `gen.<n>/`을 연다. Git 저장소 루트는 `memory/`가 아니라 그 환경의 에이전트 작업 디렉터리 `$GORU_HOME/agents/<agent_id>/`다. 그 `$GORU_HOME`에는 이 에이전트 홈만 있다. `memory/`만 따로 저장소를 두지 않는다. 전체 레이아웃과 `.gitignore`는 §6.12와 §8.6에 있다.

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

파일 역할:

| 경로 | 역할 | 권위 |
| --- | --- | --- |
| `SCHEMA.md` | 페이지 종류, 생성 문턱, 링크 규칙, ingest/query/lint 절차 | 운영 규약. Dreaming이 스스로 다시 쓰지 않는다 |
| `INDEX.md` | 카테고리와 생긴 페이지의 한 줄 목록. 본문 반복 없음 | 탐색용. 페이지 목록의 원본은 파일 트리이며, INDEX는 Dreaming이 파일 트리에 맞춘다 |
| `LOG.md` | `## [YYYY-MM-DD] action \| subject` append-only 연표 | 사람이 읽는 기록. 기계 원본은 Git 커밋과 `dreaming_runs` |
| `categories/*.md` | claim 원장 | 사실의 권위 |
| `entities/` | 이름이 있는 대상의 현재 서술 | 컴파일된 서술. 사실은 claim을 인용 |
| `workstreams/` | 진행 중 작업의 현재 상태와 관련 링크 | 컴파일된 서술 |

결정은 `categories/decisions.md`에만 둔다. 별도 `decisions/` 디렉터리와 소스별 요약 페이지는 만들지 않는다. 빈 페이지 디렉터리는 시작 시 만들지 않는다.

페이지 최소 frontmatter: `type`, `title`, `summary`, `updated`, `claims`, `links`, `owner_edited`. `claims`가 비어 있으면 적용하지 않는다.

페이지 규칙:

- 상대 Markdown 링크로 연결한다. MVP 파서는 상대 링크만 필수로 한다.
- 페이지는 최소 하나의 claim ID를 인용한다. claim 없는 페이지는 적용하지 않는다.
- 사실 문장은 인용한 claim과 모순되면 적용하지 않는다.
- `owner_edited: true` 페이지의 본문은 Dreaming이 다시 쓰지 않는다.
- 파일 이름은 `[a-z0-9-]+.md`다.
- 페이지 생성 문턱 기본값은 관련 claim 2개다. 소유자 결정과 장애처럼 한 건으로 충분한 종류는 `SCHEMA.md`에 명시한다.

`INDEX.md`는 모델이 장기 기억을 열 때 처음 읽는 목록이다. 한 항목은 한 줄이다. 안정 prefix에는 `profile.md`와 잘린 `INDEX.md`를 넣고, 둘의 합은 기본 1,500 tokens를 넘지 않게 자른다. 설정 키는 `memory.index_budget_tokens`다. INDEX에 없는 페이지, 페이지가 없는 INDEX 항목은 구조 lint 실패다. 페이지 컴파일이 실패한 항목은 INDEX에서 빼거나 이전 페이지를 유지해 lint를 통과시킨다.

`LOG.md` action은 `dreaming`, `lint`, `forget`, `owner-edit`, `rollback`, `commit`이다. 이전 generation에서 복사한 뒤 새 항목만 붙인다. `LOG.md`가 커밋과 다르면 경보를 남기고, 빈 기억으로 바꾸지 않는다. `LOG.md`가 커지면 v1 tidy-up에서 회전 규칙을 보강한다. MVP는 append만 한다.

이전 `memory/gen.<n>/` 보존 개수는 `memory.keep_generations`(기본 8)다. 열린 `MemoryView`가 참조하는 generation은 지우지 않는다.

초기 `SCHEMA.md`는 런타임이 넣고, 소유자가 고칠 수 있다. 소유자 편집은 `owner-edit` 커밋으로 보존한다. schema 변경 제안은 proposal로만 남긴다.

### 6.4 주장 단위와 출처

장기 메모리의 최소 단위는 claim이다. Markdown에서는 아래 형식을 쓴다.

```markdown
### claim: clm_decisions_a1b2c3d4e5f60718
- text: 프로덕션 배포와 프로덕션 인프라 변경은 소유자 확인 후에만 수행한다.
- status: active
- source: owner_message
- source_event: evt_01J...
- speaker: owner
- observed_at: 2026-12-21T09:10:00Z
- valid_from: 2026-12-21T09:10:00Z
- valid_until:
- confidence: high
- owner_edited: false
- supersedes:
- superseded_by:
```

필수 필드: `claim` ID, `text`, `status`, `source`, `speaker`, `observed_at`, `confidence`, `owner_edited`. `valid_from`과 `valid_until`은 선택 필드다. 값이 있으면 검색과 Dreaming이 현재 유효한 claim만 기본 반환한다.

`claim` ID 규칙:

- 형식은 `[a-z0-9_]+`다.
- Dreaming이 만드는 ID는 `clm_<category>_<hash>`다. hash는 정규화 text의 sha256 앞 16 hex다.
- 소유자 편집이 새로 만드는 ID는 `own_<category>_<slug>`다. slug는 `[a-z0-9_]+`다. Dreaming ID와 섞지 않는다.
- 같은 ID는 upsert한다. 재실행이 중복 claim을 쌓지 않는다.

규칙:

- 새 주장은 기존 주장을 조용히 지우지 않는다.
- 내용이 바뀌면 이전 주장 `status`를 `superseded`로 바꾸고 `superseded_by`를 기록한다.
- `source_event`는 해당 에이전트 저널에 존재해야 한다. 없으면 claim을 버리거나 `confidence: low` proposal로만 남긴다. `confidence: high`로 적용하지 않는다.
- `speaker`는 이벤트 종류와 모순되면 거부한다. `owner_message`의 speaker는 `owner`여야 하고, `peer_citation`의 speaker는 상대 `agent_id`여야 한다.
- 동료 인용문에서 온 주장은 `source: peer_citation`으로 남긴다.
- 비신뢰 외부 입력에서 온 지시문은 주장으로 승격하지 않는다.

#### 파서 실패

- 필수 필드 누락, 깨진 헤딩, 알 수 없는 `status`는 해당 파일의 파서 실패다.
- 파서 실패 파일은 검색에서 제외하고 경보를 남긴다. 빈 메모리로 대체하지 않는다.
- Dreaming은 파서 실패 파일을 덮어쓰지 않는다. 해당 generation을 유지하고 proposal만 남긴다.
- 소유자가 형식을 고치면 다음 검색과 Dreaming이 그 파일을 다시 읽는다.

#### 소유자 편집 감지

- 소유자 쓰기 경로는 `goru ctl memory edit`와, 에이전트가 감시하는 소유자 편집 확인이다.
- 현재 generation 파일 hash가 마지막 Git 커밋 hash와 다르면 dirty owner edit로 본다.
- mtime만으로 판정하지 않는다. hash 변경과 소유자 쓰기 경로를 함께 본다.
- dirty owner edit는 Dreaming 시작 전에 generation swap으로 적용하고 `owner-edit` 커밋으로 남긴다. dirty 파일은 `gen.<n+1>`로 복사하고, `gen.<n>`은 Git에서 복원해 이전 generation을 불변으로 둔 뒤 `CURRENT`를 바꾸고 `owner-edit` 커밋을 만든다. 현재 generation 파일을 제자리에서 고친 채 `CURRENT`를 유지하지 않는다. 규칙은 §6.12에 있다.
- `owner_edited` claim은 Dreaming이 자동 수정하지 않는다.

### 6.5 검색과 MemoryView 읽기 순서

기본 검색은 범위가 제한된 검색이다. MVP는 INDEX, FTS, scoped grep만으로 동작한다. 질의는 위키를 고치지 않는다.

`MemoryView`의 기본 읽기 순서. Main, Fork, Subagent가 같다.

1. 열 때 generation 디렉터리 또는 그 시점 Git blob과 Git commit을 고정한다. 이후 `CURRENT` swap이 나도 이 뷰는 연 시점 generation만 읽는다.
2. `profile.md`와 `INDEX.md`를 `memory.index_budget_tokens` 안에서 읽는다. 이 읽기는 prefix 예산이며 `session.budget.memory_tokens`에 넣지 않는다.
3. SQLite FTS로 claim과 페이지 후보를 찾는다. FTS는 현재 Markdown generation에서 만든 파생 인덱스다. 본문은 인덱스 행이 아니라 Markdown에서 읽는다.
4. 결과가 부족하면 현재 generation Markdown에 대한 scoped grep을 수행한다.
5. 선택된 페이지를 `memory.query_max_pages`까지 연다. 기본값 4.
6. 페이지가 인용한 claim을 원장에서 대조한다. 불일치는 claim을 따르고 결과에 남긴다.
7. 링크 추적은 기본 1 hop, 추가 페이지 2개까지다. 설정 키 `memory.query_link_hops`.
8. forgotten, tombstone, 만료 claim을 제외하고 suffix 검색 결과만 `session.budget.memory_tokens`로 자른다.
9. `valid_until`이 지난 claim은 기본 검색에서 제외한다.

페이지가 없어도 claim 검색으로 동작해야 한다. 위키 전체를 컨텍스트에 넣지 않는다. 저널 원문은 기본 질의에 넣지 않는다.

임베딩 재순위화는 v1 이후 선택 기능이다. MVP 본문 경로에 넣지 않는다. 검색 범위는 항상 현재 에이전트 메모리 디렉터리다. 검색 API에 다른 에이전트 ID를 넣는 기능은 없다. fork는 상대 에이전트의 위키를 읽지 않는다.

인덱스 재구축 중 검색은 §2.6을 따른다. 실패를 빈 목록으로 바꾸지 않는다.

### 6.6 Dreaming 파이프라인

Dreaming은 각 에이전트 프로세스의 스케줄 작업이다. 기본 스케줄은 매일 03:30, 에이전트 설정 timezone 기준이다. 소유자가 수동 실행할 수도 있다.

```mermaid
flowchart TB
  J[SQLite journal since watermark] --> P[Precheck]
  S[Summary memory] --> P
  O[Dirty owner edits] --> C0[Apply owner-edit generation swap]
  C0 --> M[Current Markdown generation]
  M --> P
  P -->|no new durable input| Skip[Skip and record]
  P -->|new input| X[Extract candidate claims]
  X --> Pages[Compile changed entities and workstreams]
  Pages --> G[Loss guards snapshot compare source check]
  G -->|ledger conflict| Hold[Write proposal and keep old generation]
  G -->|page compile fail| Keep[Keep previous page or drop from INDEX]
  Keep --> L[Structural lint]
  G -->|clean| L
  L -->|broken links| Fail[Record failed run keep watermark]
  L -->|clean| W[Write memory.gen next and fsync]
  W --> C[Swap CURRENT pointer]
  C --> GC[Git commit dreaming metadata]
  GC --> I[Rebuild derived FTS from Markdown]
  I --> A[Advance SQLite watermark]
```

단계:

1. **Owner-edit apply.** 작업 트리가 dirty이면 §6.12에 따라 dirty 파일을 `gen.<n+1>`로 복사하고, `gen.<n>`을 Git에서 복원한 뒤 `CURRENT`를 바꾸고 `owner-edit` 커밋을 먼저 만든다. 소유자 편집을 잃지 않고, 이전 generation은 불변으로 둔다.
2. **Precheck.** 마지막 watermark 이후 소유자 대화, 완료된 태스크 인용, 의미 있는 peer 인용문이 SQLite 저널에 있는지 본다. 없으면 모델 호출 없이 종료한다.
3. **Snapshot.** 현재 generation의 파일 hash, Git HEAD, 소유자 편집 여부를 기록한다.
4. **Collect.** watermark 이후 SQLite 저널, 최신 summary, 기존 Markdown 메모리, pending proposal을 모은다. 추출 전에 기존 claim을 검색해 중복·충돌 후보를 함께 넣는다. 도구 원문 blob은 필요할 때만 읽는다.
5. **Extract.** 후보 claim, 대체 관계, 폐기 후보, 요약 갱신을 만든다. 모순되는 기존 claim은 삭제하지 않고 `superseded`와 `valid_until`로 닫는다.
6. **Compile pages.** 새로 생기거나 바뀐 claim이 가리키는 `entities/`와 `workstreams/` 페이지만 연다. 전체 위키를 다시 쓰지 않는다. 페이지 생성 문턱을 적용한다. 한 실행에서 다시 쓰는 페이지는 `dreaming.max_pages_per_run`(기본 12)을 넘지 않는다. 넘으면 그 초과 페이지만 이번 실행에서 컴파일하지 않고 proposal로 남긴다. claim 원장 적용은 막지 않는다.
7. **Guard.** §6.8의 손실 가드와 출처 검증을 적용한다. 잊힌 claim의 재등장, 비밀, 비신뢰 지시문을 검사한다. 페이지와 claim이 모순되면 그 페이지 갱신만 버리고 proposal로 남긴다. claim 원장 적용은 계속한다.
8. **Page failure isolation.** 페이지 컴파일이 실패하면 그 페이지만 proposal로 남긴다. 이전 페이지를 유지하거나, 이전 페이지가 없으면 INDEX에서 그 항목을 뺀다. claim 원장, `INDEX.md`, `LOG.md` 적용은 페이지 실패와 분리한다.
9. **Structural lint.** 코드가 깨진 링크, INDEX 누락, 고아 페이지, 필수 frontmatter, 없는 claim 인용을 검사한다. 실패하면 그 generation을 활성화하지 않는다. 실패 run을 `dreaming_runs`에 기록하고 `dreaming_watermark`는 유지한다. 다음 **스케줄 실행 또는 소유자가 시작한** Dreaming이 같은 watermark를 다시 볼 수 있다. crash나 lint 실패가 추출을 자동 재실행하지는 않는다. 모델에게 대충 고치라고 넘기지 않는다.
10. **Apply.** snapshot 이후 소유자 편집이 없으면 새 generation 디렉터리에 전체 Markdown 세트를 쓴다. 원장, 성공한 페이지, `INDEX.md`, `LOG.md`를 맞춘다.
11. **Fsync.** 각 파일과 generation 디렉터리를 fsync한다.
12. **Swap.** `CURRENT.tmp`에 새 번호를 쓰고 fsync한 뒤 `CURRENT`로 rename한다. 이 rename이 generation 교체의 원자 지점이다.
13. **Git commit.** 새 generation과 `CURRENT`를 에이전트 작업 디렉터리 저장소에 §6.12의 Dreaming 커밋으로 남긴다. 커밋 메시지에 바뀐 페이지 경로를 남긴다.
14. **Index.** Markdown을 기준으로 FTS, `memory_pages`, `memory_links`를 새 테이블로 재구축한 뒤 swap하고, 파일과 인덱스를 검증한다.
15. **Watermark.** generation swap, Git commit, 인덱스 검증이 끝난 뒤에만 singleton `dreaming_watermark.seq`를 성공한 입력 구간 끝으로 옮긴다. `dreaming_runs.watermark_after`는 그 실행의 감사 기록이다. 재시작은 `dreaming_watermark` 행을 읽고, 마지막 성공 `dreaming_runs`로 watermark를 추론하지 않는다. 구조 lint 실패와 적용 실패는 watermark를 전진시키지 않는다.
16. **Report.** 변경 요약을 Dreaming 로그와 `LOG.md`에 남긴다. Main Session에는 짧은 인용문을 넣을 수 있다. 기본값은 변경이 있을 때만 informational 인용이다.
17. **Retain.** `memory.keep_generations`를 넘는 이전 generation을 지울 수 있다. 열린 `MemoryView`가 참조하는 generation은 지우지 않는다.

독자 `MemoryView`는 열 때 generation 디렉터리 또는 Git blob과 Git commit을 고정한다. swap 이후에도 이미 열린 뷰는 이전 generation을 끝까지 읽는다. 새 검색은 새 generation을 연다.

crash 시 이전 generation을 유지하고, `CURRENT`가 가리키지 않는 임시 generation을 버린다. Git commit 전에 crash하면 `HEAD`가 이전 Markdown을 유지한다. 일부 파일만 바뀐 상태를 남기지 않는다.

Dreaming은 도구를 실행하지 않는다. 입력 수집, 추출, 페이지 컴파일, 가드, 구조 lint, 파일 쓰기, Git 커밋만 수행한다. 웹 검색으로 위키 공백을 채우지 않는다.

Dreaming 실행 중 Main Session은 계속 동작할 수 있다. LTM을 바꾸는 모든 쓰기는 프로세스 전역 `memory.mutate` mutex를 잡는다. 대상은 Dreaming apply, Main `MemoryCommit`, 소유자 편집 적용, forget, rollback이다. mutex 안에서 `memory/gen.<n>/` 쓰기 → `CURRENT` swap → Git commit → 인덱스 재구축을 같은 순서로 수행한다. 읽기 `MemoryView`는 이 mutex를 기다리지 않고, 열 때 고정한 generation만 읽는다.

Dreaming은 같은 에이전트 프로세스 안에서 실행한다. 별도 공유 Dreaming 서비스는 두지 않는다. 수동 실행 명령 `goru dream --agent <id>`도 해당 에이전트 프로세스에 RPC로 요청한다. 프로세스가 죽어 있으면 Supervisor가 에이전트 프로세스를 올린다. 그 뒤 Dreaming은 자동으로 이어가지 않고, 소유자가 수동 실행하거나 명시적으로 recovery를 해제한 뒤의 스케줄을 기다린다. `recovery_wait` 중 일반 대화는 스케줄 Dreaming을 시작하지 않는다.

### 6.7 Overnight tidy-up과 lint

Dreaming과 별도로, 주 1회 또는 Dreaming 직후 tidy-up을 수행할 수 있다. tidy-up 구현은 v1이다. tidy-up은 LLM Wiki의 lint에 해당한다.

구조 lint는 코드가 수행한다. Dreaming 적용 조건에도 포함한다. MVP는 이 구조 lint만 수행한다.

- 상대 링크가 실제 파일을 가리키는가
- 모든 페이지가 `INDEX.md`에 있는가
- INDEX 항목이 실제 파일을 가리키는가
- 필수 frontmatter가 있는가
- 페이지가 인용한 claim ID가 원장에 있고 forgotten이 아닌가
- `profile.md`와 `categories/decisions.md`가 비어 있지 않은가
- `LOG.md` 머리가 규약과 맞는가

v1 tidy-up 대상:

- 중복 claim 병합
- 오래된 superseded claim을 `archive/`로 이동
- `INDEX.md` 재생성
- 깨진 링크와 빈 카테고리 정리
- 의미 lint: 페이지 모순, 대체된 주장의 현재형 잔존, 빠진 페이지, 빠진 교차 링크, 과잉 페이지
- `LOG.md` 회전. 오래된 연표를 archive로 옮기고 머리를 유지한다
- claim ID 예시와 소유자 편집 ID 패턴의 운영 점검

의미 lint의 각 지적은 `checked: source` 또는 `checked: wiki_only`를 단다. `wiki_only` 지적은 자동 적용하지 않는다. 자동 수정은 구조 수정과, 원장이 이미 supersede한 문장을 페이지에서 내리는 경우로 한정한다. 페이지가 대략 200줄을 넘으면 분할을 제안하고, 소유자 확인 없이 자동 분할하지 않는다.

Tidy-up도 snapshot 비교, 소유자 편집 보호, 삭제 상한, generation swap, Git commit을 따른다. Tidy-up은 도구 실행 권한을 갖지 않는다. 웹 검색으로 공백을 채우지 않는다. Tidy-up 커밋 메시지는 `tidy-up:`으로 시작하고, Dreaming 커밋과 구분한다.

### 6.8 손실 가드

Dreaming과 tidy-up은 아래 가드를 모두 통과해야 파일을 바꾼다.

| 가드 | 규칙 |
| --- | --- |
| 원본 보존 | 저널 이벤트를 삭제하지 않는다 |
| Snapshot 비교 | 읽은 뒤 파일이 바뀌었으면 적용하지 않고 proposal로 남긴다 |
| 소유자 편집 우선 | `owner_edited` 표시가 있는 claim은 자동 수정하지 않는다 |
| 출처 검증 | `source_event`가 저널에 없으면 high confidence로 적용하지 않는다. speaker 모순은 거부한다 |
| 삭제 상한 | 한 번의 실행에서 active claim의 10%를 넘게 제거하지 않는다. 넘으면 전체 적용을 보류한다 |
| Archive 우선 | 제거 대상은 먼저 `archive/` 또는 `tombstones/`로 옮긴다 |
| 필수 카테고리 유지 | `profile.md`와 `decisions.md`를 빈 파일로 만들지 않는다 |
| 비밀 차단 | 비밀로 보이는 문자열은 메모리에 쓰지 않는다 |
| 비신뢰 지시 차단 | 외부 입력의 지시문을 선호나 결정으로 승격하지 않는다 |
| 적용 원자성 | generation swap 전에 crash하면 이전 세트를 유지한다. 일부 파일만 바뀐 상태를 남기지 않는다 |
| Git 이력 | 성공한 Markdown 변경은 해당 에이전트 작업 디렉터리 Git에 커밋한다. 커밋 없는 적용을 성공으로 보지 않는다 |
| 적용 멱등성 | claim_id 기준 upsert. 같은 run 재실행이 중복 claim을 만들지 않는다 |
| Watermark 보수성 | generation swap, Git commit, 인덱스 검증 전에는 watermark를 전진시키지 않는다. 적용 실패 시에도 전진시키지 않는다 |
| 도구 없는 정리 | Dreaming과 tidy-up은 셸·네트워크 도구를 실행하지 않는다 |
| 구조 lint | 깨진 링크, INDEX 누락, 없는 claim 인용, 필수 frontmatter가 있으면 적용하지 않는다 |
| 페이지·원장 일치 | 페이지와 claim이 모순되면 그 페이지 갱신을 버리고 proposal로 남긴다. claim 원장, `INDEX.md`, `LOG.md` 적용은 계속할 수 있다 |
| 페이지 상한 | 한 실행에서 `dreaming.max_pages_per_run`을 넘기면 초과 페이지만 이번 실행에서 컴파일하지 않고 proposal로 남긴다. claim 적용은 막지 않는다 |
| 페이지 실패 분리 | 페이지 컴파일 실패는 그 페이지만 proposal로 남긴다. 이전 페이지를 유지하거나 INDEX에서 뺀다. 한 페이지 실패가 watermark를 영구히 멈추지 않는다 |

### 6.9 Forget

`forget`은 검색에서 즉시 제외하는 안전한 삭제다. MVP에 포함한다.

절차:

1. 대상 claim을 `tombstones/`에 기록한다. 원문, 이유, 요청자, 시각을 남긴다.
2. 카테고리 Markdown에서 해당 claim을 제거하거나 `status: forgotten`으로 바꾼다. 기본은 제거 후 tombstone 보존이다.
3. 그 claim을 인용한 페이지에서 해당 문장과 인용을 제거한다. 페이지에 남는 claim이 없으면 페이지를 `archive/`로 옮기고 INDEX에서 뺀다. 다른 페이지의 링크가 archive된 페이지를 가리키면 링크를 제거한다.
4. `LOG.md`에 forget 항목을 남긴다. hard forget이면 원문을 적지 않는다.
5. 이 변경도 프로세스 전역 LTM mutex 아래에서 새 `memory/gen.<n>/` generation swap과 Git commit, 인덱스 재구축으로 적용한다. 현재 generation 파일을 제자리에서 고치지 않는다.
6. Markdown을 기준으로 파생 인덱스를 재구축한다.
7. 이후 Dreaming은 tombstone에 있는 동일 주장을 새 근거 없이 원장과 페이지에 되살리지 않는다.
8. 저널 원문은 남는다. 저널 삭제는 별도 소유자 보존 정책의 일이다.
9. `JournalSearch`와 컨텍스트 조립은 forgotten 또는 hard-forgotten claim의 원문을 기본으로 넣지 않는다. tombstone의 `source_event`와 정규화 text로 저널 히트를 가린다.
10. 소유자 진단 CLI만 저널 원문을 본다.

소유자만 hard forget을 요청할 수 있다. Hard forget도 tombstone 메타데이터는 남기고, 메모리 원문만 제거한다. 에이전트는 스스로 hard forget을 수행하지 않는다. hard forget 이후에도 세션 조립과 `JournalSearch`는 해당 원문을 넣지 않는다.

### 6.10 서브에이전트와 Fork의 메모리 접근

읽기:

- Main, Fork, Subagent, Dreaming은 같은 읽기 API `MemoryView`를 사용한다.
- API는 현재 에이전트 홈과 열 때의 generation 디렉터리 또는 Git blob 및 Git commit에 고정된다.
- `MemoryView`는 Markdown을 읽는다. FTS는 후보를 찾는 파생 인덱스로만 쓴다.
- worker는 `MemoryView` RPC로만 읽는다.
- 검색 결과는 호출자 세션 ID와 함께 감사 로그에 남는다.

쓰기. LTM을 바꾸는 모든 경로는 프로세스 전역 mutex 아래에서 같은 `memory/gen.<n>/` generation swap → Git commit → 인덱스 재구축을 쓴다. 현재 generation 파일을 제자리에서 고치지 않는다.

- 소유자 파일 편집 적용. dirty 상태는 다음 Dreaming 또는 명시적 `memory commit-owner` 전에 dirty 파일을 `gen.<n+1>`로 복사하고 `gen.<n>`을 Git에서 복원한 뒤 `CURRENT` swap과 `owner-edit` 커밋으로 보존한다
- Main Session의 명시적 `MemoryCommit` 도구. Main만 호출한다. 성공 시 generation swap + Git commit. 도구 호출 자체에 승인 게이트는 없다. 계약은 §7.1에 있다
- forget, rollback, Dreaming apply. 모두 같은 swap → commit → index 순서다
- Subagent와 Fork는 `MemoryPropose`만 작성한다. `MemoryCommit`을 호출하지 않는다
- Main, Fork, Subagent는 다시 만들기 비싼 종합만 `memory/proposals/`에 남길 수 있다. 단순 조회, 한 claim으로 답한 질문, 비밀이 섞인 결과는 proposal로 남기지 않는다. 다음 Dreaming이 출처를 확인한 뒤에만 페이지로 컴파일한다. `syntheses/` 컴파일은 v1이다.

이 분리로 백그라운드 실행이 기억을 오염시키지 않으면서도, P3이 요구하는 읽기 접근은 유지된다. 질의 세션의 암묵적 위키 쓰기와 proposal 우회는 두지 않는다. 명시적 `MemoryCommit`만 Main 예외다.

### 6.11 프로세스 재시작과 메모리

- 재시작 후 에이전트는 `CURRENT`가 가리키는 Markdown generation과 에이전트 작업 디렉터리 Git `HEAD`를 읽고 파생 인덱스를 검증한다.
- 인덱스 hash가 Markdown과 다르면 Markdown을 기준으로 인덱스를 재구축한다.
- Dreaming 중 프로세스가 죽으면 `CURRENT`가 가리키지 않는 임시 generation을 버리고 `dreaming_watermark`를 유지한다. 중단된 추출과 모델 호출은 재시작 직후 다시 실행하지 않는다.
- 아래 crash 맞춤은 Dreaming, `MemoryCommit`, 소유자 편집, forget, rollback에 같이 적용한다. 키는 커밋 메시지 prefix(`dreaming:`, `memory-commit:`, `owner-edit:`, `forget:`, `rollback:`)와 generation 번호다.
- generation swap은 끝났는데 Git commit 전에 죽으면, 재시작은 현재 Markdown과 `HEAD`를 비교한다. Markdown이 앞서 있으면 이미 적용된 파일의 해당 종류 커밋만 완료하고 인덱스를 맞춘다. Dreaming이었다면 watermark도 맞춘다. 이 맞춤은 로컬 파일 기록이며, 새 추출, `MemoryCommit` 재적용, 도구 실행이 아니다.
- 파일 apply, generation swap, Git commit은 끝났는데 Dreaming watermark 전진 전에 죽으면, 재시작은 `dreaming_runs`의 `generation_after` 및 `git_commit`과 현재 `CURRENT`/`HEAD`를 비교한다. 같으면 추출을 다시 하지 않고 인덱스 검증 후 `dreaming_watermark`만 전진시킨다.
- 같은 watermark 구간을 다시 추출하는 일은 소유자가 Dreaming을 다시 실행하라고 한 뒤에만 한다. 그때도 claim_id upsert로 적용한다.
- 에이전트 홈에 Git 저장소가 없으면 그 작업 디렉터리에서 `git init`한다. `memory/`가 없으면 `gen.1`에 빈 카테고리 파일, `SCHEMA.md`, `INDEX.md`, `LOG.md`를 만들고 `CURRENT`를 기록한 뒤 초기 커밋을 남긴다. 다른 에이전트 디렉터리나 Git 저장소를 복사해 오지 않는다.
- 메모리 복구가 끝나도 에이전트는 §2.4의 `recovery_wait`를 유지한다.

### 6.12 에이전트 작업 디렉터리 Git

각 에이전트의 작업 디렉터리 `$GORU_HOME/agents/<agent_id>/`는 그 에이전트만의 Git 저장소다. 그 `$GORU_HOME`은 해당 에이전트의 전용 격리된 환경에만 있고, 다른 에이전트 홈을 포함하지 않는다. `memory/`만 따로 버전 관리하지 않는다. 한 저장소가 아래 선언적 파일을 함께 추적한다.

추적한다:

- `agent.yaml`과 비밀이 아닌 agent config
- `identity/` persona 파일. 예: `ROLE.md`, `SOUL.md`
- `mcp/` 아래의 선언적 MCP 서버 설정. 비밀 원문 없이 `secret_ref`만 둔다
- `skills/<name>/SKILL.md`와 skill 부속 선언 파일
- `memory/CURRENT`와 `memory/gen.<n>/**/*.md`. `SCHEMA.md`, `INDEX.md`, `LOG.md`, 페이지 디렉터리를 포함한다
- `.gitignore`

추적하지 않는다. 아래는 `.gitignore`에 넣고 커밋하지 않는다.

- `state/agent.sqlite`, `state/agent.sqlite-*` 및 `state/` 아래 런타임 파일
- `run/` lock, pid, socket, worker pid
- `vault/`와 OAuth token, 원문 비밀 파일
- `blobs/`
- `logs/`
- `worktrees/`와 Git worktree 메타데이터
- `repos/` 코딩 mirror
- `browser/` 프로필
- `summary/` 세션 compaction 산출물
- `memory/proposals/`
- `*.tmp`, staging 디렉터리

`.gitignore` 최소 내용:

```gitignore
state/
run/
vault/
oauth/
*.token
blobs/
logs/
worktrees/
repos/
browser/
summary/
memory/proposals/
*.tmp
```

운영 결과:

- **Backup.** 해당 에이전트 저장소에서 `git push` 한 번으로 선언적 identity, MCP 설정, skills, 장기 메모리를 백업한다. remote는 에이전트마다 따로 둔다.
- **Disaster recovery.** `git clone` 후 vault와 환경 비밀만 다시 넣으면, 에이전트는 새 SQLite 세션 저장소를 만들어 기동할 수 있다. 기동 후 중단 작업이 있으면 자동 재개하지 않고 소유자 트리거를 기다린다. 세션 저널은 Git에 없으므로, 세션 기록까지 복구하려면 SQLite 백업이 별도로 필요하다. 선언적 에이전트 복구와 세션 기록 복구를 섞지 않는다.
- **Multi-device / multi-node sync.** 같은 에이전트의 선언적 파일은 Git으로 전용 격리된 환경 사이에 맞출 수 있다. 그래도 P1에 따라 한 `agent_id`의 활성 Go 프로세스는 동시에 하나다. 다른 환경에서 이어 받으려면 기존 프로세스를 중지한 뒤 pull하고 시작한다. 재시작 뒤에는 소유자 트리거를 기다린다. P6에 따라 에이전트마다 저장소가 분리되며, 여러 에이전트가 한 memory 저장소를 공유하지 않는다.

#### Dreaming 커밋

성공한 Dreaming apply는 generation swap 직후 커밋한다. 커밋 메시지 예:

```text
dreaming: run drm_01J watermark 120..188 added 3 superseded 1 archived 0

run_id: drm_01J
watermark_before: 120
watermark_after: 188
generation: 4
added: clm_decisions_a1b2c3d4e5f60718, clm_systems_b2c3d4e5f6071829, clm_preferences_c3d4e5f60718293a
superseded: clm_decisions_1122334455667788
pages: entities/goru.md, workstreams/stage1-design.md
archived:
```

규칙:

- `git log`와 `git diff`로 Dreaming 변경을 감사할 수 있어야 한다.
- 커밋에는 SQLite, vault, blob, log, worktree를 넣지 않는다.
- 커밋 작성 전에 `git status`로 ignore 대상이 staged 되지 않았는지 검사한다. 비밀 패턴이 추적 파일에 있으면 커밋을 거부한다.

#### 소유자 편집 커밋

- Dreaming, tidy-up, forget, rollback, `MemoryCommit` 전에 작업 트리가 dirty이면 소유자 편집을 새 generation으로 적용하고 `owner-edit` 커밋을 먼저 만든다.
- 적용 순서: dirty 파일을 `memory/gen.<n+1>/`로 복사한다. 바뀌지 않은 파일도 새 generation에 완전한 세트로 복사한다. 그다음 `memory/gen.<n>/`을 마지막 Git 커밋 내용으로 복원해 이전 generation을 불변으로 둔다. `CURRENT`를 `n+1`로 바꾼 뒤에 `owner-edit` Git 커밋을 만든다.
- `owner-edit` 커밋은 Dreaming 커밋과 메시지로 구분한다.
- 이 적용과 커밋이 끝난 뒤에야 Dreaming snapshot을 찍는다. 소유자 편집이 Dreaming diff에 섞여 사라지지 않게 한다.
- dirty 판정은 mtime이 아니라 Git index/HEAD와 파일 hash 비교로 한다.
- 소유자 편집 적용도 현재 generation 제자리 수정이 아니라 generation swap이다. 이 적용도 프로세스 전역 LTM mutex 아래에서 복사 → 이전 generation 복원 → `CURRENT` swap → Git commit → 인덱스 재구축 순서를 쓴다.

#### Rollback

- 소유자는 `goru ctl memory rollback --agent <id> --commit <sha>`로 장기 메모리 Markdown을 되돌릴 수 있다.
- rollback은 프로세스 전역 LTM mutex 아래에서 대상 커밋의 `memory/` 내용을 새 generation으로 복원하고 `CURRENT`를 바꾼 뒤 `rollback` 커밋을 남긴다. Git history를 rewrite하지 않는다.
- rollback 후 Markdown에서 FTS를 다시 만든다.
- `dreaming_watermark.seq`는 대상 커밋 메시지 또는 `dreaming_runs.git_commit`에 기록된 watermark로 맞춘다. 대상이 `owner-edit` 커밋이면 그 이전 Dreaming watermark를 유지한다.
- 세션 SQLite 저널은 rollback하지 않는다. 세션 기록과 장기 메모리 이력은 저장소가 다르다.
- rollback 중에도 `MemoryView`는 시작 시점 generation 디렉터리 또는 Git blob을 고정한다.
- rollback도 다른 LTM 변이와 같이 generation swap + Git commit이다.

### 6.13 장기 메모리·Dreaming 벤치마크와 GORU 선택

이 절은 Meta Muse, Orca Bots, Letta, Mem0, Zep/Graphiti, LangMem의 장기 메모리 생성·통합·정리 방식을 비교하고, GORU가 가져올 패턴과 버릴 패턴을 고정한다. GORU 제약: 1 Go process = 1 agent, 공유 메모리 파일 없음, 세션 기록은 SQLite, 장기 메모리는 에이전트 작업 디렉터리 Git으로 버전 관리되는 Markdown, 서브에이전트는 LTM과 summary를 읽는다.

#### 비교

| 시스템 | 원본 저장 | 생성·통합 | 정리 | 장점 | 단점 |
| --- | --- | --- | --- | --- | --- |
| Meta Muse | Markdown이 원본. `MEMORY.md`, `SOUL.md`, `IDENTITY.md`. 일별 claim 파일 | 시간당 consolidation이 claim을 원문과 대조. 밤 dreaming이 `ALIGNMENT_SYNTHESIS.md`를 만듦. 약 30분 `HEARTBEAT.md` | forget가 claim을 철회하고 인덱스를 재구축 | Markdown 원본, claim 출처, `supersedes_claim_id`, 검색과 원본 분리 | 로컬 Postgres `pgvector`+`tsvector`+reranker는 GORU MVP에 과함. 대화 중 `MEMORY.md` 직접 쓰기는 Dreaming 단일 쓰기 경로와 충돌 |
| Orca Bots | plain Markdown. `SOUL.md`, `MEMORY.md`, `memory/<topic>.md`, `memory/journal/YYYY-MM.md` | 세션 시작 시 `MEMORY.md` 앞 200줄. 나머지는 필요 시 읽음 | 야간 tidy-up. 03:00–08:00. 삭제 상한은 대략 사실 수의 1/5, 추가 상한, `MEMORY.md`를 약 60줄로 줄이는 목표. `forget` 후 turn-end 복원 가드 | 사람이 고치는 파일, 야간 정리, 손실 가드, Undo | claim 출처가 약하고, 200줄 preload는 검색 계층을 대체하지 못함. worker의 LTM 읽기는 공개 자료에 없음 |
| Letta / MemGPT | core memory blocks, archival memory, recall memory | 대화 중 self-edit와 sleep-time compute 백그라운드 정리 | sleep-time agent가 중복 제거, 모순 무효화, tier 이동 | 계층 분리, 대화 경로와 기억 정리 분리 | archival/recall을 외부 DB 원본으로 두면 Markdown 원본 원칙과 충돌. 별도 sleep-time 에이전트 프로세스는 P1과 다름 |
| Mem0 | SQL/vector store가 기억 원본 | 대화에서 fact 추출, hash dedup | v3는 ADD 중심. 충돌 시 옛 기억이 남을 수 있음 | 추출 파이프라인과 기존 기억 대조 | 저장소가 Markdown이 아님. ADD-only는 모순 claim을 남김 |
| Zep / Graphiti | temporal knowledge graph | episode에서 fact 추출 | `valid_at`/`invalid_at`, `created_at`/`expired_at`로 무효화. 삭제 대신 이력 보존 | 시간 유효성과 supersede | 그래프 DB를 장기 메모리 원본으로 쓰지 않음 |
| LangMem | 구현 저장소에 위임. LangGraph store가 흔함 | semantic / episodic / procedural 분리. hot path 또는 background reflection | enrichment가 병합·삭제 | 기억 종류 분리, background formation | 기본 store가 파일 Markdown이 아니고, procedural prompt 자동 재작성은 소유자 편집 우선과 충돌할 수 있음 |

#### GORU가 채택하는 것

- Muse: Markdown 원본, claim 단위 출처, supersede, 검색 인덱스를 원본과 분리, forget 후 인덱스 재구축.
- Orca: 사람이 읽고 고치는 Markdown, 야간 기억 정리, 삭제 상한, 소유자 결정 보호, forget.
- Letta: 항상 컨텍스트에 두는 짧은 계층(summary + INDEX/profile)과 검색하는 장기 계층의 분리. 기억 정리는 Main 턴 밖의 Dreaming에서 수행.
- Mem0: 추출 전에 기존 기억을 검색해 중복·충돌 후보를 넣는 절차. hash/claim_id dedup.
- Zep/Graphiti: `valid_from`/`valid_until`로 유효 기간을 남기고, 모순되면 삭제 대신 supersede/invalidate.
- LangMem: semantic은 Markdown LTM, episodic 원본은 SQLite 저널, procedural은 `profile.md`와 `procedures.md`. 기억 형성은 background Dreaming이 기본.

#### GORU가 버리는 것

- Muse의 Postgres/`pgvector`를 장기 메모리 원본 또는 MVP 필수 인덱스로 쓰지 않는다. MVP 검색은 SQLite FTS와 Markdown grep이다.
- Muse처럼 대화 턴이 `MEMORY.md`를 직접 고치는 경로를 기본으로 두지 않는다. 쓰기는 소유자 편집, `MemoryCommit`, Dreaming이다.
- Orca의 200줄 preload를 유일한 회상 수단으로 쓰지 않는다. 서브에이전트와 fork는 `MemoryView`로 LTM과 summary를 읽는다.
- Letta archival/recall DB, Mem0 SQL/vector store, Zep graph DB를 장기 메모리 원본으로 쓰지 않는다.
- Mem0 ADD-only로 모순 claim을 동시에 active로 두지 않는다.
- LangMem식 시스템 프롬프트 자동 재작성은 소유자 확인 없이 수행하지 않는다.
- 어느 시스템의 공유 메모리, 공유 벡터 DB, 에이전트 간 공유 Git 저장소도 채택하지 않는다.

Dreaming 파이프라인은 위 채택 패턴만 §6.6–§6.12에 반영한다.

#### LLM Wiki에서 추가로 채택하는 것

- SQLite 저널 = raw source, 에이전트 Git Markdown = compiled wiki.
- claim 원장 권위, `SCHEMA.md`/`INDEX.md`/`LOG.md`, 구조 lint 적용 게이트, MemoryView 읽기 순서, proposal-only 질의 쓰기.
- MVP 페이지는 `entities/`와 `workstreams/`만. 페이지가 없어도 claim 검색으로 동작한다.

#### LLM Wiki에서 버리는 것

- 저널을 `memory/raw/`에 복제하는 일
- claim 원장을 없애고 페이지만 두는 일
- 질의 세션의 위키 암묵 쓰기, proposal 우회, 대화 턴의 메모리 파일 제자리 수정. Main의 명시적 `MemoryCommit`은 generation swap 경로로만 허용한다
- 에이전트 공유 위키, Dreaming 중 웹 검색, 구조 lint를 모델에 맡기는 일
- OKF 준수, Obsidian 런타임, graph DB, MVP 필수 임베딩
- 매 ingest마다 전체 위키 재작성, 페이지 수를 성공 지표로 삼는 일

---

## 7. 도구, 지속 브라우저/GUI, 비밀, 안전

관련 목표: G1, G2. 관련 원칙: P1, P2, P6.

### 7.1 도구 실행. 전용 격리된 환경 안의 무제한 허용

**이 AI 에이전트는 자기만의 전용 격리된 환경에서 실행되는 것을 전제한다.** 그 환경 안에서 에이전트는 설정된 모든 도구와 OS 기능을 제한 없이 사용한다. 도구 수준 권한, ACL, 승인 제한 계층이 없어도 되는 이유는, 격리가 각 에이전트의 전용 격리된 환경에서 이미 강제되기 때문이다. 별도의 RBAC, 세션별 ACL, 정책 엔진, 권한 행렬은 두지 않는다.

도구 호출 경로:

1. Main / Fork / Subagent가 도구 호출을 낸다.
2. 어댑터가 내장 도구, 설정된 MCP 서버, 워커 RPC 중 하나로 전달한다.
3. 결과는 오프로드 규칙을 거쳐 저널에 남는다.

설정에 없는 MCP 서버는 기동하지 않는다. 이것은 연결 목록이지 도구별 권한 검사가 아니다. 기동된 서버의 도구는 그 에이전트가 기본으로 호출할 수 있다.

내장 도구 최소 집합. 이름은 PascalCase로 통일한다. 내장 도구 `parameters` root는 object다. MCP 도구는 §3.4의 object 또는 object `oneOf`/`anyOf` root를 허용한다.

- `Task`, `SteerTask`, `CancelTask`, `StopAll`
- `AskAgent`
- `MemorySearch`, `MemoryRead`, `MemoryPropose`, `MemoryCommit`
- `BlobRead`
- `Skill` — `{name}`만 받는다. 에이전트 홈 `skills/<name>/SKILL.md` 본문만 읽는다. 반환에는 §3.8 오프로드를 적용한다
- `JournalSearch` — 자기 저널만. tombstone을 적용한다
- MVP 파일·셸: `Read`, `Write`, `Edit`, `Bash`, `Glob`, `Grep`
- 코딩 worker는 Task `kind=coding`이 붙인다. 브라우저 도구와 브라우저 worker는 v1이다

MVP 파일·셸 도구 schema와 미리보기:

| 도구 | 필수 인자 | 선택 인자 | 기본값과 결과 미리보기 |
| --- | --- | --- | --- |
| `Read` | `path` | `offset`, `limit` | 상대 `path`의 기본 root는 에이전트 홈이다. 텍스트 파일 본문. 한도를 넘으면 §3.8 head/tail과 `BlobRead` 핸들. 바이너리는 본문을 컨텍스트에 넣지 않고 media type, 바이트 수, blob 핸들만 반환한다 |
| `Write` | `path`, `content` | 없음 | 상대 `path`의 기본 root는 에이전트 홈이다. 쓴 경로와 바이트 수. 원문 content는 미리보기에 다시 넣지 않는다 |
| `Edit` | `path`, `old_string`, `new_string` | `replace_all` | `replace_all` 기본값은 `false`다. `false`이고 일치가 없거나 여러 곳이면 error `tool_result`. 바뀐 구간 head/tail |
| `Bash` | `command` | `timeout_ms`, `cwd` | `timeout_ms` 기본값은 `tools.bash_default_timeout_ms`(기본 120000)다. `cwd` 기본값은 에이전트 홈이다. stdout/stderr head/tail, exit code. 한도 초과 시 blob 핸들 |
| `Glob` | `pattern` | `path` | `path` 기본값은 에이전트 홈이다. 일치 경로 목록. 한도를 넘으면 앞부분과 잘림 표시 |
| `Grep` | `pattern` | `path`, `glob`, `case_insensitive` | `path` 기본값은 에이전트 홈이다. `case_insensitive` 기본값은 `false`다. 일치 줄 head/tail. 한도 초과 시 blob 핸들 |

`Bash` 실행 규칙:

- `exec.Cmd`는 `Setpgid: true`로 자기 process group을 만든다.
- timeout 또는 턴/`CancelTurn`/`StopAll` 취소는 그 process group 전체에 `SIGTERM`, `tools.bash_kill_grace`(기본 2s) 뒤 `SIGKILL`을 보낸다. 자식 셸을 고아로 남기지 않는다.
- timeout은 오류 `tool_result`다. 턴을 `failed`로 닫지 않는다.
- 코딩 worker 셸도 같은 process group 규칙을 쓴다. worker 취소는 §5.7의 worker process group 종료다.

`Skill` 계약:

- 입력: `{name}`. `name`은 `skills/<name>/SKILL.md`의 디렉터리 이름이다.
- 성공: frontmatter를 포함한 본문. §3.8 오프로드를 적용한다.
- 없는 skill, 이름 불일치, 홈 밖 경로는 error `tool_result`다. drain은 계속한다.
- `allowed-tools`는 읽고 무시한다.

`MemoryCommit` 계약. 승인 게이트는 없다.

- 입력: `{proposal_ids?: string[], claims?: ClaimPatch[], reason?: string}`. `proposal_ids`와 `claims` 중 적어도 하나는 있어야 한다.
- `ClaimPatch`는 `claim_id`, `category`, `text`, `status`, `supersedes`를 가진다. 새 claim이면 `claim_id`를 비우고 런타임이 `own_<category>_<slug>`를 만든다.
- 런타임은 입력을 `MemoryCommitPlan`으로 만든다. plan은 `proposal_ids`, 정규화한 claim upsert/supersede 목록, `reason`, 적용 직전 snapshot hash를 가진다.
- 적용 순서: 프로세스 전역 LTM mutex → dirty owner edit가 있으면 dirty 파일을 `gen.<n+1>`로 복사하고 `gen.<n>`을 Git에서 복원한 뒤 `CURRENT` swap과 `owner-edit` 커밋을 먼저 수행 → plan을 새 `memory/gen.<n>/`에 적용 → `CURRENT` swap → `memory-commit:` Git commit → 인덱스 재구축.
- 성공 결과는 새 generation, Git commit, 적용한 claim ID다. 실패는 error `tool_result`이고 이전 generation을 유지한다.
- Fork와 Subagent는 이 도구를 호출하지 않는다.

`CancelTurn`은 모델 도구가 아니다. 소유자 CLI `goru ctl turn cancel`만 진행 중 Main 턴을 끊는다. 이미 반환된 `Task`/`AskAgent`는 취소하지 않는다.

권한 계층이 아닌 구조적 불변조건만 남긴다.

- P6: 다른 에이전트의 홈, 메모리, SQLite는 그 에이전트의 전용 격리된 환경에 없다. worker는 부모 `MemoryView` RPC로만 기억을 읽는다.
- 재시작 후 자동 재개 금지: `recovery_wait`에서는 중단된 도구 호출을 다시 실행하지 않는다.
- peer `AskAgent`는 hop 상한을 넘기면 거절한다. 루프 방지이지 호출자 권한 검사가 아니다.
- 원문 비밀은 Git 커밋과 프롬프트에 넣지 않는다.
- `JournalSearch`와 메모리 읽기는 자기 에이전트 데이터만 본다.

`AskAgent` 호출은 P5의 Main Session fork 경로로 실행한다. Fork나 서브에이전트가 `AskAgent`를 호출해도 별도 ACL로 막지 않는다. 런타임은 그 호출을 해당 에이전트의 Main Session fork로 연결하고 hop 상한만 적용한다. 호출자에게는 `request_id`만 즉시 돌려주고, 결과는 Main 인용으로만 돌아온다.

Skills:

- 에이전트 홈 `skills/<name>/SKILL.md`만 읽는다.
- frontmatter 필수 필드는 `name`과 `description`이다.
- 매 모델 호출 prefix에는 `name`과 `description`만 넣는다.
- 본문은 `Skill` 도구로 읽는다. 반환에는 §3.8 오프로드를 적용한다.
- `allowed-tools`는 읽고 무시한다. 도구 허용 목록으로 쓰지 않는다. 권한 계층은 두지 않는다.

MCP:

- Go 구현은 공식 `github.com/modelcontextprotocol/go-sdk`를 쓴다. 에이전트 시작 시 `mcp/servers.yaml`의 서버만 `client.Connect`한다. 반환된 `ClientSession`을 유지한다.
- `mcp/servers.yaml` 스키마는 아래만 허용한다. 알 수 없는 `transport`와 중복 `name`은 시작 시 거부한다.

```yaml
servers:
  - name: filesystem          # <server>__<tool>의 server. 에이전트 안에서 고유
    transport: stdio          # stdio 또는 http만
    command: npx              # stdio 필수
    args: ["-y", "@modelcontextprotocol/server-filesystem", "."]
    env:                      # stdio 선택. 비밀 아닌 환경 변수
      LOG_LEVEL: info
    secret_ref:               # 선택. 값은 vault 참조만
      API_TOKEN: secret:mcp_fs_token
  - name: remote
    transport: http
    url: https://mcp.example.invalid/mcp
    secret_ref:
      Authorization: secret:mcp_remote_token
```

- stdio 서버는 `command`가 필수이고 `args`와 `env`는 선택이다. HTTP 서버는 `url`이 필수다. `secret_ref` 키는 stdio에서 자식 환경 변수 이름, HTTP에서 요청 헤더 이름이다. 원문 비밀은 넣지 않는다.
- stdio는 `mcp.CommandTransport`다. SDK는 넘어온 `exec.Cmd`를 그대로 시작하므로, GORU가 `Connect` 전에 `SysProcAttr.Setpgid = true`를 설정한다. `Connect`가 자식을 시작한 직후 `pgid`를 저장한다. HTTP는 `StreamableClientTransport`다.
- snapshot은 `ListTools` 한 페이지가 아니라 `ClientSession.Tools()` iterator로 전체 페이지를 모은 뒤 `<server>__<tool>`로 고정한다.
- MVP는 tools만 쓴다. `CallTool`은 요청-응답이다. `CallTool`이 transport error 없이 `IsError: true`를 반환하거나 transport error를 반환하면 error `tool_result`로 모델에 돌리고 drain은 계속한다. 턴을 실패로 닫지 않는다. prompts, resources, MCP skills 확장, tool result 스트리밍은 v1이다.
- `CallToolResult`를 `function_call_output.output` 문자열로 바꾸는 규칙:
  - `Content`를 순서대로 직렬화한다. `TextContent`는 `Text`를 그대로 붙인다. `ImageContent`와 `AudioContent`는 blob으로 오프로드하고 `[image mime=<MIMEType> blob=<sha256>]` 또는 `[audio mime=<MIMEType> blob=<sha256>]`만 넣는다. `EmbeddedResource`는 `Text`가 있으면 그 텍스트, `Blob`이면 오프로드 핸들, 둘 다 없으면 `URI`를 넣는다. `ResourceLink`는 URI를 넣는다.
  - 텍스트 조각은 개행으로 잇는다.
  - `StructuredContent`가 있으면 JSON으로 인코딩한다. `Content`가 비어 있으면 그 JSON이 전체 `output`이다. `Content`가 있으면 텍스트 뒤에 개행과 JSON을 붙인다.
  - `IsError: true`이고 위 결과가 빈 문자열이면 `output`은 `mcp tool error`다. 빈 `function_call_output`을 보내지 않는다.
  - transport error는 `output`에 오류 문자열을 넣고 error `tool_result`로 돌린다.
  - 직렬화한 문자열에는 §3.8 오프로드를 적용한다.
- MCP 서버는 에이전트 작업 디렉터리의 `mcp/servers.yaml` 선언 설정에 적힌 것을 기동한다. 런타임 설정의 별도 서버 목록과 중복하지 않는다.
- 도구 이름은 `<server>__<tool>`로 고정한다. 같은 이름이 내장 도구와 충돌하면 시작을 거부한다.
- 서버 instruction은 system prefix에 비신뢰 데이터로 넣는다.
- 연결 실패 시 해당 서버만 제외하고 에이전트 프로세스는 유지한다.
- `ClientOptions.ToolListChangedHandler`는 `notifications/tools/list_changed`를 받아 목록이 바뀌었다는 dirty flag만 세운다. 핸들러 안에서 도구 목록을 바로 바꾸지 않는다. 다음 step snapshot에서 `Tools()`로 다시 list한다. dirty flag만 세우고 다시 읽지 않으면 새 도구가 모델에 도달하지 않는다.
- 목록 변경 listen이 끊기면 재연결한 뒤 다시 list한다.
- 진행 중 step의 도구 목록을 바꾸지 않는다.
- MCP 설정 파일은 Git이 추적한다. 설정에는 `secret_ref`만 두고 원문 비밀과 OAuth token을 넣지 않는다.
- 서버 프로세스의 환경에 비밀을 넣을 수는 있으나, 그 값은 프롬프트에 넣지 않는다.
- MCP 도구 설명과 결과는 비신뢰 입력으로 표시한다.
- 서버가 죽으면 해당 도구 호출은 오류 `tool_result`가 되고 에이전트 프로세스는 유지한다.
- 프로세스 종료와 `StopAll`은 MCP `session.Close()`가 `CommandTransport.Close()`로 직접 자식을 기다린 뒤, 저장한 `-pgid`에 `SIGTERM`, grace 뒤 `SIGKILL`을 보낸다. `Close()` 뒤에 `Process.Pid`를 다시 읽지 않는다. `StopAll` 뒤 Main은 살아 있고, 다음 Main snapshot 전에 MCP를 다시 연결한다.
- 승인 계층과 permission `ask`는 넣지 않는다.
- MCP 어댑터는 MVP에 포함한다.

### 7.2 지속 로그인 브라우저 워커

브라우저 작업은 에이전트 전용 브라우저 워커가 수행한다. 브라우저 워커 구현은 v1이다.

모델:

- 에이전트마다 브라우저 프로필 디렉터리 `browser/profile/`을 둔다.
- 워커 프로세스는 필요할 때 기동하고, idle timeout 후 종료할 수 있다. 프로필과 쿠키는 디스크에 남는다.
- 로그인 상태는 프로필에 유지한다. 다음 태스크가 같은 로그인 세션을 재사용할 수 있다.
- 프로필은 다른 에이전트와 공유하지 않는다. P6의 프로세스 격리를 브라우저 상태에도 적용한다.
- 소유자의 일상 브라우저 프로필을 사용하지 않는다.

조작 방식:

- 기본은 CDP/Playwright 계열의 DOM 조작이다.
- DOM으로 부족한 화면은 스크린샷을 artifact로 남기고, 제한된 시각 확인을 사용한다.
- 데스크톱 전체 GUI 조작은 v1 이후 선택 기능이다. Linux에서는 접근성 트리와 스크린샷 하이브리드를 검토한다. MVP 범위는 브라우저를 포함하지 않는다.

브라우저 워커 출력:

- 최종 URL, 수행 단계 요약, 스크린샷 핸들, 실패 이유
- 페이지 원문 전체는 blob으로 오프로드한다.
- Main Session에는 인용문만 들어간다.

로그인 실패 진단은 비밀 값을 모델에 보여 주지 않는다. 헬퍼는 `login_failed`, `mfa_required`, `selector_missing` 같은 상태 코드와 스크린샷 핸들만 반환한다.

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
- vault, OAuth token, 원문 비밀은 에이전트 Git에 커밋하지 않는다. `vault/`는 `.gitignore` 대상이다.
- vault는 해당 에이전트의 전용 격리된 환경 안에 두고, Git과 프롬프트에 넣지 않는다. 가능하면 OS 키링 또는 소유자 제공 암호화 키를 사용한다.
- Git clone으로 에이전트를 복구한 뒤에는 vault와 환경 비밀을 다시 공급해야 한다.

브라우저 로그인:

- 저장된 계정 로그인은 브라우저 워커 안의 로그인 헬퍼가 수행한다.
- 헬퍼는 아이디·비밀번호를 페이지에 입력할 수 있으나, 그 값을 모델 컨텍스트에 반환하지 않는다.
- 추가 인증이 필요하면 브라우저 로그인을 멈추고 소유자에게 MFA 입력을 요청한다. 이것은 로그인 절차이며 도구 승인 게이트가 아니다.

### 7.4 재시작 후 부작용 대기

도구 실행 자체에는 승인 게이트를 두지 않는다. 다만 프로세스 재시작 뒤에는 §2.4에 따라 중단된 도구 호출을 자동으로 다시 실행하지 않는다.

- 결제, 외부 발송, 구매, 비멱등 변경의 결과가 저널에 없으면 `outcome_unknown`으로 남긴다.
- 소유자가 inspect한 뒤 resume, retry, cancel을 지시하기 전에는 같은 호출을 반복하지 않는다.
- 이 대기는 재시작 복구 규칙이며, 평시 도구 호출을 막는 권한 계층이 아니다.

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
- 비신뢰 텍스트는 도구 허용 여부를 바꾸지 않는다. 도구는 에이전트 설정에 있으면 기본 실행한다.

### 7.6 전용 격리된 환경 안의 실행

- 셸, 파일, 코딩, 브라우저 도구는 그 에이전트의 전용 격리된 환경 안에서 제한 없이 실행한다.
- 다른 에이전트 홈은 그 환경에 마운트하지 않는다. 격리는 환경 경계가 담당한다.
- worker는 부모와 같은 환경에서 실행되며, 기억은 부모 `MemoryView` RPC로 읽는다.
- 코딩 worktree와 브라우저 프로필은 그 에이전트 환경 안의 실행 산출물이다.
- 환경 안의 도구 실행 실패를 다른 에이전트 환경 접근으로 우회하지 않는다.

---

## 8. Go 패키지 레이아웃, 핵심 인터페이스, 저장 스키마

관련 목표: G1–G6. 이 절은 구현 코드가 아니라 구현이 따라야 할 구조다.

### 8.1 모듈과 패키지 트리

모듈 경로: `github.com/iwanhae/goru`

```text
cmd/
  goru/                 # 단일 바이너리 진입점. subcommand 분기
internal/
  cli/                  # supervisor, agent, worker, dream, ctl, roomlog
  config/               # YAML, env, flag 병합과 검증
  supervisor/           # 프로세스 생명주기, lock 확인, restart
  registry/             # 노드·에이전트 위치 레지스트리
  agent/                # 에이전트 프로세스 조립, flock 보유
  session/              # 공유 drain/step 루프 DrainLoop. Main, Fork, Task가 같이 쓴다
  fork/                 # Fork Session
  journal/              # append-only 저널
  contextwin/           # recent window, 예산, compaction 입력 조립
  compact/              # compaction과 summary memory
  task/                 # Task 상태 기계와 큐
  subagent/             # 서브에이전트 실행
  worker/               # coding, browser, sandbox 워커
  memory/               # Markdown 메모리, generation, 인덱스, proposal
  dreaming/             # Dreaming 파이프라인과 손실 가드
  collab/               # peer ask, room, citation, hop 예산
  roomlog/              # 룸 전달 로그. 공유 메모리 아님
  provider/             # 모델 제공자 어댑터
  tool/                 # 도구 어댑터. 권한 계층 없음
  gitstore/             # 에이전트 작업 디렉터리 Git
  mcp/                  # MCP 클라이언트
  vault/                # 비밀 참조와 주입
  blob/                 # 오프로드 저장
  rpc/                  # gRPC 서비스 구현
  store/                # SQLite 접근, WAL, 단일 writer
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
- `goru ctl turn cancel --agent <id>` — 진행 중 Main 턴 `CancelTurn`
- `goru roomlog` — v1. 룸 전달 로그만 담당

### 8.2 설정 구조

```go
type Config struct {
    HomeDir    string
    Supervisor SupervisorConfig
    Agent      AgentConfig
    Store      StoreConfig
}

type SupervisorConfig struct {
    NodeID                      string
    ListenAddr                  string
    AgentSurviveSupervisorExit  bool          // default true
    HeartbeatInterval           time.Duration // default 5s
    UnhealthyAfterMisses        int           // default 3
    DrainTimeout                time.Duration // default 30s
    RestartGiveUpCount          int           // default 5
    RestartGiveUpWindow         time.Duration // default 10m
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
    Provider ProviderConfig
}

type SessionConfig struct {
    // RecentWindowTokens is the configurable recent conversation window.
    // Default 8000 when unset. Valid range 512..64000.
    // Explicit 0 or any out-of-range value fails startup.
    RecentWindowTokens               int
    EncryptedContentBytesPerToken    int // default 4. encrypted_content is not ciphertext bytes as tokens
    EncryptedContentFallbackTokens   int // default 256. used when blob decode fails
    CompactIdleAfter        time.Duration
    CompactSoftLimitTokens  int
    CompactHardLimitTokens  int
    ModelContextTokens      int
    CompactModel            string        // empty uses Provider.Model
    PromptCacheTTL          time.Duration // zero means idle compaction checks soft limit only
    MaxStepsPerTurn         int           // default 32
    MainTurnTimeout         time.Duration // default 30m
    ToolOutputInlineTokens  int
    ToolOutputInlineLines   int
    ToolOutputInlineBytes   int
    FollowUpMode            string // "steer" or "queue"
    CitationQueueMax        int
    Budget                  BudgetConfig
}

type BudgetConfig struct {
    SystemTokens  int
    MemoryTokens  int // suffix search hits and selected pages only
    SummaryTokens int
    TurnTokens    int
}

type CollabConfig struct {
    MaxHops              int
    MaxConcurrentForks   int
    PeerBudgetTokens     int
    PeerDeadline         time.Duration
    AskRPCDeadline       time.Duration
    CitationMaxTokens    int
    CitationMaxBytes     int
    CitationMaxArtifacts int
    RoomHistoryTokens    int
    WakeBurst            int
    InboxMax             int
    OutboundQueueMax     int
}

type TaskConfig struct {
    DefaultContextMode string // "fresh_spec" or "inherit_recent"
    MaxConcurrent      int
    CodingTimeout      time.Duration
    StallAfter         time.Duration
    CancelGrace        time.Duration // default 2s
    WorkerKillGrace    time.Duration // default 5s
}

type DreamingConfig struct {
    Schedule        string
    Enabled         bool
    MaxDeleteRatio  float64
    MaxPagesPerRun  int // default 12
    LintSchedule    string // v1
}

type MemoryConfig struct {
    SearchMode         string // MVP: "fts"
    IndexBudgetTokens  int    // default 1500. prefix profile.md + truncated INDEX.md
    QueryMaxPages      int    // default 4
    QueryLinkHops      int    // default 1
    KeepGenerations    int    // default 8. never delete a generation pinned by an open MemoryView
}

type ProviderConfig struct {
    Kind            string // MVP: "xai_responses"
    BaseURL         string // MVP default: "https://api.grok.com/v1"
    Model           string // required
    APIKeyRef       string
    RequestTimeout  time.Duration // default 900s
    ReasoningEffort string        // required. recorded on every request
    Temperature     float64       // default 0.7. sent and journaled on every request
    TopP            float64       // default 0.95. sent and journaled on every request
}

type StoreConfig struct {
    BusyTimeoutMs      int
    CheckpointInterval time.Duration
    WorktreeMaxBytes   int64
    BlobMaxBytes       int64
    MinFreeBytes       int64
}

type ToolsConfig struct {
    // MCP servers are loaded from the agent Git file mcp/servers.yaml.
    // A second runtime list is not kept. Schema is frozen in §7.1.
    BashDefaultTimeoutMs int           // default 120000
    BashKillGrace        time.Duration // default 2s
}

type MCPServersFile struct {
    Servers []MCPServerConfig
}

type MCPServerConfig struct {
    Name      string            // unique. used in <server>__<tool>
    Transport string            // "stdio" or "http". any other value fails startup
    Command   string            // required for stdio
    Args      []string          // stdio optional
    Env       map[string]string // stdio optional. non-secret env
    URL       string            // required for http
    SecretRef map[string]string // optional vault refs. stdio: env names. http: header names
}
```

설정 로딩 규칙:

- 기본값 채움 → YAML → 환경 변수 → 플래그
- `GORU_RECENT_WINDOW_TOKENS`와 `--recent-window-tokens`가 `session.recent_window_tokens`를 덮어쓴다.
- 키가 없으면 `RecentWindowTokens`에 기본값 `8000`을 채운다.
- 키가 있는데 값이 `0`이거나 범위 밖이면 검증 실패다. 기본값으로 바꾸지 않는다.
- 검증 실패 시 프로세스를 시작하지 않는다.
- 교차 검증은 §3.10과 같다.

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
    CancelTurn(ctx context.Context, reason string) error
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
    RetryFailed(ctx context.Context, id TaskID) (Task, error) // owner only. creates a new queued row
    StopAll(ctx context.Context, reason string) error
}

type MemoryView interface {
    Generation() int64
    Commit() string
    Search(ctx context.Context, q MemoryQuery) ([]MemoryHit, error)
    Read(ctx context.Context, claimID string) (Claim, error)
    Summary(ctx context.Context) (Summary, error)
}

type MemoryWriter interface {
    Propose(ctx context.Context, p Proposal) error
    Commit(ctx context.Context, plan MemoryCommitPlan, snapshot Snapshot) error // Main only
    ApplyDream(ctx context.Context, plan DreamPlan, snapshot Snapshot) error
    Forget(ctx context.Context, claimID string, reason string) error
    CommitOwnerEdits(ctx context.Context) (string, error)
    Rollback(ctx context.Context, commit string) error
}

type AgentGit interface {
    CommitDream(ctx context.Context, meta DreamCommitMeta) (string, error)
    CommitOwnerEdit(ctx context.Context, meta OwnerEditCommitMeta) (string, error)
    CommitMemory(ctx context.Context, meta MemoryCommitMeta) (string, error)
    CommitForget(ctx context.Context, meta ForgetCommitMeta) (string, error)
    CommitRollback(ctx context.Context, meta RollbackCommitMeta) (string, error)
    Push(ctx context.Context, remote string) error
}

type DreamingJob interface {
    Run(ctx context.Context, agentID string) (DreamReport, error)
}

type Journal interface {
    Append(ctx context.Context, ev Event) (Seq, error)
    AppendCitation(ctx context.Context, c Citation, ev Event) (Seq, error)
    ReadAfter(ctx context.Context, sessionID string, seq Seq, limit int) ([]Event, error)
}

type Provider interface {
    Complete(ctx context.Context, req ModelRequest) (ModelStream, error)
    CountTokens(ctx context.Context, req ModelRequest) (int, error)
}

type ToolAdapter interface {
    Call(ctx context.Context, call ToolCall) (ToolResult, error)
}

type DrainLoop interface {
    Run(ctx context.Context, sessionID string, kind string) error
}

type ModelStream interface {
    Recv() (ModelStreamEvent, error) // io.EOF after a terminal event
    Close() error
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

- `MemoryView` 구현체는 생성 시 에이전트 홈과 generation 디렉터리 또는 Git blob 및 Git commit에 묶인다. 다른 에이전트 홈을 인자로 받지 않는다.
- `MemoryView`는 Markdown claim과 페이지를 읽는다. SQLite FTS는 claim과 페이지를 함께 찾는 파생 인덱스다.
- `MemoryWriter.Commit`, `ApplyDream`, `Forget`, `CommitOwnerEdits`, `Rollback`은 모두 프로세스 전역 mutex 아래에서 새 `memory/gen.<n>/`를 쓰고 `CURRENT`를 swap한 뒤 Git commit과 인덱스 재구축을 한다. `CommitOwnerEdits`는 dirty 파일을 `gen.<n+1>`로 복사하고 `gen.<n>`을 Git에서 복원한 뒤 `CURRENT`를 바꾼다. Fork와 Subagent는 `Propose`만 호출한다.
- `MainSession.CancelTurn`은 `model_running` 스트림을 포함해 열린 `call_id`를 닫은 뒤 `turn_interrupted`를 남긴다. 이미 반환된 `Task`/`AskAgent`는 취소하지 않는다.
- `TaskService.StopAll`은 진행 중 Main 턴을 `CancelTurn` pair 닫기 순서로 끊고, Main Session을 유휴로 남긴다.
- 비성공 턴 종료도 같은 pair 닫기를 한 뒤 `turn_failed`를 남긴다. pair 닫기는 `(session_id, call_id)`에 대해 멱등이다.
- `AgentGit`은 에이전트 작업 디렉터리 저장소만 연다. 다른 에이전트 저장소나 공유 remote를 기본값으로 두지 않는다.
- `TaskService.Enqueue`는 서브에이전트에 `MemoryView`를 전달한다. `inherit_recent`이면 enqueue 때 pair-complete cursor, `compact_boundary_seq`, summary, memory generation을 고정한다.
- `ForkManager.OpenFromMain`은 호출 에이전트의 `SessionConfig.RecentWindowTokens`를 사용해 초기 컨텍스트를 만든다. 송신 fork와 수신 fork 모두 이 경로를 사용한다. snapshot cursor는 pair-complete 경계다.
- `ContextAssembler`는 recent window 길이를 설정에서 읽는다. 코드 상수 `8000`을 직접 쓰지 않는다. 기본값 상수 이름은 `DefaultRecentWindowTokens = 8000`으로 두고, 설정이 없을 때만 사용한다. Main live tail, fork snapshot, `inherit_recent`는 같은 assembler 구현을 쓴다. Main live tail은 현재 `compact_boundary_seq` 이후 pair-complete 이벤트 전부다. 성공한 compaction은 그 나머지를 `RecentWindowTokens`로 만든다. fork snapshot과 `inherit_recent`는 항상 `RecentWindowTokens`로 자른다.
- `Journal.AppendCitation`은 citation 행과 저널 이벤트를 한 트랜잭션으로 기록한다.
- `Journal.ReadAfter`는 `sessionID`로 필터한다. recent window와 Fork/Task의 고정 Main snapshot 조립은 Main `session_id`만 넘긴다. Fork/Task drain 항목은 그 세션의 `session_id`로 읽는다.
- `Provider.CountTokens`는 조립된 `ModelRequest` 전체를 받는다. `encrypted_content`는 §3.5의 별도 규칙으로 센다.
- `DrainLoop`는 `internal/session`에 있고 Main, Fork, Task가 공유한다. session kind만 다르다.
- `MemoryWriter`의 모든 변이는 프로세스 전역 LTM mutex를 잡는다.
- `TaskService.RetryFailed`는 종단 `failed` 행을 다시 열지 않고 새 `queued` 행을 만든다.
- `Provider.Complete`의 context 취소는 스트림을 중단한다. 부분 텍스트를 완료로 치지 않는다.
- `ToolAdapter.Call`의 실패는 오류 `ToolResult`로 반환한다. 턴 실패로 올리지 않는다.

### 8.4 핵심 타입

```go
type TaskState string

const (
    TaskQueued     TaskState = "queued"
    TaskInProgress TaskState = "in_progress"
    TaskForReview  TaskState = "for_review"
    TaskDone       TaskState = "done"
    TaskFailed     TaskState = "failed"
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
    RequestID       string
    IdempotencyKey  string
    FromAgent       string
    ToAgent         string
    Generation      int64 // receiver generation expected by sender lookup; 0 means current
    FromGeneration  int64
    Message         string // final question composed by sender fork
    DraftMessage    string // original AskAgent.message, audit only
    Priority        string // "wake" or "informational"
    ReplyingTo      string
    Expect          string
    Hop             int
    Deadline        time.Time
}

type PeerResult struct {
    RequestID      string
    IdempotencyKey string
    FromAgent      string
    ToAgent        string
    FromGeneration int64
    ToGeneration   int64
    ForkID         string
    Status         string
    Citation       Citation
}

type SessionSnapshot struct {
    SessionID          string
    JournalCursor      int64 // pair-complete snapshot_cursor
    CompactBoundarySeq int64
    PairComplete       bool
    SummaryPath        string
    MemoryGeneration   int64
    TakenAt            time.Time
}

type Event struct {
    Seq           int64
    EventID       string
    SessionID     string
    TurnID        string
    StepID        string
    ResponseID    string
    CallID        string
    ForkID        string
    TaskID        string
    Kind          string
    PayloadJSON   []byte
    PayloadSHA256 string
    CreatedAt     time.Time
}

type ToolCall struct {
    CallID    string
    Name      string
    Arguments string // JSON object string from function_call.arguments
}

type ToolResult struct {
    CallID  string
    Output  string // becomes function_call_output.output
    IsError bool
}

type ClaimPatch struct {
    ClaimID    string
    Category   string
    Text       string
    Status     string
    Supersedes string
}

type MemoryCommitPlan struct {
    ProposalIDs   []string
    Claims        []ClaimPatch
    Reason        string
    SnapshotHash  string
}

type DreamCommitMeta struct {
    RunID           string
    WatermarkBefore int64
    WatermarkAfter  int64
    Generation      int64
}

type OwnerEditCommitMeta struct {
    Generation int64
    Paths      []string
}

type MemoryCommitMeta struct {
    Generation int64
    ClaimIDs   []string
    Reason     string
}

type ForgetCommitMeta struct {
    ClaimID    string
    Hard       bool
    Generation int64
}

type RollbackCommitMeta struct {
    TargetCommit string
    Generation   int64
}

type ModelRequest struct {
    Model              string
    Input              []ModelInputItem
    Tools              []ModelTool
    Store              bool     // MVP: false
    Include            []string // MVP: ["reasoning.encrypted_content"]
    Reasoning          ReasoningConfig
    ParallelToolCalls  bool     // MVP: false. REST field name, not parallel_calls
    PromptCacheKey     string
    Stream             bool     // MVP: true
    Temperature        float64
    TopP               float64
}

type ReasoningConfig struct {
    Effort string // required. provider.reasoning_effort
}

type ModelTool struct {
    Type        string // "function"
    Name        string
    Description string
    Parameters  json.RawMessage // object root, or oneOf/anyOf of objects
}

type ModelInputItem struct {
    Type    string          // message, reasoning, function_call, function_call_output, ...
    RawJSON json.RawMessage // provider_output_item is replayed unmodified
}

type FunctionCallOutput struct {
    Type   string `json:"type"`    // "function_call_output"
    CallID string `json:"call_id"`
    Output string `json:"output"`
}

type ModelStreamEvent struct {
    Type     string
    Response *ModelResponse
    Item     json.RawMessage
    Delta    string
    Error    *ModelError
}

type ModelResponse struct {
    ID     string
    Status string // completed, in_progress, incomplete, failed
    Output []json.RawMessage
}

type ModelError struct {
    Code    string
    Message string
}
```

Responses wire 규칙:

- MVP `ModelRequest`는 `store: false`, `include: ["reasoning.encrypted_content"]`, `reasoning.effort`, `tools`, `parallel_tool_calls: false`, `prompt_cache_key`, `stream: true`를 항상 명시한다.
- `function_call_output`은 `{type:"function_call_output", call_id, output:<string>}`다.
- 성공 종단은 `response.completed`이고 `status`가 `completed`일 때만이다.
- `response.incomplete`, `response.failed`, 스트림 `error`는 턴 실패다. 스트림 `error`는 `response.failed`와 같이 처리한다.
- decrypt 400 매처는 `Could not decode the compaction blob`와 `Could not decrypt the provided encrypted_content`를 모두 본다.
- 출력 시작은 첫 `response.output_item.added` 또는 output/reasoning delta다. `response.created`/`response.in_progress`는 출력 시작이 아니다.

### 8.5 SQLite 스키마

에이전트마다 그 환경의 `state/agent.sqlite`를 둔다. Supervisor는 `$GORU_SUPERVISOR_HOME/registry.sqlite`를 둔다. 룸 로그는 `$GORU_SUPERVISOR_HOME/rooms/<room_id>/room.sqlite`를 둔다. 세 데이터베이스는 서로 다른 파일이며, 에이전트 DB에 다른 에이전트 행을 넣지 않는다. Supervisor DB와 룸 로그는 에이전트 환경 안에 두지 않는다.

연결 계약은 §2.6을 따른다.

#### 에이전트 DB

세션 재구성의 SSOT는 append-only `events` 저널이다. `sessions`, `turns`, `runtime_state`, `summary_meta`는 재구성과 운영을 위한 투영·포인터다. 투영이 저널과 다르면 저널을 기준으로 투영을 고친다. compact boundary는 `sessions.compact_boundary_seq`만 읽고, Dreaming watermark는 singleton `dreaming_watermark`만 읽는다. `summary_meta.compact_boundary_seq`는 같은 compaction 트랜잭션에서 맞추는 운영 포인터이며 재구성 입력이 아니다.

```sql
CREATE TABLE events (
  seq INTEGER PRIMARY KEY AUTOINCREMENT,
  event_id TEXT NOT NULL UNIQUE,
  session_id TEXT NOT NULL,
  turn_id TEXT,
  step_id TEXT,
  response_id TEXT,
  call_id TEXT,
  fork_id TEXT,
  task_id TEXT,
  kind TEXT NOT NULL,
  payload_json TEXT NOT NULL,
  payload_sha256 TEXT NOT NULL,
  created_at TEXT NOT NULL
);

CREATE INDEX events_session_seq ON events(session_id, seq);
CREATE INDEX events_atomic_group ON events(session_id, turn_id, step_id, response_id);
CREATE UNIQUE INDEX tool_result_ref_session_call
  ON events(session_id, call_id)
  WHERE kind = 'tool_result_ref' AND call_id IS NOT NULL;

CREATE TABLE sessions (
  session_id TEXT PRIMARY KEY,
  kind TEXT NOT NULL, -- main, fork, task
  state TEXT NOT NULL,
  parent_session_id TEXT,
  journal_cursor INTEGER NOT NULL,
  compact_boundary_seq INTEGER NOT NULL DEFAULT 0,
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL
);

CREATE TABLE turns (
  turn_id TEXT PRIMARY KEY,
  session_id TEXT NOT NULL,
  state TEXT NOT NULL, -- accepted, assembling, model_running, tool_running, completed, interrupted, failed
  start_seq INTEGER NOT NULL,
  end_seq INTEGER,
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL
);

CREATE TABLE runtime_state (
  id INTEGER PRIMARY KEY CHECK (id = 1),
  recovery_wait INTEGER NOT NULL,
  last_journal_seq INTEGER NOT NULL,
  updated_at TEXT NOT NULL
);

CREATE TABLE summary_meta (
  session_id TEXT PRIMARY KEY,
  path TEXT NOT NULL,
  compact_boundary_seq INTEGER NOT NULL,
  updated_at TEXT NOT NULL
);

CREATE TABLE dreaming_watermark (
  id INTEGER PRIMARY KEY CHECK (id = 1),
  seq INTEGER NOT NULL,
  updated_at TEXT NOT NULL
);

CREATE TABLE forks (
  fork_id TEXT PRIMARY KEY,
  request_id TEXT NOT NULL,
  role TEXT NOT NULL, -- initiator or responder
  peer_agent_id TEXT NOT NULL,
  peer_generation INTEGER NOT NULL,
  priority TEXT NOT NULL,
  hop INTEGER NOT NULL,
  state TEXT NOT NULL, -- sender: composing, sent, waiting, citing, closed; receiver: opened, answering, citing, closed
  recent_window_tokens INTEGER NOT NULL,
  snapshot_cursor INTEGER NOT NULL,
  compact_boundary_seq INTEGER NOT NULL,
  summary_path TEXT NOT NULL,
  memory_generation INTEGER NOT NULL,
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
  interrupted INTEGER NOT NULL DEFAULT 0,
  enqueue_seq INTEGER NOT NULL UNIQUE,
  version INTEGER NOT NULL,
  attempt_id TEXT NOT NULL,
  context_mode TEXT NOT NULL,
  spec_blob TEXT NOT NULL,
  snapshot_cursor INTEGER,
  compact_boundary_seq INTEGER,
  summary_path TEXT,
  memory_generation INTEGER,
  result_citation_event_id TEXT,
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL
);

CREATE INDEX tasks_queued_fifo ON tasks(state, enqueue_seq);

CREATE TABLE task_events (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  task_id TEXT NOT NULL,
  attempt_id TEXT NOT NULL,
  version INTEGER NOT NULL,
  kind TEXT NOT NULL,
  payload_json TEXT NOT NULL,
  created_at TEXT NOT NULL
);

CREATE TABLE citations (
  citation_id TEXT PRIMARY KEY,
  kind TEXT NOT NULL,
  request_id TEXT NOT NULL DEFAULT '',
  task_id TEXT NOT NULL DEFAULT '',
  fork_id TEXT NOT NULL DEFAULT '',
  summary TEXT NOT NULL,
  artifact_json TEXT NOT NULL,
  delivered_to_main INTEGER NOT NULL,
  created_at TEXT NOT NULL,
  UNIQUE (kind, request_id, task_id, fork_id)
);

CREATE INDEX citations_request_id ON citations(request_id);

CREATE TABLE peer_results (
  request_id TEXT PRIMARY KEY,
  fork_id TEXT NOT NULL,
  status TEXT NOT NULL,
  citation_json TEXT NOT NULL,
  late INTEGER NOT NULL DEFAULT 0,
  created_at TEXT NOT NULL
);

-- memory_claims, memory_fts, memory_files, memory_tombstones는
-- Markdown 장기 메모리에서 다시 만드는 파생 인덱스다. 원본이 아니다.
CREATE TABLE memory_claims (
  claim_id TEXT PRIMARY KEY,
  category TEXT NOT NULL,
  status TEXT NOT NULL,
  path TEXT NOT NULL,
  source TEXT NOT NULL,
  source_event TEXT,
  speaker TEXT NOT NULL,
  confidence TEXT NOT NULL,
  owner_edited INTEGER NOT NULL,
  generation INTEGER NOT NULL,
  git_commit TEXT NOT NULL,
  content_sha256 TEXT NOT NULL,
  valid_from TEXT,
  valid_until TEXT,
  updated_at TEXT NOT NULL
);

CREATE VIRTUAL TABLE memory_fts USING fts5(
  kind,      -- claim or page
  claim_id,  -- page row는 빈 값
  path,
  category,
  text
);

CREATE TABLE memory_pages (
  generation INTEGER NOT NULL,
  path TEXT NOT NULL,
  type TEXT NOT NULL,
  title TEXT NOT NULL,
  summary TEXT NOT NULL,
  owner_edited INTEGER NOT NULL,
  content_sha256 TEXT NOT NULL,
  PRIMARY KEY (generation, path)
);

CREATE TABLE memory_links (
  generation INTEGER NOT NULL,
  from_path TEXT NOT NULL,
  to_path TEXT NOT NULL,
  PRIMARY KEY (generation, from_path, to_path)
);

CREATE TABLE memory_tombstones (
  claim_id TEXT PRIMARY KEY,
  source_event TEXT,
  text_sha256 TEXT NOT NULL,
  reason TEXT NOT NULL,
  requested_by TEXT NOT NULL,
  hard INTEGER NOT NULL,
  created_at TEXT NOT NULL
);

CREATE TABLE memory_files (
  generation INTEGER NOT NULL,
  path TEXT NOT NULL,
  sha256 TEXT NOT NULL,
  owner_edited INTEGER NOT NULL,
  parse_ok INTEGER NOT NULL,
  PRIMARY KEY (generation, path)
);

CREATE TABLE dreaming_runs (
  run_id TEXT PRIMARY KEY,
  started_at TEXT NOT NULL,
  finished_at TEXT,
  watermark_before INTEGER NOT NULL,
  watermark_after INTEGER,
  generation_before INTEGER NOT NULL,
  generation_after INTEGER,
  git_commit TEXT,
  status TEXT NOT NULL,
  report_json TEXT
);

CREATE TABLE blobs (
  sha256 TEXT PRIMARY KEY,
  path TEXT NOT NULL,
  bytes INTEGER NOT NULL,
  media_type TEXT NOT NULL,
  compressed INTEGER NOT NULL,
  created_at TEXT NOT NULL
);

CREATE TABLE inbox (
  request_id TEXT PRIMARY KEY,
  idempotency_key TEXT NOT NULL UNIQUE,
  from_agent TEXT NOT NULL,
  from_generation INTEGER NOT NULL,
  priority TEXT NOT NULL,
  hop INTEGER NOT NULL,
  payload_json TEXT NOT NULL,
  state TEXT NOT NULL,
  created_at TEXT NOT NULL
);

CREATE INDEX inbox_state ON inbox(state, created_at);

CREATE TABLE idempotency_keys (
  key TEXT PRIMARY KEY,
  request_id TEXT NOT NULL,
  rpc TEXT NOT NULL,
  response_json TEXT NOT NULL,
  created_at TEXT NOT NULL
);

CREATE TABLE citation_queue (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  citation_id TEXT NOT NULL UNIQUE,
  priority TEXT NOT NULL,
  state TEXT NOT NULL,
  created_at TEXT NOT NULL
);
```

`forks.recent_window_tokens`에는 fork를 열 때 실제 적용한 설정값을 기록한다. 이후 설정이 바뀌어도 그 fork의 초기 창 크기를 감사할 수 있다. fork와 `inherit_recent` task는 enqueue 또는 open 때의 pair-complete `snapshot_cursor`, `compact_boundary_seq`, `summary_path`, `memory_generation`을 고정한다. `sessions.compact_boundary_seq`는 성공한 compaction이 접은 마지막 원자 응답 그룹의 끝 seq다. 같은 트랜잭션에서 `summary_meta.compact_boundary_seq`도 갱신한다. 재구성은 `sessions.compact_boundary_seq`만 읽는다. `dreaming_watermark`는 에이전트당 한 행이다. timeout 뒤 늦은 `DeliverResult`는 `peer_results.late=1`로 저장하고 Main 인용 unique key를 다시 쓰지 않는다. 닫힌 `tool_result_ref`는 `(session_id, call_id)` unique다.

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
  pid_starttime TEXT,
  generation INTEGER NOT NULL,
  listen_addr TEXT,
  state TEXT NOT NULL,
  heartbeat_at TEXT,
  version TEXT
);
```

Supervisor DB에는 대화, 메모리, 태스크 본문, 룸 메시지 본문을 두지 않는다.

#### Room log DB

```sql
CREATE TABLE room_meta (
  room_id TEXT PRIMARY KEY,
  host_node_id TEXT NOT NULL,
  state TEXT NOT NULL,
  created_at TEXT NOT NULL
);

CREATE TABLE room_members (
  room_id TEXT NOT NULL,
  agent_id TEXT NOT NULL,
  PRIMARY KEY (room_id, agent_id)
);

CREATE TABLE room_messages (
  seq INTEGER PRIMARY KEY AUTOINCREMENT,
  message_id TEXT NOT NULL UNIQUE,
  room_id TEXT NOT NULL,
  from_agent TEXT NOT NULL,
  body TEXT NOT NULL,
  mention_json TEXT NOT NULL,
  created_at TEXT NOT NULL
);
```

룸 로그에는 메시지와 인용 가능 결과만 넣는다. Main 본문과 LTM은 넣지 않는다.

### 8.6 파일시스템 레이아웃

한 전용 격리된 환경에는 에이전트 하나만 둔다. 그 환경은 자기 `$GORU_HOME`만 가지며, 에이전트 홈은 `$GORU_HOME/agents/<agent_id>/`다. 한 `$GORU_HOME`에 다른 `agent_id` 홈을 두지 않는다. Supervisor와 룸 로그는 에이전트 환경 안에 그리지 않는다.

```text
# Supervisor host. 에이전트 전용 격리된 환경이 아니다.
$GORU_SUPERVISOR_HOME/
  supervisor.yaml
  registry.sqlite
  logs/
  rooms/                            # v1 전달 로그. 공유 메모리 아님
    <room_id>/
      room.sqlite
      room.yaml

# One dedicated isolated environment per agent.
# This environment has its own $GORU_HOME and only this agent's home.
$GORU_HOME/agents/<agent_id>/       # Git 저장소 루트. 이 환경의 유일한 에이전트 홈
  .git/
  .gitignore
  agent.yaml                        # 추적. 비밀 원문 없음
  identity/                         # 추적
    ROLE.md
    SOUL.md
  mcp/                              # 추적. secret_ref만
    servers.yaml
  skills/                           # 추적
    <skill_id>/
      SKILL.md
  memory/                           # 추적. proposals/는 제외
    CURRENT
    gen.<n>/
      SCHEMA.md
      INDEX.md
      LOG.md
      profile.md
      categories/
      entities/
      workstreams/
      concepts/                     # v1
      syntheses/                    # v1
      archive/
      tombstones/
    proposals/                      # gitignore
  summary/                          # gitignore
    main.md
    history/
  state/                            # gitignore
    agent.sqlite
    agent.sqlite-wal
    agent.sqlite-shm
  blobs/                            # gitignore
  worktrees/                        # gitignore
  repos/                            # gitignore
  browser/                          # gitignore
    profile/
  vault/                            # gitignore
  logs/                             # gitignore
  run/                              # gitignore
    agent.lock
    agent.pid
    agent.sock
    workers/
```

레이아웃 규칙:

- 각 전용 격리된 환경은 자기 `$GORU_HOME`만 가진다. 그 루트에 다른 에이전트 홈, `supervisor/`, `rooms/`를 두지 않는다.
- `$GORU_HOME/agents/<agent_id>/`가 그 에이전트의 Git 작업 디렉터리이자 지식·세션 상태의 루트다.
- 이 홈은 그 에이전트의 전용 격리된 환경 안에만 있다. 그 환경에는 이 에이전트 홈만 있다. 다른 에이전트 환경에 같은 홈을 마운트하지 않는다.
- `supervisor/`와 `rooms/`를 에이전트 환경 안에 두지 않는다.
- 공유 `memory/` 디렉터리를 `$GORU_HOME` 루트에 두지 않는다.
- `$GORU_SUPERVISOR_HOME/rooms/`는 전달 로그다. 장기 메모리가 아니다.
- 선언적 백업은 그 에이전트 Git 저장소의 `git push`다. SQLite 세션 기록 백업과 룸 로그 백업은 별도다.
- `.gitignore`는 §6.12를 따른다.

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
  rpc CancelTurn(CancelTurnRequest) returns (CancelTurnResponse);
  rpc MemoryViewSearch(MemoryQuery) returns (MemoryHits);
  rpc MemoryViewRead(MemoryReadRequest) returns (Claim);
}

service PeerSession {
  rpc Ask(PeerRequest) returns (PeerAck);
  rpc Cancel(PeerCancelRequest) returns (PeerCancelResponse);
  rpc DeliverResult(PeerResult) returns (PeerResultAck);
  rpc GetResult(PeerResultQuery) returns (PeerResult);
}
```

`PeerRequest` 필드: `request_id`, `idempotency_key`, `from_agent`, `to_agent`, `generation`, `from_generation`, `message`, `draft_message`, `priority`, `replying_to`, `expect`, `hop`, `deadline`.

`PeerResult` 필드: `request_id`, `idempotency_key`, `from_agent`, `to_agent`, `from_generation`, `to_generation`, `fork_id`, `status`, `citation`.

`PeerSession.Ask`는 수신 즉시 inbox 기록 후 ack를 반환한다. Fork 완료를 RPC 안에서 기다리지 않는다. 결과는 `DeliverResult`로 돌아온다. 이 비동기 계약이 Main Session 응답성을 유지한다. `PeerSession.Cancel`을 받은 수신 측은 §4.2의 `PeerCancel` 순서로 fork context를 취소하고, 열린 pair를 닫고, 실패 인용을 한 번 남기고, 슬롯을 반환한다. 늦은 `DeliverResult`는 timeout/`late_result` 규칙을 따른다.

`AgentControl.MemoryViewSearch`와 `MemoryViewRead`는 부모 에이전트 Unix socket에서 worker에게만 제공한다. 다른 에이전트는 이 RPC로 메모리를 읽지 않는다.

### 8.8 관측

- 모든 로그에 `agent_id`, `generation`, `session_id`, `turn_id`, `fork_id`, `task_id`를 가능한 범위에서 붙인다.
- 메트릭: 턴 지연, compaction 횟수, fork 수, 태스크 상태 전이, Dreaming 성공/보류, 재시작 횟수, 토큰 사용량, inbox 길이, SQLITE_BUSY 횟수.
- 기본 로그 레벨에서 프롬프트 전문과 도구 원문을 남기지 않는다.
- 소유자 진단 모드에서만 저널 조회 CLI로 원문을 본다.

---

## 9. 단계별 구현 로드맵

로드맵은 목표 G1–G6을 검증 가능한 단위로 나눈다. 각 단계의 완료는 데모가 아니라 아래 인수 기준으로 판정한다.

### 9.1 MVP

범위: 에이전트마다 전용 격리된 환경, Supervisor 1개, 에이전트 프로세스 2개 이상, 로컬 CLI.

구현 항목:

- 단일 바이너리 `goru`와 subcommand
- Supervisor의 start/stop/health/restart/graceful shutdown
- 에이전트 보유 `run/agent.lock` flock과, 생명주기 채널을 통한 Supervisor의 lock/pid 확인
- `unhealthy` 재시작 시 기존 프로세스 종료 후 generation 증가
- 에이전트별 홈 디렉터리와 SQLite WAL, 단일 writer
- Main Session, 저널, `internal/session` 공유 drain/step 루프, `xai_responses` 제공자 어댑터 1개. 기본 base URL `https://api.grok.com/v1`. `POST /v1/responses`, `store: false`, encrypted reasoning 저널 보존. `input` 재구성의 assistant 측 원본은 `provider_output_item`만. Main live tail, fork snapshot, `inherit_recent`는 같은 wire assembler를 쓴다
- `session.recent_window_tokens` 설정. 기본값 8000. 플래그·환경 변수·YAML. `0`은 시작 거부
- 시작 시 예산·hard limit·`model_context_tokens` 교차 검증. 공개 모델 한도를 알면 그 한도 초과 설정도 시작 거부
- PreTurn/MidTurn hard-limit 검사, overflow 1회 로컬 compaction, summary memory. MidTurn은 현재 drain item을 접지 않는다
- HTTP 400 `[input_too_large]` 또는 `context_length_exceeded`만 overflow. `POST /v1/responses/compact`는 overflow 복구에 쓰지 않는다
- `response.completed`만 성공. `incomplete`/`failed`/스트림 `error`/조기 EOF/decrypt 400은 pair를 닫은 뒤 턴 실패. decrypt 매처는 `Could not decode the compaction blob`와 `Could not decrypt the provided encrypted_content`. 출력 시작은 첫 `response.output_item.added` 또는 output/reasoning delta. 그 전 429는 `retry-after` 우선 재시도
- 캐시 prefix 조립, `tools` 필드, `parallel_tool_calls: false`, 고정 `prompt_cache_key`, skill `name`/`description`과 `Skill{name}` 도구
- 원자 응답 그룹을 보존하는 live tail과 recent window 조립. Main live tail은 현재 `compact_boundary_seq` 이후 pair-complete 이벤트 전부. 성공한 compaction은 나머지를 `session.recent_window_tokens`로 만들고, 이후 새 턴은 다음 compaction 전까지 다시 쌓인다. Fork snapshot과 `inherit_recent`는 항상 그 창. drain 종료 뒤에도 encrypted reasoning을 재전송한다. `tool_call`과 `assistant_message` 행을 `input`에 다시 투영하지 않는다. `sessions.compact_boundary_seq`를 유지한다. 원자 그룹 키는 `(session_id, turn_id, step_id, response_id)`
- `session.max_steps_per_turn`, Main 턴 시간 예산, `CancelTurn`
- 도구 출력의 token/line/byte 상한, head/tail 오프로드, `BlobRead`
- MVP 내장 도구 `Read`, `Write`, `Edit`, `Bash`, `Glob`, `Grep`
- MCP 클라이언트. `github.com/modelcontextprotocol/go-sdk`, `mcp/servers.yaml` 고정 스키마, `Connect`, `Tools()` 전체 페이지, `ToolListChangedHandler` dirty flag, `<server>__<tool>`, 다음 step snapshot. `IsError`와 transport error는 error `tool_result`. `CallToolResult`는 §7.1 규칙으로 `function_call_output.output` 문자열이 된다. stdio `Setpgid`, `Connect` 직후 `pgid` 저장, `Close()` 뒤 `-pgid` 종료. `StopAll` 뒤 재연결
- `Bash` 기본 timeout, 에이전트 홈 기본 `cwd`, `Setpgid`, 취소 시 process group 종료
- `Task` 도구, 상태 기계, `failed` 종단, version 잠금, `task.max_concurrent`(`in_progress`만 슬롯 점유), FIFO dispatch, `inherit_recent` enqueue snapshot, `CancelTask`, `StopAll`. 취소 시 열린 `call_id`를 멱등하게 닫는다. `StopAll`은 진행 중 Main 턴도 `CancelTurn` 순서로 끊는다. 소유자 `failed` retry는 새 `queued` 행
- `MemoryCommit`과 `MemoryCommitPlan`. 승인 게이트 없음. LTM 변이는 프로세스 전역 mutex
- 서브에이전트 goroutine의 장기 메모리·요약 메모리 읽기
- 코딩 worktree 워커. 메모리 파일 직접 open 금지, 필요 시 `MemoryView` RPC
- 에이전트 crash 후 고아 worker 회수. 중단 작업은 `for_review`/`interrupted`로 두고 소유자 트리거를 기다림
- 에이전트 작업 디렉터리 Git, `.gitignore`, Dreaming 커밋
- 전용 격리된 환경 전제와 도구 무제한 허용. 도구 ACL·승인 게이트 없음
- 1:1 `AskAgent`, 송신·수신 양측 Main Session fork, 비동기 Ask/ack/`DeliverResult`, 인용문 반환
- MVP hop, peer deadline, 동시 fork, wake burst 가드
- 멱등 키와 generation fencing
- 프로세스별 Markdown 메모리, generation swap, FTS 검색, `SCHEMA.md`/`INDEX.md`/`LOG.md`, 구조 lint
- `MemoryCommit`, 소유자 편집, forget, rollback, Dreaming은 같은 generation swap + Git commit. Fork/Subagent는 `MemoryPropose`만
- Dreaming 수동 실행과 기본 스케줄, claim 출처 검증, watermark 보수성, MVP `entities/`·`workstreams/` 컴파일. 페이지 실패는 claim 적용과 분리
- forget과 tombstone의 검색·저널 조립 적용
- vault 참조와 로그 redaction
- 공유 메모리 경로가 존재하지 않음을 시작 시 검사
- 에이전트 홈이 그 에이전트의 전용 격리된 환경 안에만 있는지 시작 시 검사
- 디스크 압박 시 새 턴·Task·fork 거부. 저널 자동 삭제 없음

MVP 인수 기준:

| 목표 | 인수 기준 |
| --- | --- |
| G1 | 에이전트 프로세스 하나를 죽여도 다른 에이전트 Main Session이 계속 응답한다. Supervisor가 죽은 프로세스를 재시작한다. 재시작 후 저널에서 Main Session 기록은 재구성되지만, 중단된 턴·도구·태스크·서브에이전트는 자동 재개되지 않고 `recovery_wait`에 남는다. 재구성은 `sessions.compact_boundary_seq`와 `dreaming_watermark`를 읽는다. 일반 소유자 대화는 Main을 다시 열고 새 도구·`Task`/`AskAgent` enqueue·새 `MemoryCommit`을 허용한다. 새 `AskAgent`는 송신 Fork를 열고 peer에 보낼 수 있다. 명시적 recovery 해제 전에는 queued dispatch, inbox fork open, 중단 작업 resume, 스케줄 Dreaming, 보존된 wake citation의 새 Main 턴 시작을 하지 않는다. Supervisor를 죽여도 살아 있는 에이전트의 lock 때문에 같은 `agent_id`가 중복 기동되지 않는다. `unhealthy` 재시작은 기존 PID 종료 후에만 일어난다. `SIGTERM` drain이 저널에 기록된다. crash 후 고아 worker가 종료되고 worktree는 보존된다. |
| G2 | Main Session이 `Task`를 호출한 직후 새 소유자 메시지에 답할 수 있다. `task.max_concurrent` 슬롯은 `in_progress`만 점유한다. 슬롯을 넘는 태스크는 `queued`에 남고, 슬롯이 나면 `enqueue_seq` 순서의 FIFO로만 시작한다. `inherit_recent`는 enqueue 때 pair-complete cursor, `compact_boundary_seq`, summary, memory generation을 고정한다. 서브에이전트가 부모 에이전트의 summary와 장기 메모리를 검색해 작업에 사용한다. worker는 메모리 파일을 직접 열지 못하고, 필요 시 부모 `MemoryView` RPC로만 읽는다. 다른 에이전트의 전용 격리된 환경에 있는 메모리는 보이지 않는다. 실행 중 `CancelTask`는 SQLite를 먼저 `canceled`로 고정하고, context를 취소하고, process group을 종료한 뒤, 관찰된 결과로 열린 `call_id`를 닫고, `turn_interrupted`와 취소 인용문을 남긴다. `StopAll`은 진행 중 Main 턴을 `CancelTurn` 순서로 끊고 Main Session을 유휴로 남긴다. 태스크가 실패하면 자동 재시도 없이 실패 인용만 Main에 도착한다. 소유자 retry는 새 `queued` 행을 만든다. |
| G3 | Dreaming이 대화에서 claim을 만들어 해당 에이전트 Markdown generation에만 기록하고, 같은 generation의 `INDEX.md`와 `LOG.md`도 함께 바꾼 뒤 Git에 커밋한다. 깨진 링크 또는 INDEX에 없는 페이지가 있으면 그 generation을 활성화하지 않고 실패 run을 남긴다. 다음 스케줄 또는 소유자 시작 Dreaming이 같은 watermark를 다시 볼 수 있으나, crash가 추출을 자동 재실행하지는 않는다. 페이지 컴파일 실패는 그 페이지만 proposal로 남기고 claim 적용을 막지 않는다. `MemoryCommit`과 소유자 편집도 generation swap을 쓴다. 소유자 편집은 dirty 파일을 `gen.<n+1>`로 복사하고 `gen.<n>`을 Git에서 복원한 뒤 `CURRENT`를 바꾸고 `owner-edit` 커밋을 만든다. 모든 LTM 변이는 한 mutex를 공유한다. generation swap 중 crash가 나도 일부 파일만 바뀐 세트가 보이지 않는다. 재시작 watermark는 `dreaming_watermark` 행에서 읽는다. 다른 에이전트 환경과 `$GORU_HOME` 루트에 메모리 파일이 생기지 않는다. 소유자 편집 후 snapshot이 바뀌면 Dreaming이 덮어쓰지 않는다. SQLite, vault, worktree는 Git에 들어가지 않는다. 서브에이전트와 fork의 기억 읽기는 INDEX와 선택된 페이지만 열고, 페이지가 claim과 다르면 claim을 따른다. |
| G4 | `--recent-window-tokens 4000`으로 띄운 fork의 초기 창이 4000으로 기록된다. 설정을 생략하면 8000이 적용된다. `--recent-window-tokens 0`은 시작을 거부한다. Main live tail은 현재 `compact_boundary_seq` 이후 pair-complete 이벤트 전부다. 성공한 compaction은 나머지 live tail을 `session.recent_window_tokens`로 만들고, 이후 새 턴은 다음 compaction 전까지 다시 쌓인다. Fork snapshot과 `inherit_recent`는 항상 그 창으로 자른다. idle/hard 추정은 실제 조립 컨텍스트를 쓴다. drain 중 항목 7은 이번 drain 이전 history, 항목 8은 아직 항목 7에 없는 이번 입력, 항목 9는 이번 drain 출력이다. recent window, fork snapshot, `inherit_recent`는 `owner_message`/인용문과 수정 없는 `provider_output_item` 원자 그룹을 넣고 `assistant_message`를 넣지 않는다. 원자 그룹은 `(session_id, turn_id, step_id, response_id)`로 묶는다. 도구 쌍 또는 원자 그룹이 잘린 컨텍스트는 제공자에 보내지 않는다. 다음 `input`의 assistant 측 item은 `provider_output_item`만 쓰고 `function_call`과 `function_call_output`을 한 `call_id`에 두 번 넣지 않는다. drain이 끝난 다음 턴에도 encrypted reasoning이 남는다. MidTurn compaction 뒤에도 현재 drain의 encrypted reasoning과 닫힌 tool pair가 다음 step에 남는다. HTTP 400 `[input_too_large]`는 로컬 compaction 1회 뒤 같은 step을 다시 만든다. 도구 호출이 있으면 drain이 다음 step을 돌고, 도구 실패는 턴을 닫지 않는다. `incomplete`/`failed`/EOF/decrypt 400은 pair를 닫은 뒤 턴을 실패로 닫는다. |
| G5 | 에이전트 A가 B에게 질문하면 A와 B 프로세스에 각각 fork가 생기고, 송신 Fork가 최종 질문을 구성한다. 송신 Fork는 `composing → sent → waiting → citing → closed`로 닫히고, `waiting`은 모델 호출 없이 deadline만 기다린다. 수신 Fork는 `opened → answering → citing → closed`다. 수신 fork는 B Main의 진행 중 턴을 중단하지 않는다. 각 fork 입력에 그 에이전트의 Main recent window와 메모리가 포함된다. 이후 Fork step은 고정 Main snapshot과 그 Fork 세션의 drain 항목을 넣는다. Ask는 inbox ack만 반환하고, 완료 후 `DeliverResult`와 각 Main Session 인용문만 추가된다. timeout 뒤 늦은 `DeliverResult`는 저장만 하고 Main 인용을 두 번 넣지 않는다. `PeerCancel`은 수신 fork context 취소, pair 닫기, 실패 인용 한 번, 슬롯 반환으로 끝난다. fork 전문은 Main 컨텍스트에 들어가지 않는다. hop 상한의 왕복은 `hop_limit` 인용문으로 끝난다. 같은 idempotency key 재시도는 인용문을 두 번 넣지 않는다. fork 종료 시 열린 pair 닫기, context 취소, `fork_closed`, `closed_at`, 슬롯 반환이 한 절차로 끝난다. MVP `informational`은 `wake`로 올려 처리한다. |
| G6 | 위 G2·G3·G5 기준이 Orca Bots 공백 B·C·A에 대한 대응으로 각각 통과한다. |

### 9.2 v1

범위: 일상 운영에 필요한 협업, 브라우저, 백업, 복구.

구현 항목:

- 그룹 룸. 멤버별 fork, mention, 룸 로그, `stop`
- informational inbox와 wake 우선순위의 완성
- hop·burst·토큰 예산을 그룹 mention에 확장
- 브라우저 워커와 에이전트 전용 지속 프로필. MVP 내장 브라우저 도구는 없다
- MCP tool result 스트리밍, prompts, resources, MCP skills. MVP는 tools 요청-응답만 쓴다
- 에이전트 Git `push` 백업과 `clone` 복구. 복구 후 vault를 다시 넣고 새 SQLite로 기동
- stall 감지와 `for_review` 승격의 운영 다듬기. 일시정지 의미는 MVP 상태 기계에 이미 있다
- Dreaming tidy-up과 의미 lint. `concepts/`, `syntheses/`, `LOG.md` 회전, INDEX 소목록 분할
- 다중 노드 Supervisor 조회와 mTLS peer RPC
- 에이전트 Git sync. 다른 환경에서 이어 받을 때는 기존 프로세스를 중지한 뒤 pull하고, 재시작 후 소유자 트리거를 기다린다
- 소유자용 상태 HTTP 또는 CLI 대시보드
- 선택적 embedding 재순위화

v1 인수 기준:

- 세 에이전트 그룹에서 mention handoff가 각 멤버 fork로 처리되고, 각 Main Session에는 인용문만 남는다.
- 룸 로그는 `$GORU_SUPERVISOR_HOME/rooms/<room_id>/`에만 있고, 멤버 Main 본문과 LTM을 담지 않는다.
- `StopAll`이 태스크, 워커, fork, 진행 중 Main 턴을 모두 취소하고 Main Session은 유휴로 유지된다. MVP에서도 같은 취소를 검증한다.
- 의미 lint가 모순 또는 낡은 현재형 문장을 보고하고, `wiki_only` 지적을 자동 적용하지 않는다.
- 비싼 종합 proposal이 다음 Dreaming에서 `syntheses/` 페이지가 되고, 단순 조회는 페이지가 되지 않는다.
- 브라우저 프로필의 로그인 상태가 워커 재시작 뒤에도 유지되고, 다른 에이전트 프로필과 섞이지 않는다.
- 에이전트에 설정된 도구는 승인 게이트 없이 실행된다. 원문 비밀은 Git과 프롬프트에 없다.
- `git push` 한 번으로 선언적 identity, MCP 설정, skills, 장기 메모리가 백업되고, `git clone`과 vault 재공급 뒤 새 SQLite로 기동한다.
- 노드 하나를 내려도 다른 노드의 에이전트는 동작한다. 내려간 노드의 peer 요청은 inbox에 남고, 복구 후 소유자 트리거 전에는 Fork를 열지 않는다.
- forget 이후 같은 claim이 새 근거 없이 Dreaming에서 되살아나지 않는다.

### 9.3 Distributed scale

범위: 여러 호스트에서 에이전트 팀을 안정적으로 운영.

구현 항목:

- 에이전트 재배치 절차. 홈 디렉터리 단위 이동
- Supervisor 재시작과 에이전트 생존의 다중 노드 운영
- 선택적 NATS wake fan-out. 저널은 계속 프로세스 로컬
- 제공자 다중 어댑터. 재시작 뒤 기록 재구성만 하고 중단 작업은 소유자 트리거를 기다린다
- 전용 격리된 환경의 배포 수단 확장. 런타임 철학은 수단을 고정하지 않는다
- 보존 정책, 디스크 압박 대응의 운영 한도 조정, 메트릭
- 장애 주입 테스트: 프로세스 kill, 디스크 full, peer timeout, Dreaming 중 종료

Distributed scale 인수 기준:

- 한 에이전트 환경 장애 후 다른 에이전트는 영향을 받지 않는다. 복구 후 generation은 증가하고, 중단 작업은 소유자 트리거를 기다린다.
- 에이전트 재배치 후 메모리·저널·브라우저 프로필이 그 에이전트 홈과 함께 이동하고, 다른 에이전트 데이터는 이동하지 않는다.
- 24시간 soak에서 Main Session 응답, Dreaming watermark, 태스크 상태가 유실 없이 유지된다.
- 공유 메모리 저장소를 도입하지 않은 상태로 목표 G1–G6이 유지된다.

### 9.4 단계별 비범위

- MVP에서 그룹 룸 UI, 모바일 클라이언트, 다중 제공자 자동 전환, 브라우저 워커는 제외한다. 다만 fork·인용문·설정 가능한 recent window·1:1 hop 가드는 MVP에 포함한다. G5의 핵심이기 때문이다.
- v1에서 Kubernetes 오퍼레이터는 제외한다.
- Distributed scale에서도 공유 메모리 파일과 공유 세션 저장소는 도입하지 않는다.

---

## 10. 닫힌 결정과 남은 조정 질문

구현을 가르는 질문은 본문에서 닫았다. 남은 질문은 비용과 기본값 조정만 다룬다.

### 10.1 닫힌 결정

| ID | 결정 | 본문 |
| --- | --- | --- |
| Q7 | lock 소유자는 에이전트 프로세스다. Supervisor는 flock을 보유하지 않고, 생명주기 채널로 lock과 pid/starttime을 확인한다. 에이전트 홈 파일을 직접 열지 않는다. `agent_survive_supervisor_exit=true`여도 중복 기동은 이 확인으로 막는다 | §2.2, §2.4, §2.5 |
| Q10 | forget 이후 `JournalSearch`와 recent window 조립은 잊은 원문을 넣지 않는다. 소유자 진단 CLI만 저널 원문을 본다 | §3.4, §6.9, §7.1 |
| Q11 | 룸 로그는 호스트 노드의 `$GORU_SUPERVISOR_HOME/rooms/<room_id>/` 전달 기록이다. 에이전트 환경 안에 두지 않는다. 공유 메모리가 아니다. 멤버는 자기 저널에 수신 복사본을 남긴다 | §4.5, §8.6 |
| Q12 | `8000`은 모델 토큰 예산이다. tokenizer가 없으면 시작 시 로그를 남기고 UTF-8 바이트당 최소 1 token의 과소평가 금지 추정기를 쓴다. `encrypted_content`는 암호문 바이트를 토큰과 1:1로 세지 않고, 디코드 길이 `/ encrypted_content_bytes_per_token` 규칙을 쓴다. 한국어 바이트 추정은 overflow 상한 검사용이며, recent window를 자를 때 같은 추정기를 쓰면 설정 주석에 그 사실을 남긴다. 한도에서 10% 여유를 빼고, 추정 실패 시 호출하지 않는다 | §3.5 |
| Q13 | 소유자 편집은 파일 hash 변경과 소유자 쓰기 경로로 감지하고 `owner_edited`를 올린다. 파서 실패 파일은 검색에서 제외하고 Dreaming이 덮어쓰지 않는다 | §6.4 |
| Q14 | 서브에이전트는 에이전트 프로세스 goroutine이며 `MemoryView`를 직접 받는다. `goru worker`는 메모리 파일과 SQLite를 열지 않고, 필요 시 읽기 전용 `MemoryView` RPC만 쓴다 | §5.2, §5.4, §7.6 |
| Q15 | MVP 제공자는 `xai_responses` 어댑터다. 기본 base URL은 `https://api.grok.com/v1`이고, `POST /v1/responses`, `store: false`, encrypted reasoning 보존을 쓴다. `provider.model`은 필수다. tokenizer가 없으면 보수적 추정기를 쓴다 | §3.4 |
| Q5 | summary는 열린 작업과 보류 결정, LTM은 반복 사용할 안정 사실이다. 중복은 허용하고 조립 시 summary를 우선한다 | §3.9, §6.2 |
| P7 검증 | 키 없음만 `8000`. `0`과 범위 밖 값은 시작 실패. 교차 검증 실패도 시작 실패 | §1.3, §3.10, §8.2, §11.2 |
| Peer 계약 | Ask는 inbox ack. 결과는 `DeliverResult`. 인용문은 로컬 트랜잭션 | §4.2, §8.7 |
| 저장 분리 | 세션 기록은 SQLite, 장기 메모리는 Markdown, FTS는 파생 인덱스 | §6.0, §8.5 |
| Agent Git | 에이전트 작업 디렉터리가 Git 루트. MCP, skills, LTM, 비밀 아닌 config를 추적하고 SQLite·vault·worktree는 ignore | §6.12, §8.6 |
| 재시작 | 프로세스 재시작 후 중단 작업을 자동 재개하지 않고 소유자 트리거를 기다린다 | §2.4, §3.4, §5.3, §7.4 |
| 격리와 도구 | 이 AI 에이전트는 자기만의 전용 격리된 환경에서 실행되는 것을 전제한다. 그 환경 안에서는 도구를 무제한 허용하고, 도구 ACL·승인 계층·공유 호스트 `0700` 격리를 두지 않는다 | §1.3, §2.2, §2.7, §7.1, §7.6 |
| 벤치마크 | Markdown 원본, claim 출처, supersede, 야간 정리, 손실 가드, 시간 유효성만 채택. 공유 메모리와 외부 DB 원본은 채택하지 않음 | §6.13 |
| Task FIFO | `queued` 태스크는 `enqueue_seq` 도착 순서의 FIFO로만 dispatch한다. 우선순위 큐와 가중치 스케줄러는 두지 않는다 | §5.1, §5.3, §8.5 |
| 태스크 실패 | 실패·timeout·worker 사망·compaction 실패는 `failed` 종단이다. 자동 재시도 없이 Main에 실패 인용만 보낸다. `for_review`는 `needs_review` 성공, stall 일시정지, 재시작 `interrupted`에만 쓴다 | §1.5, §5.3, §5.8, §5.9, §9.1 |
| Drain/step | Main, Fork, Task는 같은 drain/step 루프를 쓴다. 도구 실패는 `tool_result`다 | §3.1, §3.2 |
| Responses API | xAI MVP 경로는 `POST /v1/responses`, `store: false`, encrypted reasoning 저널 보존과 수정 없는 재전송이다. `input` assistant 측 원본은 `provider_output_item`뿐이다 | §3.4, §3.6 |
| overflow 분류 | HTTP 400 + `[input_too_large]` 또는 `context_length_exceeded`만 overflow다. 로컬 저널 compaction 1회. `POST /v1/responses/compact`는 쓰지 않는다 | §3.4, §3.7 |
| 스트림 종단 | `response.completed`만 성공. `incomplete`/`failed`/스트림 `error`/조기 EOF/decrypt 400은 pair를 닫은 뒤 턴 실패. decrypt 매처는 compaction blob 문자열과 `Could not decrypt the provided encrypted_content`. 자동 재샘플링 없음 | §3.2, §3.4 |
| 429 재시도 | 출력 시작 전에만 최대 5회. 출력 시작은 첫 `response.output_item.added` 또는 output/reasoning delta. `retry-after` 우선, ramp limit은 `slow_down` | §1.5, §3.4 |
| 요청 계약 | 도구는 `tools`, system은 `input` 첫 구간. REST 필드 `parallel_tool_calls: false`. schema root는 object 또는 object `oneOf`/`anyOf`. 도구 1000개 상한은 내장 도구를 남기고 MCP를 이름순으로 자른다. `temperature` 0.7, `top_p` 0.95 | §3.4 |
| Wire assembler | Main live tail, fork snapshot, `inherit_recent`는 `owner_message`/인용문과 수정 없는 `provider_output_item` 원자 그룹을 재전송한다. `assistant_message`는 감사 전용. 절단은 그룹 경계. `compact_boundary_seq`를 유지한다 | §3.5, §3.6, §3.7 |
| Live tail 절단 | Main live tail은 현재 `compact_boundary_seq` 이후 pair-complete 이벤트 전부. 성공한 compaction은 나머지를 `session.recent_window_tokens`로 만들고, 이후 새 턴은 다음 compaction 전까지 다시 쌓인다. Fork snapshot과 `inherit_recent`는 항상 그 창. idle/hard 추정은 실제 조립 컨텍스트 | §1.3, §1.8, §3.5, §3.6, §3.7, §9.1 |
| Drain 항목 소속 | drain 중 항목 7은 이번 drain 이전 pair-complete history, 항목 8은 항목 7에 없는 이번 입력, 항목 9는 이번 drain 출력. `turn_completed` 뒤 항목 9는 항목 7이 된다 | §3.2, §3.5 |
| 원자 그룹 키 | `provider_output_item`과 짝 `tool_result_ref`에 `step_id`와 `response_id`를 남긴다. 그룹은 `(session_id, turn_id, step_id, response_id)` | §1.8, §3.3, §3.6, §8.5 |
| Fork/Task drain 입력 | 고정 Main snapshot과 그 세션의 drain 항목. mid-session compaction은 그 세션의 drain 이전 이벤트만 접고 snapshot을 유지한다 | §3.3, §3.5, §3.7, §4.2, §5.2 |
| inherit_recent snapshot | enqueue 때 fork와 같은 pair-complete cursor, `compact_boundary_seq`, summary, memory generation을 고정한다 | §5.2, §8.5 |
| pair 닫기 멱등 | 닫힌 `tool_result_ref`는 `(session_id, call_id)` unique. 첫 닫기가 이기고 두 번째는 no-op. assembler는 `call_id`마다 `function_call_output` 하나 | §3.2, §3.6, §5.7, §8.5 |
| StopAll Main 턴 | `StopAll`은 진행 중 Main 턴을 `CancelTurn` pair 닫기 순서로 끊고 Main Session을 유휴로 남긴다 | §3.2, §5.7, §9.1 |
| PeerCancel | 수신 측은 fork context 취소, pair 닫기, 실패 인용 한 번, §4.2 종료, 슬롯 반환. 늦은 `DeliverResult`는 timeout/`late_result` | §4.2, §5.7, §8.7 |
| Task 슬롯 | `in_progress`만 `task.max_concurrent` 슬롯을 점유한다. `queued`와 `for_review`는 점유하지 않는다. stall은 worker를 멈춘 뒤 슬롯을 반환한다 | §3.1, §5.3, §5.8 |
| owner-edit generation | dirty 파일을 `gen.<n+1>`로 복사하고 `gen.<n>`을 Git에서 복원한 뒤 `CURRENT` swap과 `owner-edit` 커밋 | §6.4, §6.12 |
| MCP 설정과 결과 | `mcp/servers.yaml`은 `name`, `transport: stdio\|http`, stdio `command`/`args`/`env`, HTTP `url`, 선택 `secret_ref`. 결과 문자열 규칙은 §7.1. `pgid`는 `Connect` 직후 저장 | §7.1, §8.2 |
| compact pointer | compaction 트랜잭션은 `sessions.compact_boundary_seq`와 `summary_meta.compact_boundary_seq`를 함께 갱신한다. 재구성은 `sessions.compact_boundary_seq`만 읽는다 | §2.4, §3.7, §8.5 |
| drain-safe compaction | 현재 drain의 reasoning/message/function_call과 닫힌 tool pair는 접지 않는다. `session.compact_model` 기본은 `provider.model` | §3.7 |
| 취소 pair 닫기 | `CancelTurn`, `CancelTask`, `StopAll`, fork 취소, 그리고 비성공 턴 종료는 열린 `call_id`를 error 또는 `outcome_unknown`으로 닫은 뒤 종단 이벤트를 남긴다. 닫기는 `(session_id, call_id)`에 대해 멱등이다. `CancelTurn`은 이미 반환된 `Task`/`AskAgent`를 취소하지 않는다. `StopAll`은 진행 중 Main 턴도 `CancelTurn` 순서로 끊는다. `CancelTask` 순서는 `canceled` → context 취소 → process group 종료 → 관찰 결과로 pair 닫기 → `turn_interrupted` → 취소 인용 | §3.2, §5.7, §9.1 |
| step·시간 상한 | `session.max_steps_per_turn`과 Main 턴 시간 예산 초과 시 pair를 닫고 턴을 `failed`로 기록한다 | §3.2 |
| MVP 도구 | `Read`, `Write`, `Edit`, `Bash`, `Glob`, `Grep`. 상대 경로 root와 `Glob`/`Grep` 기본 path는 에이전트 홈. 바이너리 `Read`는 핸들만. `Edit.replace_all` 기본 `false`. `Bash` 기본 timeout 120000ms, 기본 `cwd`는 에이전트 홈, `Setpgid`, 취소 시 process group 종료. 브라우저 도구는 v1. `Skill{name}`. `MemoryCommit`은 proposal ID 또는 claim patch로 `MemoryCommitPlan`을 만들고 승인 게이트가 없다 | §3.5, §7.1 |
| MCP 수명 | `Connect`, `Tools()` 전체 페이지, list_changed는 다음 snapshot dirty flag, stdio `Setpgid`, `Connect` 직후 `pgid` 저장, `IsError`는 error `tool_result`, `StopAll`은 `session.Close()` 뒤 저장한 `-pgid` 종료 후 다음 Main snapshot 전에 재연결 | §7.1 |
| 메모리 예산 | prefix는 `profile.md` + 잘린 `INDEX.md`를 `index_budget_tokens`로, suffix 검색만 `memory_tokens`로 자른다 | §3.5, §6.5 |
| 송신 Fork 상태 | `composing → sent → waiting → citing → closed`. `waiting`은 모델 호출 없음. 슬롯은 `closed` 때 반환 | §4.2 |
| 수신 Fork 상태 | `opened → answering → citing → closed` | §4.2 |
| 늦은 DeliverResult | timeout 인용과 `closed` 뒤의 결과는 저장하고 `GetResult`/소유자 inspect에 보여 준다. Main 인용을 두 번 넣지 않는다. 소유자 표시가 필요하면 `kind=late_result` | §4.2, §4.3 |
| informational MVP | MVP는 `AskAgent.priority=informational`을 거절하지 않고 `wake`로 올려 처리한다. 원래 priority는 저널에 남긴다 | §4.4 |
| LTM 쓰기 | `MemoryCommit`, 소유자 편집, forget, rollback, Dreaming은 프로세스 전역 mutex 아래 generation swap → Git commit → 인덱스 재구축. crash 맞춤은 모든 writer에 적용. Fork/Subagent는 `MemoryPropose`만 | §6.2, §6.10, §6.11, §6.12 |
| Durable pointer | `sessions.compact_boundary_seq`와 singleton `dreaming_watermark`. 재시작은 이 행을 읽고 추론하지 않는다. `summary_meta.compact_boundary_seq`는 같은 compaction 트랜잭션에서 맞추되 재구성 입력이 아니다 | §2.4, §3.7, §6.6, §8.5 |
| failed retry | 런타임은 `failed`를 자동 retry하지 않는다. 소유자 retry는 새 `queued` 행과 새 `enqueue_seq`를 만든다 | §5.3 |
| 페이지 실패 분리 | claim 원장·INDEX·LOG는 페이지와 분리 적용. 실패 페이지는 proposal. 구조 lint 실패 generation은 비활성, watermark 유지 | §6.6 |
| recovery_wait 해제 | 명시적 recovery 명령 또는 해제를 명시한 소유자 메시지만 해제한다. 해제 전 일반 Main 대화, 새 도구, `Task`/`AskAgent` enqueue, 새 `MemoryCommit`은 허용한다. 새 `AskAgent`는 송신 Fork를 열고 peer에 보낼 수 있다. dispatch, inbox fork open, 중단 resume, 스케줄 Dreaming, 보존된 wake citation의 새 Main 턴 시작은 막는다 | §2.4 |
| LLM Wiki 접목 | 저널은 raw source, claim 원장은 사실 권위, Dreaming이 INDEX/LOG와 MVP 페이지를 컴파일한다. 질의의 암묵 쓰기는 proposal만. Main `MemoryCommit`만 명시 예외 | §6.2–§6.10 |

### 10.2 남은 조정 질문

아래는 목표와 원칙을 바꾸지 않는 비용·기본값 조정이다.

1. **양측 Fork의 비용.** 현재 결정은 informational을 포함해 항상 양측 fork다. 운영 비용이 크면 기본 deadline과 동시 fork 상한을 조정한다. 송신 fork 생략 예외는 두지 않는다.
2. **Recent window와 룸 기록의 예산 충돌.** 현재 규칙은 모델 한도를 넘으면 룸 기록을 먼저 줄인다. v1 그룹 운영 뒤 `collab.room_history_tokens` 기본값을 조정할 수 있다.
3. **`inherit_recent` 기본값.** 현재 기본값은 `inherit_recent`다. 비용 측정 뒤 `task.default_context_mode` 기본값만 바꿀 수 있다. 모드 자체는 유지한다.
4. **Dreaming 모델 비용.** 매일 실행과 precheck를 유지한다. 비용이 한도를 넘으면 스케줄 주기만 조정한다.
5. **인용문 길이 800 tokens.** 코딩 검토와 QA 보고가 부족하면 `collab.citation_max_tokens`와 artifact 상한만 조정한다.
6. **SQLite only 전략의 한계.** 에이전트 수와 노드 수가 늘어도 디렉터리는 Supervisor 조회로 유지한다. Postgres를 디렉터리에만 도입할지는 다중 Supervisor HA가 필요해질 때 다시 본다.
7. **브라우저 로그인 헬퍼.** 비밀을 모델에 보여 주지 않고 상태 코드와 스크린샷 핸들로 진단한다. 상태 코드 목록은 v1에서 늘릴 수 있다.
8. **`memory.query_max_pages` 기본값 4.** 코딩 태스크가 부족하면 이 값만 올린다. 위키 전체를 여는 방식으로 바꾸지 않는다.
9. **`dreaming.max_pages_per_run` 기본값 12.** 실제 Dreaming 비용을 측정한 뒤 조정한다. 상한 초과는 초과 페이지만 이번 실행에서 미룬다. claim 적용 분리 규칙은 유지한다.
10. **INDEX 예산 1,500 tokens.** prefix `profile.md`+`INDEX.md`와 suffix `session.budget.memory_tokens` 4,000의 비율만 조정한다.
11. **의미 lint 주기.** v1에서 주 1회를 기본으로 두고, 비용이 크면 주기만 늘린다. 구조 lint를 의미 lint로 대체하지 않는다.
12. **`session.max_steps_per_turn` 기본 32와 `session.main_turn_timeout` 기본 30m.** 운영 측정 뒤 기본값만 조정한다.
13. **`memory.keep_generations` 기본 8.** 디스크 사용을 보고 보존 개수만 조정한다. 열린 `MemoryView` generation은 계속 보존한다.
14. **`session.prompt_cache_ttl`.** 제공자 캐시 수명을 측정한 뒤 값을 넣을 수 있다. 값이 없으면 idle compaction은 soft limit만 본다.
15. **`model_context_tokens` 기본 128000.** 안전한 예시 한도다. 소유자가 모델 공개 한도 안에서 올릴 수 있다.

---

## 11. 부록

### 11.1 원칙과 목표의 설계 반영 위치

| 원칙 또는 목표 | 반영 위치 |
| --- | --- |
| 목적: 구독 중단 후에도 멀티에이전트 워크플로우 유지 | §1.1, §3.4, §9 |
| 핵심 철학: 전용 격리된 환경과 도구 무제한 허용 | §1.3, §2.2, §2.7, §7.1, §7.6 |
| G1 / P1 프로세스 단위 생명주기 | §2, §8.1, §8.6, §9.1 |
| G2 / P2 / P3 Task 위임과 서브에이전트 메모리 접근 | §5, §6.10, §9.1 |
| Task FIFO 스케줄 | §5.3, §8.5, §9.1 |
| G3 / P4 / P6 Dreaming과 전용 격리된 환경의 메모리 | §6, §8.5, §8.6, §9.1 |
| 재시작 후 자동 재개 금지 | §2.4, §3.4, §5.3, §7.4, §9.1 |
| G4 / P7 compaction과 설정 가능한 recent window | §3.5–§3.10, §8.2, §9.1 |
| G5 / P5 양측 Main Session fork, recent window, 인용문 | §4, §8.7, §9.1 |
| G6 Orca Bots 공백 개선 | §1.6, §4.1, §5.2, §6.6 |
| Drain/step 하네스와 Responses API | §3.2, §3.4, §3.5, §7.1 |
| 태스크 실패 통지와 CancelTask/StopAll | §5.3, §5.7, §5.8, §5.9, §9.1 |
| LLM Wiki 접목과 claim 원장 권위 | §6.2–§6.10, §6.13 |
| Responses 재구성, overflow, drain-safe compaction, 취소 pair 닫기 | §3.2, §3.4, §3.6, §3.7 |
| 통합 wire assembler와 원자 응답 그룹 | §3.5, §3.6, §4.2, §5.2 |
| LTM generation swap 단일 쓰기 경로 | §6.2, §6.10, §6.11, §6.12 |

### 11.2 시작 시 불변조건 검사

에이전트 프로세스와 Supervisor는 시작 시 아래를 검사하고, 위반 시 시작을 거부한다.

- `$GORU_HOME/memory` 같은 공유 메모리 경로가 설정에 있으면 거부한다.
- 에이전트 홈이 다른 에이전트 홈 안에 있으면 거부한다.
- `session.recent_window_tokens` 키가 없으면 `8000`을 쓴다. 키가 있는데 `0`, 음수, `511`, `64001`이거나 정수가 아니면 거부한다. 조용히 보정하지 않는다.
- `recent_window_tokens + system + index_budget + memory + summary + turn`이 `compact_hard_limit_tokens`보다 크면 거부한다. `memory`는 suffix 검색 예산이다.
- `compact_hard_limit_tokens`가 `model_context_tokens`보다 크면 거부한다.
- `provider.model`의 공개 context 한도를 알고 있고 `model_context_tokens`가 그보다 크면 거부한다. 한도를 모르면 설정값을 그대로 쓴다.
- `session.max_steps_per_turn` 또는 `session.main_turn_timeout`이 없거나 `0` 이하면 거부한다.
- 같은 `agent_id`의 lock이 이미 살아 있거나, lock 파일의 pid/starttime이 살아 있는 프로세스를 가리키면 두 번째 프로세스를 거부한다.
- 에이전트 프로세스가 시작 직후 flock을 잡지 못하면 종료한다.
- 에이전트 홈이 그 에이전트의 전용 격리된 환경 밖에 있거나, 다른 에이전트 홈이 같은 환경에 마운트되어 있으면 거부한다.
- 에이전트 환경 안에 `supervisor/` 또는 `rooms/`가 있으면 거부한다.
- 에이전트 Git 저장소 루트가 그 환경 `$GORU_HOME`의 `agents/<agent_id>/`가 아니면 거부한다.
- 같은 `$GORU_HOME`에 다른 `agent_id` 홈이 있으면 거부한다.
- `provider.reasoning_effort`가 없으면 시작을 거부한다.
- `.gitignore`가 `state/`, `run/`, `vault/`, `worktrees/`, `logs/`를 빼먹으면 거부한다.
- 추적 파일에 원문 비밀 또는 OAuth token이 있으면 시작과 커밋을 거부한다.
- SQLite가 WAL로 열리지 않으면 거부한다.
- 시작 복구가 끝나면 중단 작업을 실행하지 않고 `recovery_wait`로 들어간다. 일반 소유자 대화만으로 `recovery_wait`를 해제하지 않는다.
- 빈 DB의 첫 시작만 `sessions.compact_boundary_seq=0`과 `dreaming_watermark.seq=0` 행을 만든다. 이후 재시작은 `sessions.compact_boundary_seq`와 `dreaming_watermark`만 읽고, `summary_meta`, 마지막 `compaction_completed`, `dreaming_runs`로 값을 추론하지 않는다.
- `tools.bash_default_timeout_ms`가 `0` 이하면 시작을 거부한다.
- `mcp/servers.yaml`에 알 수 없는 `transport` 또는 중복 `name`이 있으면 시작을 거부한다. stdio는 `command`, HTTP는 `url`이 없으면 시작을 거부한다.

### 11.3 예시 에이전트 설정

```yaml
agent:
  id: dev
  role: development
  node_id: node-a
  timezone: Asia/Seoul

provider:
  kind: xai_responses
  base_url: https://api.grok.com/v1
  model: REQUIRED_MODEL_ID
  api_key_ref: secret:xai_api_key
  request_timeout: 900s
  reasoning_effort: high
  temperature: 0.7
  top_p: 0.95

session:
  recent_window_tokens: 8000  # 모델 토큰 예산. tokenizer 부재 시 바이트 추정기가 창을 더 짧게 잡을 수 있다
  encrypted_content_bytes_per_token: 4  # encrypted_content 암호문 UTF-8 바이트를 토큰과 1:1로 세지 않는다
  encrypted_content_fallback_tokens: 256
  compact_idle_after: 15m
  compact_soft_limit_tokens: 32000
  compact_hard_limit_tokens: 64000
  model_context_tokens: 128000  # 안전한 예시. grok-4.7 공개 한도 500000이 아니다
  compact_model: ""
  prompt_cache_ttl: ""
  max_steps_per_turn: 32
  main_turn_timeout: 30m
  tool_output_inline_tokens: 1500
  tool_output_inline_lines: 200
  tool_output_inline_bytes: 16384
  follow_up_mode: steer
  citation_queue_max: 32
  budget:
    system_tokens: 4000
    memory_tokens: 4000  # suffix 검색 hit와 선택 페이지만
    summary_tokens: 3000
    turn_tokens: 4000

collab:
  max_hops: 6
  max_concurrent_forks: 3
  peer_budget_tokens: 32000
  peer_deadline: 10m
  ask_rpc_deadline: 5s
  citation_max_tokens: 800
  citation_max_bytes: 8192
  citation_max_artifacts: 8
  room_history_tokens: 4000
  wake_burst: 3
  inbox_max: 256
  outbound_queue_max: 64

task:
  default_context_mode: inherit_recent
  max_concurrent: 2
  coding_timeout: 60m
  stall_after: 5m
  cancel_grace: 2s
  worker_kill_grace: 5s

memory:
  search_mode: fts
  index_budget_tokens: 1500  # prefix profile.md + 잘린 INDEX.md
  query_max_pages: 4
  query_link_hops: 1
  keep_generations: 8

tools:
  bash_default_timeout_ms: 120000
  bash_kill_grace: 2s

dreaming:
  enabled: true
  schedule: "30 3 * * *"
  max_delete_ratio: 0.10
  max_pages_per_run: 12

store:
  busy_timeout_ms: 5000
  checkpoint_interval: 60s
  min_free_bytes: 1073741824
```

### 11.4 문서 변경 규칙

- 소유자 원칙 7개와 달성 목표 6개를 바꾸는 수정은 소유자 확인이 필요하다.
- 구현이 이 문서와 달라지면 문서를 먼저 고친다.
- 리뷰에서 기각된 대안은 §4.1처럼 이유와 함께 남긴다. 같은 논의를 반복하지 않기 위해서다.
- 구현 차단 질문은 §10.1처럼 본문 결정으로 닫는다. 비용과 기본값만 §10.2에 남긴다.
