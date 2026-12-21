# GORU

The open source AI agent runtime for the people living with agents

GORU는 Go로 작성하는 자기 호스팅 분산 멀티에이전트 플랫폼이다. 그록 봇(Grok Bot) 구독이 끝난 뒤에도 역할별 지속 에이전트 팀의 워크플로우를 소유자 Linux 서버에서 유지하는 것이 목적이다.

설계의 기준 문서는 [`docs/DESIGN.md`](docs/DESIGN.md)이다.

## 핵심 결정

- **이 AI 에이전트는 자기만의 전용 격리된 환경에서 실행되는 것을 전제한다.** 1 Go process = 1 agent. 한 환경에는 에이전트 하나만 둔다. 그 환경 안에서는 도구를 제한 없이 사용하고, 도구 ACL이나 승인 계층은 두지 않는다.
- **Main Session은 계속 대화하고, 무거운 작업은 `Task` 도구로 백그라운드 서브에이전트에 위임한다.** Main, Fork, Task는 같은 drain/step 루프를 쓴다. 도구 실패는 턴 실패가 아니라 tool result다. 서브에이전트는 같은 에이전트의 장기 메모리와 요약 메모리를 읽는다.
- **세션 기록은 SQLite, 장기 메모리는 Markdown이다.** SQLite 저널이 raw source이고, claim 원장이 사실의 권위다. Dreaming이 대화를 claim과 `INDEX.md`/`LOG.md`, 필요한 컴파일 페이지로 통합한다. 각 에이전트 작업 디렉터리는 MCP 설정, skills, 장기 메모리를 함께 담는 전용 Git 저장소다. 공유 메모리 파일은 없다.
- **에이전트 간 통신은 참여 에이전트의 Main Session fork로 수행한다.** 수신 fork는 상대 Main의 진행 중 턴을 중단하지 않는다. fork 컨텍스트는 compaction, 설정 가능한 recent window(기본 `8000` tokens), 장기 메모리 접근을 포함한다. 결과는 Main Session에 인용문으로 돌아온다.
- **프로세스 재시작 뒤에는 중단된 작업을 자동으로 이어가지 않는다.** `recovery_wait`는 명시적 recovery 해제로만 풀린다. 일반 대화는 Main을 다시 열고 새 도구와 `Task` enqueue를 허용한다. 새 `AskAgent`는 송신 Fork를 열고 peer에 보낼 수 있다. queued dispatch, inbox에 쌓인 요청의 Fork open, 중단 작업, 보존된 wake citation의 새 Main 턴은 시작하지 않는다. 대기 중인 백그라운드 태스크는 FIFO로만 시작한다. 태스크가 실패하면 자동 재시도 없이 Main에 실패만 알린다. `CancelTask`와 `StopAll`로 실행 중 작업을 취소할 수 있다. `StopAll`은 진행 중 Main 턴도 끊고 Main Session은 유휴로 남긴다. 취소는 열린 tool pair를 닫은 뒤 기록한다. 프로세스 간 통신은 gRPC다.
- **MVP 모델 경로는 xAI Responses API다.** `POST /v1/responses`, `store: false`, encrypted reasoning을 저널 `provider_output_item`에 보존한다. Main live tail은 현재 `compact_boundary_seq` 이후 pair-complete 이벤트 전부다. 성공한 compaction은 나머지 live tail을 설정 가능한 recent window(기본 `8000`)로 만들고, 이후 새 턴은 다음 compaction 전까지 다시 쌓인다. fork snapshot과 Task `inherit_recent`는 항상 그 창으로 자른다. Main live tail, fork snapshot, Task `inherit_recent`는 같은 wire assembler로 이전 턴의 `provider_output_item` 원자 응답 그룹을 수정 없이 다시 넣는다. `assistant_message`는 감사 행이다. skill은 목록만 컨텍스트에 두고 본문은 `Skill` 도구로 읽는다.

구현은 아직 시작하지 않았다. 아키텍처, 세션·메모리·협업 규칙, 패키지 레이아웃, 스키마, 로드맵은 설계 문서를 따른다.
