# LLM Wiki × GORU Dreaming 병합 연구

| 항목 | 값 |
| --- | --- |
| 문서 상태 | 독립 아키텍처 연구. `docs/DESIGN.md` 다음 정제 반복에 접기 위한 제안 |
| 대상 저장소 | `github.com/iwanhae/goru` |
| 기준 설계 | 이 브랜치의 Stage 1 `docs/DESIGN.md`와, 소유자가 고정한 저장·격리·Git 결정 |
| 문서 언어 | 한국어 기술 서술. 식별자·경로·설정 키는 영어 |
| 작성 역할 | Independent Architecture Researcher |
| 작성일 | 2026-12-21 |

이 문서는 Andrej Karpathy의 LLM Wiki 패턴과 관련 Markdown 위키형 에이전트 메모리를 검증하고, GORU의 Dreaming 기반 장기 메모리에 접는 구체 설계를 제안한다. 구현 코드는 포함하지 않는다. `docs/DESIGN.md`와 `README.md`는 이 연구에서 수정하지 않는다.

소유자 원칙이 이 연구의 상위 제약이다. LLM Wiki 관행과 충돌하면 소유자 원칙을 따른다.

---

## 목차

1. [연구 범위와 기준 문서](#1-연구-범위와-기준-문서)
2. [LLM Wiki 개념 정리](#2-llm-wiki-개념-정리)
3. [관련 Markdown 위키형 에이전트 메모리](#3-관련-markdown-위키형-에이전트-메모리)
4. [GORU 현재 메모리 모델과의 간극](#4-goru-현재-메모리-모델과의-간극)
5. [병합 아키텍처](#5-병합-아키텍처)
6. [채택할 것과 버릴 것](#6-채택할-것과-버릴-것)
7. [DESIGN.md 반영용 초안 블록](#7-designmd-반영용-초안-블록)
8. [다음 정제에서 확인할 조정 질문](#8-다음-정제에서-확인할-조정-질문)
9. [출처와 검증 메모](#9-출처와-검증-메모)

---

## 1. 연구 범위와 기준 문서

### 1.1 질문

GORU는 이미 다음을 고정했다.

- 1 Go process = 1 agent. 각 에이전트는 자기 **전용 격리된 환경**에서 실행되고, 그 환경 안에서는 도구를 제한 없이 쓴다.
- 세션 기록의 권위 저장소는 **SQLite**다. 장기 메모리의 유일한 권위 원본은 **Markdown(`.md`)** 이다.
- 각 에이전트 작업 디렉터리는 **하나의 Git 저장소**다. MCP 선언 설정, skill 정의, 장기 메모리 Markdown, 비밀이 아닌 config/persona를 함께 추적한다. `git push` 백업, `git clone` 재해 복구, 다중 장치 동기화에 쓴다. 에이전트 사이에 공유 메모리 파일과 공유 Git remote는 없다.
- Main Session은 계속 대화하고, 무거운 작업은 `Task` 서브에이전트에 넘긴다. 서브에이전트는 같은 에이전트의 장기 메모리와 요약 메모리를 읽는다.
- 에이전트 간 통신은 참여 에이전트의 Main Session fork + compaction + 설정 가능한 recent window(기본 `8000` tokens) + 장기 메모리 접근이다. 결과는 Main Session에 인용문으로 돌아온다.
- Dreaming 배치가 SQLite 저널의 대화를 장기 Markdown으로 통합하고, 그 에이전트 Git 저장소에 커밋한다.

이 연구의 질문은 하나다. Karpathy LLM Wiki의 **컴파일된 상호 링크 위키**를 GORU Dreaming에 접으면, 서브에이전트와 fork가 장기 지식을 더 싸게, 더 일관되게 읽을 수 있는가. 그리고 그 접목이 claim 출처, tombstone, 소유자 편집 우선, generation swap, Git 이력을 깨지 않는가.

### 1.2 기준 문서의 두 층

이 브랜치의 Stage 1 `docs/DESIGN.md`는 프로세스 격리 Markdown 메모리, claim 단위, Dreaming watermark, 손실 가드, forget을 이미 적었다. 파일 구조는 `memory/INDEX.md`와 `categories/*.md`다.

소유자가 이후 고정한 결정은 Stage 1 초안보다 앞선다. 병렬 정제 브랜치 `cursor/goru-design-refine-iter1-1633`의 `docs/DESIGN.md`가 그 결정을 본문에 반영했다. 이 연구는 그 결정을 전제로 한다.

- 세션 기록 = SQLite. 장기 메모리 = Markdown. SQLite FTS는 파생 인덱스다.
- 장기 메모리 본문은 `memory/gen.<n>/**/*.md`이고, `CURRENT`가 활성 generation을 가리킨다.
- Dreaming 적용은 generation swap 뒤 에이전트 작업 디렉터리 Git에 커밋한다.
- 소유자 편집은 Dreaming 전에 `owner-edit` 커밋으로 보존한다.
- SQLite, vault, blob, log, worktree, `summary/`, `memory/proposals/`는 Git에 넣지 않는다.
- 재시작 뒤 중단 작업을 자동 재개하지 않는다.

Stage 1 초안의 `memory/INDEX.md` 평면 레이아웃과, 정제 설계의 `memory/gen.<n>/` 레이아웃이 다르면, 이 연구는 **generation 레이아웃**을 따른다. 위키 페이지도 같은 generation 안에 둔다.

### 1.3 이 연구가 하지 않는 일

- `docs/DESIGN.md` 또는 `README.md` 수정
- 에이전트 간 공유 위키, 공유 벡터 DB, 팀 공용 `MEMORY.md` 제안
- Dreaming을 별도 공유 서비스로 분리하는 제안
- 대화 턴이 장기 메모리를 직접 고치는 경로를 기본으로 두는 제안

---

## 2. LLM Wiki 개념 정리

### 2.1 1차 출처

핵심 1차 출처는 Andrej Karpathy가 2026-04-04에 공개한 GitHub gist `llm-wiki.md`다.

- URL: https://gist.github.com/karpathy/442a6bf555914893e9891c11519de94f
- 성격: 코드가 없는 idea file. 에이전트에 붙여 넣어 도메인에 맞게 구체화하라고 명시한다.
- 저자가 적은 규모 한계: `index.md`만으로 탐색하는 방식은 **중간 규모**(대략 소스 100개, 페이지 수백 개)에서 잘 동작하며, 임베딩 RAG 인프라를 피할 수 있다.

gist는 구현을 고정하지 않는다. 디렉터리, 페이지 형식, 도구는 도메인에 맡긴다. 아래 정리는 gist 본문을 기준으로 하고, 이후 공개된 운영 보고는 실패 모드 절에서 분리한다.

### 2.2 핵심 아이디어

대부분의 문서 질의는 RAG다. 파일을 올리고, 질문 시점에 관련 조각을 찾고, 답을 만든다. 이 방식은 동작하지만 지식이 쌓이지 않는다. 다섯 문서를 종합해야 하는 질문마다 모델이 조각을 다시 찾고 다시 맞춘다.

LLM Wiki는 그 사이에 **지속되는 위키**를 둔다. 새 소스가 오면 모델은 나중에 검색하려고 색인만 하지 않는다. 소스를 읽고, 핵심을 뽑고, 기존 위키에 통합한다. 엔티티 페이지를 고치고, 주제 요약을 다시 쓰고, 새 데이터가 옛 주장과 어디서 충돌하는지 적고, 종합을 강화하거나 흔든다. 지식은 한 번 컴파일되고, 이후에는 현재 상태로 유지된다.

Karpathy의 문장:

> the wiki is a persistent, compounding artifact. The cross-references are already there. The contradictions have already been flagged. The synthesis already reflects everything you've read.

역할 분담도 분명하다. 사람은 소스를 고르고, 탐색하고, 질문을 고른다. LLM은 요약, 교차 참조, 분류, 장부를 맡는다. 사람이 위키를 직접 쓰는 일은 드물다. Karpathy는 이 배치를 “Obsidian is the IDE; the LLM is the programmer; the wiki is the codebase”라고 적었다.

이 패턴이 맞는 입력은 시간이 지나며 쌓이고, 질문마다 다시 종합해야 하는 자료다. 개인 기록, 장기 연구, 책 읽기, 회의·슬랙·프로젝트 문서가 여기에 해당한다. GORU의 역할 에이전트가 소유자 대화, 태스크 인용, peer 인용을 오래 쌓는 일과 구조가 같다.

### 2.3 3계층 모델

| 계층 | gist의 정의 | 쓰는 주체 | 규칙 |
| --- | --- | --- | --- |
| Raw sources | 사람이 고른 원본. 글, 논문, 이미지, 데이터 | 사람이 모은다 | 불변. LLM은 읽고 고치지 않는다. 이쪽이 진실의 원본이다 |
| The wiki | LLM이 만든 Markdown. 요약, 엔티티, 개념, 비교, 개요, 종합 | LLM이 전부 소유한다 | 소스가 오면 페이지를 만들고, 교차 참조를 유지하고, 일관성을 지킨다. 사람은 읽고, LLM이 쓴다 |
| The schema | `CLAUDE.md` 또는 `AGENTS.md` 같은 규약 문서 | 사람과 LLM이 함께 다듬는다 | 구조, 관례, ingest/query/lint 절차를 적는다. 이 파일이 모델을 일반 챗봇이 아니라 위키 관리자로 만든다 |

세 계층을 섞으면 패턴이 무너진다.

- 원본을 위키가 덮어쓰면, 잘못된 요약을 되돌릴 기준이 사라진다.
- 위키를 사람이 매번 손으로 유지하면, 사람이 위키를 버리는 원래 이유가 돌아온다.
- schema가 없으면 페이지 이름, 링크, 모순 처리 방식이 실행마다 달라진다.

### 2.4 세 연산

#### Ingest

새 소스를 raw 모음에 넣고 처리하라고 한다. gist의 예시 흐름은 다음과 같다.

1. 소스를 읽는다.
2. 핵심을 사람과 이야기한다. 자동 배치에서는 이 대화를 생략할 수 있다.
3. 위키에 요약 페이지를 쓴다.
4. index를 갱신한다.
5. 관련 엔티티·개념 페이지를 위키 전역에서 고친다.
6. log에 한 줄을 남긴다.

한 소스가 위키 페이지 10–15개를 건드리는 일은 정상이다. Karpathy는 소스를 하나씩 넣고 결과를 확인하는 편을 선호한다고 적었다. 감독을 줄인 일괄 ingest도 가능하며, 그 절차는 schema에 남긴다.

#### Query

위키에 질문한다. 모델은 관련 페이지를 찾고, 읽고, 인용과 함께 답을 종합한다. 답의 형식은 질문마다 다를 수 있다. 중요한 통찰은 이것이다.

> good answers can be filed back into the wiki as new pages.

비교, 분석, 새로 발견한 연결은 채팅 기록에서 사라지면 안 된다. 탐색의 결과도 ingest된 소스처럼 지식 베이스에 쌓인다.

#### Lint

주기적으로 위키 건강을 검사한다. gist가 적은 대상:

- 페이지 사이 모순
- 더 새로운 소스가 대체한 낡은 주장
- 들어오는 링크가 없는 고아 페이지
- 언급은 되었으나 자기 페이지가 없는 중요 개념
- 빠진 교차 참조
- 웹 검색으로 채울 수 있는 데이터 공백

lint의 산출은 고칠 목록이자, 다음에 조사할 질문 목록이다.

### 2.5 `index.md`와 `log.md`

두 파일은 역할이 다르다.

**`index.md`는 내용 목록이다.** 위키의 모든 페이지를 링크, 한 줄 요약, 선택적 날짜·소스 수와 함께 적는다. 엔티티, 개념, 소스처럼 종류별로 묶는다. ingest마다 갱신한다. 질의 때 모델은 index를 먼저 읽고, 필요한 페이지만 연다. 중간 규모에서는 이 방식이 임베딩 인프라 없이 동작한다.

**`log.md`는 시간 기록이다.** ingest, query, lint를 append-only로 남긴다. 각 항목이 `## [2026-04-02] ingest | Article Title`처럼 고정 접두로 시작하면 `grep "^## \[" log.md | tail -5`로 최근 작업을 읽을 수 있다. log는 위키가 어떻게 변했는지의 연표이고, 모델이 최근에 무엇을 했는지 파악하는 입력이다.

### 2.6 컴파일된 위키가 순진한 RAG보다 나은 이유

차이는 저장 형식이 아니라 **일이 일어나는 시점**이다.

| | 순진한 RAG | LLM Wiki |
| --- | --- | --- |
| 종합 시점 | 질문마다 | 소스가 들어올 때 한 번, 이후 유지 |
| 모델이 읽는 것 | 상위 조각 | index, 그다음 몇 페이지 |
| 교차 참조 | 질문 시점에 다시 발견 | ingest 때 이미 기록 |
| 모순 | 검색이 옛 조각과 새 조각을 함께 가져올 수 있음 | ingest와 lint가 표시하거나 대체 |
| 사실 변경 | 옛 값과 새 값이 둘 다 검색될 수 있음 | 옛 주장을 대체하고 이력을 남길 수 있음 |
| 지식 축적 | 없음 | 소스와 좋은 답이 쌓일수록 위키가 두꺼워짐 |
| 주 실패 | 맞는 조각을 못 찾음 | 틀린 페이지를 믿음 |

Karpathy가 적은 유지 비용의 이유도 여기에 있다. 지식 베이스를 죽이는 일은 읽기와 사고가 아니라 장부다. 교차 참조를 고치고, 요약을 현재로 유지하고, 모순을 적는 일을 사람은 가치보다 부담이 빨리 커져서 그만둔다. LLM은 그 장부를 지치지 않고, 한 번에 여러 파일을 고칠 수 있다.

이 이점은 조건부다. 소스가 컨텍스트에 다 들어가면 위키의 토큰 절약은 작다. 소스가 수백만이거나, 값이 시간마다 바뀌거나, 사용자마다 볼 수 있는 문서가 다르면 RAG 또는 원본 질의가 맞다. GORU의 에이전트 메모리는 에이전트 하나의 대화·결정·절차이므로, 수백만 문서 RAG의 영역이 아니다.

### 2.7 gist가 선택으로 둔 것

- 로컬 Markdown 검색. gist는 규모가 커지면 `qmd` 같은 하이브리드 검색을 예로 든다. 작은 위키는 index로 충분하다.
- Obsidian graph, Dataview, 이미지 로컬 저장. 보기 도구이지 런타임 필수가 아니다.
- Git. “The wiki is just a git repo of markdown files.” 이력, 분기, 협업을 공짜로 얻는다.

GORU는 이미 에이전트 작업 디렉터리를 Git으로 두기로 했다. LLM Wiki의 Git 권고는 GORU에 새 저장소 종류를 추가하지 않는다. 이미 있는 저장소 안의 파일 구조를 바꾸는 문제다.

### 2.8 강점

1. **쓰기 시점 종합.** 같은 질문을 여러 번 받아도 소스 더미를 다시 맞추지 않는다.
2. **사람이 읽는 원본.** Markdown과 Git diff로 소유자가 기억을 검사하고 고칠 수 있다. GORU의 “장기 메모리는 사람이 읽고 고칠 수 있어야 한다”와 같다.
3. **탐색 비용의 상한.** index 한 파일과 선택된 페이지만 열면, 전체 기억을 매 턴 넣지 않아도 된다.
4. **모순을 질문 전에 드러냄.** RAG는 모순을 질문이 올 때까지 숨긴다. 위키는 ingest와 lint에서 표시할 수 있다.
5. **운영 도구가 단순하다.** 파일, Git, grep, 선택적 FTS면 중간 규모가 된다.
6. **대화형 입력과 잘 맞는다.** 회의·대화는 한 건만 보면 신호가 약하고, 여러 건을 사람·결정·미결 항목 페이지로 컴파일할 때 가치가 난다. GORU 저널이 바로 그 입력이다.

### 2.9 실패 모드

아래는 gist 자체와, 2026년에 공개된 운영 보고에서 반복된 실패다. 수치는 해당 실험의 조건에 묶이며, GORU의 측정값이 아니다.

#### 드리프트

페이지의 변경 기록은 고쳤는데, 현재형 본문은 옛 상태를 그대로 두는 실패다. 읽는 쪽은 본문을 현재 사실로 믿는다. ingest가 “로그에 적었으니 반영했다”고 판단하면 이 실패가 난다. 완료 조건은 로그가 아니라, 현재 사실을 말하는 본문이 새 상태와 같아야 한다는 것이다.

#### 링크 부패와 고아 페이지

페이지 이름을 바꾸거나, 새 페이지를 index에 안 올리거나, 들어오는 링크 없이 파일을 만들면 탐색이 끊긴다. 이 실패는 문자열과 파일 목록으로 찾을 수 있다. 모델에게 매주 전체 위키를 읽혀 찾게 하면 토큰만 쓴다. 구조 검사는 코드가 하고, 모델은 모순·낡은 주장처럼 판단이 필요한 검사만 해야 한다.

#### 모순과 조용한 평균

두 페이지가 같은 대상에 대해 다른 사실을 말하고, 서로 링크하지 않는 실패다. 더 나쁜 형태는 종합 페이지가 충돌을 한쪽만 남기거나, 아무도 말하지 않은 중간값으로 뭉개는 것이다. lint가 모순을 찾는다고 해서, lint를 수행한 모델이 틀린 페이지를 고쳤다는 뜻은 아니다. 한 공개 실험에서는 최종 lint가 잘못된 사실을 표시했지만 페이지는 고치지 않았고, 그 전 연산은 틀린 위키 위에서 돌았다.

#### 환각 오염과 요약의 요약

모델이 소스에 없는 연결이나 사실을 위키에 쓰면, 그 문장은 더 이상 환각으로 표시되지 않는다. 다음 ingest와 다음 질의가 그 문장을 기존 지식으로 읽는다. 회의 도구의 AI 요약을 녹취처럼 넣는 경우, 위키는 요약의 요약이 된다. 출처 없는 페이지는 사람이 추적할 수 없다.

같은 계열 모델이 자기가 쓴 문장을 다시 검사하면, 내부적으로 일관된다는 이유로 통과시키기 쉽다. lint 결과를 소스와 대조했는지 표시하지 않으면, 소유자가 모든 지적을 같은 신뢰도로 읽게 된다.

#### 토큰 비대와 과잉 컴파일

한 소스가 페이지 10–15개를 건드리는 것은 gist가 정상으로 본 동작이다. 비용은 그 페이지를 읽고 다시 쓰는 데서 난다. 한 기술 블로그 실험(소스 20개, 조건당 1회)에서는 ingest 한 건이 대략 8만–17만 tokens였고, 20건 ingest 합계는 모델에 따라 226만–286만 tokens였다. 같은 실험의 lint 한 번은 대략 9만–20만 tokens였고, 네 번의 lint가 각각 최소 한 개의 틀린 지적을 냈다.

과잉 컴파일은 스치는 언급마다 페이지를 만드는 실패다. 위 실험에서 소스 20개 위키는 페이지 400개 안팎, 단어 약 9만–10만으로 불어났다. 단일 소스에서 나온 개념 페이지가 많았다. 페이지가 늘수록 index가 길어지고, lint가 비싸지고, 질의 때 잘못된 페이지를 고를 여지가 커진다.

작은 코퍼스에서는 위키가 토큰을 아끼지 못한다. 같은 실험에서 소스 6개일 때 위키 경유 답과 원문 직접 읽기의 비용이 비슷했다. 소스 20개에서야 전체 원문 읽기 대비 토큰이 줄었다. 위키의 첫 이득은 질의 절약이 아니라, ingest가 소스끼리 비교하며 불일치를 기록하는 데 있었다.

#### 동시 편집

사람과 모델, 또는 두 모델이 같은 페이지를 고치면 나중 쓰기가 앞 쓰기를 지운다. gist는 이 충돌을 다루지 않는다. 실무 구현은 읽은 버전을 편집에 실어 낡은 쓰기를 거절하거나, 한 배치를 한 커밋으로 묶는다. GORU는 이미 snapshot 비교, generation swap, 소유자 편집 우선을 갖고 있다. 위키를 접을 때 그 가드를 페이지에도 적용해야 한다.

#### index만으로 부족한 규모

페이지가 수백을 넘으면 index 자체가 예산을 먹는다. 그때 검색은 위키를 대체하지 않고, 위키 위의 도구가 된다. GORU MVP의 SQLite FTS와 scoped grep이 그 자리다. 임베딩은 필수가 아니다.

#### 질의 시점의 쓰기

좋은 답을 위키에 되돌리는 것은 gist의 핵심이다. 그러나 질의 세션이 위키를 직접 쓰면, 출처 검증과 손실 가드를 건너뛴다. 대화 중에 기억을 고치는 경로와, 배치가 기억을 컴파일하는 경로를 한 파일에 섞으면 소유자 편집과 Dreaming이 충돌한다.

### 2.10 LLM Wiki가 GORU에 그대로 들어오면 안 되는 지점

| gist의 기본 가정 | GORU에서 그대로 두면 생기는 문제 |
| --- | --- |
| 사람이 소스를 고르고, ingest 때 옆에 앉아 방향을 준다 | GORU 입력은 소유자 대화, 태스크 인용, peer 인용이다. 매일 사람이 ingest를 감독하지 않는다. Dreaming이 그 자리를 대신하되, 출처 검증이 감독을 대신해야 한다 |
| raw 폴더에 원본 파일을 둔다 | 세션 원본은 SQLite 저널이다. 저널을 `memory/raw/`로 복사하면 Git에 세션 기록이 들어가고, 저장 경계가 깨진다 |
| 위키 페이지가 지식의 본문이다 | GORU의 최소 단위는 출처가 있는 claim이다. 페이지만 남기면 forget, speaker 검증, `source_event` 검사가 문장 단위로 흐려진다 |
| 질의 세션이 답을 위키에 바로 쓴다 | 서브에이전트와 fork는 장기 메모리를 직접 덮어쓰지 않는다. 쓰기는 소유자 편집, Main의 제한된 커밋, Dreaming이다 |
| lint가 데이터 공백을 웹 검색으로 채운다 | Dreaming은 도구를 실행하지 않는다. 공백 제안은 소유자나 Main Session이 볼 목록으로만 남긴다 |
| 위키 하나를 여러 도구가 공유한다 | 에이전트마다 전용 격리된 환경과 전용 Git 저장소가 있다. 공유 위키는 P6과 충돌한다 |

결론은 단순하다. GORU는 LLM Wiki의 **컴파일, index, log, 교차 링크, lint**를 가져오고, **claim 원장, SQLite 원본, Dreaming 단일 쓰기, 에이전트별 Git**은 유지한다.

---

## 3. 관련 Markdown 위키형 에이전트 메모리

LLM Wiki만 보고 설계하면, 이미 제품에 들어간 더 작은 패턴을 놓친다. 아래는 GORU가 참고할 지점과 버릴 지점이다.

### 3.1 Claude Code auto memory

Claude Code는 프로젝트별 `memory/`에 `MEMORY.md` index와 주제 파일을 둔다. 세션 시작 때 `MEMORY.md`의 앞 200줄 또는 25KB만 올리고, 주제 파일은 필요할 때 읽는다. index가 한도를 넘으면 한 줄 항목을 유지하고 세부을 주제 파일로 옮기라고 한다.

GORU가 가져올 것:

- 항상 올리는 파일은 index여야 하고, 본문은 필요할 때 읽는다.
- index 한 줄은 페이지 또는 claim 묶음을 가리키고, 본문을 반복하지 않는다.
- index 크기 상한을 코드가 지킨다. 모델의 선의에 맡기지 않는다.

버릴 것:

- 200줄 preload를 유일한 회상 수단으로 쓰지 않는다. GORU는 이미 `MemoryView` 검색을 둔다.
- 대화 턴이 주제 파일을 직접 고치는 기본 경로를 두지 않는다.

### 3.2 Letta MemFS와 sleep-time dreaming

Letta의 MemFS는 에이전트 기억을 Git 저장소의 Markdown으로 둔다. 루트 `MEMORY.md`가 index이고, 하위 디렉터리는 자기 `MEMORY.md`를 가지며 필요할 때만 컨텍스트에 들어온다. 기억 편집은 커밋되기 전에는 로컬 변경이다. dreaming/sleep-time은 최근 대화를 백그라운드에서 정리하고, 주 에이전트를 막지 않는다. 일부 구현은 기억 서브에이전트가 Git worktree에서 고친 뒤 합친다.

GORU가 가져올 것:

- 짧은 상시 계층(profile, INDEX, summary)과 필요할 때 읽는 본문 계층의 분리.
- 기억 정리를 Main 턴 밖에서 수행.
- Git 커밋을 기억 변경의 경계로 사용.

버릴 것:

- 별도 sleep-time 에이전트 프로세스. GORU Dreaming은 같은 에이전트 프로세스 안의 스케줄 작업이다.
- 여러 에이전트가 한 memory 저장소를 공유하는 기능.
- archival/recall을 외부 DB 원본으로 두는 계층.

### 3.3 Orca Bots와 기존 GORU 벤치마크

Orca는 사람이 고치는 Markdown, 야간 tidy-up, 삭제 상한, forget을 보여 준다. 부족한 점은 claim 출처가 약하고, 구조화된 Dreaming 파이프라인이 핵심 런타임에 고정되어 있지 않다는 것이다. LLM Wiki를 접는 일은 이 공백을 메우는 방향이어야 한다. 페이지를 예쁘게 나누는 일이 목표가 아니다.

### 3.4 A-MEM

A-MEM(NeurIPS 2025)은 Zettelkasten식 노트다. 상호작용마다 키워드, 태그, 맥락 설명, 링크를 가진 노트를 만들고, 가까운 노트를 찾아 연결한 뒤, 기존 노트의 맥락을 갱신한다. 링크 후보를 임베딩으로 좁힌다.

GORU가 가져올 것: 새 기억이 들어올 때 기존 기억을 찾아 연결하고, 필요하면 기존 기록을 갱신한다는 절차.

버릴 것: 노트마다 임베딩을 원본 옆에 두는 구조, 상호작용마다 즉시 노트를 쓰는 경로. GORU의 즉시 원본은 저널이고, 장기 반영은 Dreaming이다.

### 3.5 Google Open Knowledge Format

OKF는 LLM Wiki 폴더를 이식 가능한 형식으로 정리한 명세다. Markdown + YAML frontmatter, 개념당 파일 하나, 예약 파일 `index.md`와 `log.md`. v0.2는 `sources`, `generated`, `verified`, `status`, `stale_after`를 더했다. OKF는 ingest/query/lint 절차를 정의하지 않는다. 형식이지 파이프라인이 아니다.

GORU가 가져올 것: 페이지 frontmatter의 최소 필드. `type`, 한 줄 설명, 출처, 갱신 시각, 상태.

버릴 것: OKF 준수를 MVP 요구로 두는 일. GORU 페이지는 GORU claim ID와 `source_event`를 가져야 하며, OKF 교환 형식이 목표가 아니다.

### 3.6 운영 구현에서 반복된 보강

공개 구현과 실험이 gist에 더한 규칙 중 GORU에 유효한 것만 적는다.

- 페이지 생성 문턱. 두 번 이상 나타나거나, 한 소스의 중심일 때만 페이지를 만든다. 스치는 이름은 페이지가 아니다.
- 페이지 분할. 대략 200줄을 넘으면 나눈다.
- 모순은 조용히 덮지 않는다. 날짜와 출처를 남기고, 판단이 필요하면 표시한다.
- 구조 lint는 스크립트, 의미 lint는 모델. 모델 lint의 각 지적은 소스를 확인했는지 표시한다.
- 질의 결과는 다시 만들기 비싼 종합만 페이지로 남긴다. 단순 조회는 남기지 않는다.
- 위키 페이지는 지도다. 숫자와 정확한 인용은 원본을 다시 읽게 한다. GORU에서 그 원본은 SQLite 저널의 `source_event`다.

---

## 4. GORU 현재 메모리 모델과의 간극

### 4.1 이미 있는 것

Stage 1과 이후 고정 결정을 합치면, GORU 장기 메모리는 이미 LLM Wiki의 일부 뼈대를 갖고 있다.

| GORU 현재 | LLM Wiki에서 대응하는 것 |
| --- | --- |
| SQLite 저널, append-only, 삭제하지 않음 | Raw sources. 다만 파일 더미가 아니라 이벤트 로그 |
| `memory/**/*.md`가 유일한 장기 원본 | The wiki |
| Dreaming이 대화를 claim으로 통합 | Ingest에 가까운 배치. 다만 페이지 통합이 아니라 claim 추출 |
| `INDEX.md` | `index.md`의 자리. 현재 설계는 카테고리 목록과 검색 힌트만 두고, 페이지 목록은 약하다 |
| tidy-up의 중복 병합, archive, 깨진 링크 | Lint의 일부. v1로 미뤄져 있고, 모순·고아·빠진 페이지 검사는 약하다 |
| claim의 `source_event`, speaker, supersede | gist에 없는 출처 규율. GORU가 위키보다 강한 지점 |
| tombstone과 forget | gist에 없는 삭제 규율 |
| generation swap과 Git commit | gist의 “wiki is a git repo”를 운영 규칙으로 고정한 형태 |
| `MemoryView`의 FTS와 grep | index가 커진 뒤의 검색 도구 |

### 4.2 비어 있는 것

1. **컴파일된 페이지가 없다.** 현재 본문은 카테고리 파일 안의 claim 목록이다. “이 저장소는 지금 어떤 상태인가”, “이 결정은 어떤 절차와 장애에 묶여 있는가”를 읽으려면 검색 히트를 질문 시점에 다시 이어야 한다. 이것이 RAG가 질문마다 하는 일과 같다.
2. **교차 링크가 없다.** claim은 `supersedes`로 시간 관계만 가진다. 결정, 시스템, 사람, 프로젝트 사이의 탐색 경로가 없다.
3. **`LOG.md`가 없다.** Dreaming 보고는 SQLite `dreaming_runs`와 Git 커밋 메시지에 남는다. 소유자와 모델이 Markdown만 열었을 때 최근 통합 이력을 읽는 파일이 없다. Git 이력은 있지만, 모델의 기본 읽기 경로가 아니다.
4. **schema 파일이 없다.** Dreaming과 소유자 편집이 따를 페이지 규약이 기억 디렉터리 안에 없다. 규약이 프롬프트에만 있으면 실행마다 흔들린다.
5. **질의 결과의 환류가 없다.** 서브에이전트와 fork의 종합은 인용문과 proposal로 끝난다. 다시 만들기 비싼 종합을 장기 페이지로 남기는 규칙이 없다.
6. **lint가 위키 건강 검사가 아니다.** 현재 tidy-up은 중복, archive, INDEX 재생성, 깨진 링크다. 페이지 모순, 고아 페이지, index 누락, 낡은 종합은 대상이 아니다.

### 4.3 간극을 메울 때의 불변조건

병합 설계는 아래를 깨지 않는다.

- 세션 원본은 SQLite다. 위키는 저널을 대체하지 않는다.
- 장기 원본은 Markdown이다. FTS, 링크 그래프, lint 보고는 파생물이다.
- claim은 사실의 최소 단위로 남는다. 페이지는 claim을 대체하지 않고, claim을 인용해 현재 상태를 서술한다.
- 서브에이전트와 fork는 위키를 읽고, proposal만 쓴다.
- Dreaming과 tidy-up은 도구를 실행하지 않는다.
- 소유자 편집이 이긴다.
- forget 이후 같은 주장은 새 근거 없이 페이지에 다시 나타나지 않는다.
- 한 에이전트의 위키는 그 에이전트 Git 저장소 안에만 있다.
- generation swap의 원자성을 유지한다. 페이지 일부만 새 내용인 상태를 독자에게 보이지 않는다.

---

## 5. 병합 아키텍처

### 5.1 한 줄 설계

**SQLite 저널이 Raw Source이고, 에이전트 Git 안의 `memory/gen.<n>/`가 컴파일된 LLM Wiki다.** Dreaming은 watermark 이후 저널을 ingest하여 claim 원장과 위키 페이지를 함께 고치고, `INDEX.md`와 `LOG.md`를 갱신한 뒤 generation을 바꾸고 Git에 커밋한다. Main, 서브에이전트, fork는 `INDEX.md`에서 출발해 필요한 페이지만 읽고, 정확한 사실은 claim과 `source_event`로 확인한다.

```mermaid
flowchart TB
  subgraph raw [Raw source. 불변]
    J[SQLite journal]
    B[blobs]
  end

  subgraph wiki [Compiled wiki. Git 추적]
    C[claims categories]
    P[entities concepts workstreams syntheses]
    I[INDEX.md]
    L[LOG.md]
    S[SCHEMA.md]
  end

  J -->|Dreaming ingest| C
  J -->|Dreaming ingest| P
  C --> P
  P --> I
  C --> I
  D[Dreaming lint] --> P
  D --> I
  D --> L
  I -->|Query| R[Main Fork Subagent]
  P --> R
  C --> R
  R -->|proposal only| Q[memory/proposals]
  Q -->|next Dreaming| P
```

### 5.2 3계층을 GORU 저장소에 대응

| LLM Wiki 계층 | GORU 대응 | 권위 | Git |
| --- | --- | --- | --- |
| Raw sources | 에이전트 `state/agent.sqlite` 저널과, 필요할 때만 읽는 blob | 세션 기록의 원본 | 추적하지 않음 |
| Wiki | `memory/CURRENT`와 `memory/gen.<n>/**/*.md` | 장기 메모리의 원본 | 추적함 |
| Schema | `memory/gen.<n>/SCHEMA.md`. 초기값은 런타임이 넣고, 소유자가 고칠 수 있다 | 위키 운영 규약. 사실 원본은 아님 | 추적함 |
| 파생 탐색 | SQLite FTS, 링크 표, lint 보고 | 원본 아님. Markdown에서 재구축 | 추적하지 않음 |
| 세션 연속성 | `summary/*.md` | 열린 작업과 보류 결정 | 추적하지 않음 |

저널을 `memory/raw/`에 복사하지 않는다. 복사본은 곧 두 번째 원본이 되고, forget과 보존 정책이 갈라진다. 위키 페이지는 `source_event`로 저널을 가리킨다. 정확한 문장이 필요하면 Dreaming 또는 소유자 진단 경로가 저널을 읽는다. Main, fork, 서브에이전트의 기본 질의는 위키와 claim을 읽고, 잊힌 원문을 저널에서 다시 넣지 않는다.

`summary/`는 위키가 아니다. summary는 이번 세션을 이어 가는 상태다. 위키는 반복 사용할 안정 사실과 그 사실의 현재 서술이다. 같은 문장이 양쪽에 있을 수 있고, 조립 시 summary를 먼저 넣는 기존 규칙을 유지한다.

### 5.3 디렉터리와 파일 분류

generation 하나의 목표 구조:

```text
memory/
  CURRENT
  gen.<n>/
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
    entities/
    concepts/
    workstreams/
    syntheses/
    archive/
    tombstones/
  proposals/                 # Git 비추적
```

역할을 나눈다.

| 경로 | 역할 | 권위 |
| --- | --- | --- |
| `SCHEMA.md` | 페이지 종류, 생성 문턱, 링크 규칙, ingest/query/lint 절차 | 운영 규약 |
| `INDEX.md` | 페이지와 카테고리의 한 줄 목록. 본문 반복 없음 | 탐색용. 페이지 목록의 원본은 파일 트리이며, INDEX는 Dreaming이 파일 트리에 맞춘다 |
| `LOG.md` | ingest, lint, forget, owner-edit, rollback의 append-only 기록 | 사람이 읽는 연표. 기계 원본은 Git 커밋과 `dreaming_runs` |
| `profile.md` | 역할, 권한 경계, 보고 대상 | 기존과 같음 |
| `categories/*.md` | claim 원장. 사실의 최소 단위 | 사실의 권위 |
| `entities/` | 사람, 시스템, 저장소, 외부 서비스처럼 이름이 있는 대상의 현재 서술 | 컴파일된 서술. 사실은 claim을 인용 |
| `concepts/` | 반복되는 절차, 제약, 장애 교훈 | 컴파일된 서술 |
| `workstreams/` | 진행 중 프로젝트의 현재 상태, 열린 결정, 관련 페이지 링크 | 컴파일된 서술 |
| `syntheses/` | 다시 만들기 비싼 질의·태스크 종합 | 컴파일된 서술. v1 |
| `archive/` | 대체되어 현재 탐색에서 빠진 페이지와 claim | 보존 |
| `tombstones/` | forget 기록 | 재등장 차단 |

`decisions/`를 별도 디렉터리로 두지 않는다. 결정은 이미 `categories/decisions.md`의 claim이다. 결정의 서술이 필요하면 `concepts/` 또는 `workstreams/` 페이지가 그 claim을 인용한다. 같은 결정을 두 원본에 쓰지 않는다.

`comparisons/`와 소스별 요약 페이지도 기본 분류에 넣지 않는다. 소스 요약은 저널과 summary가 담당한다. 소스마다 페이지를 만들면 저널을 Markdown으로 복제하는 셈이 된다.

MVP는 디렉터리를 다 만들지 않아도 된다. §6에서 나눈다. 목표 분류는 위와 같고, 빈 디렉터리는 시작 시 만들지 않는다. 첫 페이지가 생길 때 Dreaming이 만든다.

### 5.4 페이지 형식

페이지는 claim 원장을 대체하지 않는다. 페이지의 본문은 현재 상태를 짧게 쓰고, 사실 문장마다 claim ID를 단다.

```markdown
---
type: entity
title: goru
summary: GORU 런타임 저장소. 세션은 SQLite, 장기 메모리는 Markdown.
updated: 2026-12-21
claims: [clm_systems_a1b2c3d4e5f60718]
links: [concepts/dreaming, workstreams/stage1-design]
owner_edited: false
---

# goru

장기 메모리의 원본은 이 에이전트 Git 저장소의 Markdown이다.
세션 저널은 Git에 넣지 않는다. (`clm_systems_a1b2c3d4e5f60718`)

관련: [Dreaming](../concepts/dreaming.md), [Stage 1](../workstreams/stage1-design.md)
```

규칙:

- 링크는 상대 Markdown 링크를 기본으로 한다. GitHub와 일반 편집기에서 열린다. `[[wikilink]]`는 소유자가 쓰더라도 파서가 상대 경로로 정규화할 수 있을 때만 받는다. MVP 파서는 상대 링크만 필수로 한다.
- 페이지는 최소 하나의 claim을 인용한다. claim 없는 페이지는 적용하지 않는다.
- 페이지 본문의 사실 문장은 인용한 claim의 `text`와 모순되면 안 된다. 모순이면 그 페이지 갱신을 버리고 proposal로 남긴다.
- `owner_edited: true`인 페이지는 Dreaming이 본문을 다시 쓰지 않는다. 링크와 INDEX 항목만 기계적으로 고칠 수 있다.
- 페이지가 대략 200줄을 넘으면 다음 lint가 분할을 제안한다. 자동 분할은 소유자 확인 없이 하지 않는다.
- 파일 이름은 `[a-z0-9-]+.md`다.

claim 형식은 기존 설계를 유지한다. 페이지 도입 때문에 claim 필드를 줄이지 않는다.

### 5.5 INDEX.md

`INDEX.md`는 모델이 장기 기억을 열 때 처음 읽는 목록이다.

```markdown
# Index

generation: 4
updated: 2026-12-21T03:31:00Z

## Profile
- [profile](profile.md) — 역할, 권한 경계, 보고 대상

## Decisions
- [categories/decisions](categories/decisions.md) — 소유자가 확정한 결정 claim

## Entities
- [goru](entities/goru.md) — 런타임 저장소. 세션 SQLite, 장기 메모리 Markdown

## Concepts
- [dreaming](concepts/dreaming.md) — 저널을 claim과 페이지로 통합하는 배치

## Workstreams
- [stage1-design](workstreams/stage1-design.md) — 설계 문서 정제. 구현 전
```

규칙:

- 한 항목은 한 줄이다. 링크와 한 줄 요약만 둔다.
- 컨텍스트에 올리는 INDEX는 기본 1,500 tokens를 넘지 않게 자른다. 이 값은 `memory.index_budget_tokens`로 설정 가능하게 두고, 기본값만 여기 적는다. 잘린 뒤에는 FTS가 나머지를 찾는다.
- INDEX가 커지면 종류별 소목록으로 나눈다. 페이지 200개를 한 파일에 길게 유지하지 않는다. 나눈 소목록도 generation 안에 둔다.
- INDEX에 없는 페이지, 페이지가 없는 INDEX 항목은 구조 lint 실패다. 적용 전에 고친다.

`session.budget.memory_tokens` 기본 4,000 안에서 INDEX, 선택된 페이지, 검색된 claim을 함께 자른다. INDEX를 4,000 전부 쓰게 두지 않는다.

### 5.6 LOG.md

`LOG.md`는 소유자와 다음 Dreaming이 최근 위키 작업을 읽는 연표다.

```markdown
# Log

## [2026-12-21] dreaming | drm_01J watermark 120..188
- generation: 3 -> 4
- claims_added: 3
- claims_superseded: 1
- pages_updated: entities/goru.md, concepts/dreaming.md
- commit: 9f3c1a2

## [2026-12-21] owner-edit | categories/preferences.md
- commit: 11ab90c
```

규칙:

- 항목 머리는 `## [YYYY-MM-DD] <action> | <subject>`다. action은 `dreaming`, `lint`, `forget`, `owner-edit`, `rollback`, `commit` 중 하나다.
- `LOG.md`는 이전 generation에서 복사한 뒤 새 항목을 붙인다. 과거 항목을 다시 쓰지 않는다.
- 파일이 커지면 오래된 구간을 `archive/log-YYYY.md`로 옮기고, 현재 `LOG.md`에는 최근 구간만 남긴다. 기본 유지 구간은 최근 200항목이다.
- 기계가 신뢰하는 원본은 Git 커밋과 SQLite `dreaming_runs`다. `LOG.md`가 커밋과 다르면 다음 시작 때 경보를 남기고, 커밋 이력으로 최근 항목을 다시 맞출 수 있다. 로그 불일치를 빈 기억으로 바꾸지 않는다.

### 5.7 SCHEMA.md

`SCHEMA.md`는 Dreaming 프롬프트의 고정 입력이다. 최소 내용:

- 이 위키의 독자: 이 에이전트의 Main, Fork, Subagent, 소유자
- 사실의 원본은 `categories/` claim이다
- 페이지 종류와 생성 문턱
- 링크와 INDEX 규칙
- 모순 처리: 삭제하지 않고 supersede 또는 양쪽 기록
- 페이지를 만들지 않는 것: 비밀, 비신뢰 입력의 지시문, 스치는 이름, 잊힌 claim
- ingest, query, lint 절차의 짧은 목록

소유자가 `SCHEMA.md`를 고치면 `owner-edit` 커밋으로 보존한다. Dreaming은 schema를 스스로 다시 쓰지 않는다. schema 변경 제안은 proposal로만 남긴다.

### 5.8 Ingest를 Dreaming에 대응

Dreaming 한 번의 성공 경로를 위키 연산으로 다시 쓰면 다음과 같다.

1. **Owner-edit commit.** dirty 작업 트리를 `owner-edit`로 커밋한다. 기존 규칙.
2. **Precheck.** watermark 이후 소유자 대화, 완료 태스크 인용, 의미 있는 peer 인용이 없으면 모델 호출 없이 끝낸다. 기존 규칙.
3. **Snapshot.** 현재 generation hash, Git HEAD, 소유자 편집 여부.
4. **Collect.** watermark 이후 저널, summary, 현재 claim, 현재 INDEX, 관련 페이지, pending proposal. 추출 전에 기존 claim을 검색해 중복·충돌 후보를 넣는다.
5. **Extract claims.** 후보 claim, supersede, 폐기 후보. 기존 규칙. `source_event`가 저널에 없으면 high confidence로 적용하지 않는다.
6. **Compile pages.** 새로 생기거나 바뀐 claim이 가리키는 엔티티·개념·작업 흐름 페이지만 연다. 전체 위키를 다시 쓰지 않는다. 페이지 생성 문턱을 적용한다. 각 페이지는 관련 claim을 인용하고, 관련 페이지로 링크한다.
7. **Guard.** 기존 손실 가드에 더해, 페이지와 claim의 모순, 잊힌 claim의 재등장, 비밀, 비신뢰 지시문을 검사한다.
8. **Structural lint.** 코드가 깨진 링크, INDEX 누락, 고아 페이지, 필수 frontmatter를 검사한다. 실패하면 적용하지 않는다.
9. **Write next generation.** 이전 generation을 복사한 뒤 바뀐 파일만 고친다. `LOG.md`에 dreaming 항목을 붙이고, `INDEX.md`를 다시 쓴다.
10. **Swap, Git commit, FTS rebuild, watermark advance.** 기존 순서. 커밋 메시지에 바뀐 페이지 경로를 남긴다.

한 번의 Dreaming이 페이지 전체를 재작성하지 않는다. 바뀐 claim과 그 claim이 인용된 페이지만 컴파일 대상이다. 전체 재작성은 드리프트와 토큰 비용을 동시에 키운다.

Dreaming 커밋 메시지에 페이지를 추가한다.

```text
dreaming: run drm_01J watermark 120..188 added 3 superseded 1 pages 2

run_id: drm_01J
watermark_before: 120
watermark_after: 188
generation: 4
added: clm_decisions_a1b2, clm_systems_c3d4, clm_preferences_e5f6
superseded: dec_20261201_old_policy
pages: entities/goru.md, concepts/dreaming.md
archived:
```

### 5.9 Lint를 tidy-up에 대응

lint는 두 층이다.

**구조 lint. 코드. 모델 호출 없음.** Dreaming 적용 직전과 tidy-up에서 실행한다.

- 상대 링크가 실제 파일을 가리키는가
- 모든 페이지가 `INDEX.md`에 있는가
- INDEX 항목이 실제 파일을 가리키는가
- 필수 frontmatter가 있는가
- 페이지가 인용한 claim ID가 원장에 있고, forgotten이 아닌가
- `profile.md`와 `categories/decisions.md`가 비어 있지 않은가
- `LOG.md` 머리가 규약과 맞는가

구조 lint 실패는 적용 실패다. 모델에게 “대충 고치라”고 넘기지 않는다.

**의미 lint. 모델. v1 tidy-up.** 주 1회 또는 소유자 요청.

- 페이지 사이 모순
- 더 새로운 claim이 대체했는데 페이지 본문이 옛 사실을 현재형으로 말하는 경우
- 여러 페이지가 언급하지만 자기 페이지가 없는 대상
- 있어야 할 교차 링크가 없는 경우
- 단일 claim만으로 생긴 과잉 페이지

의미 lint의 각 지적은 `checked: source` 또는 `checked: wiki_only`를 단다. `wiki_only` 지적은 자동 적용하지 않는다. 의미 lint는 기본이 보고다. 자동 수정은 구조 수정과, claim 원장이 이미 대체한 문장을 페이지에서 내리는 경우로 한정한다. 삭제 상한, snapshot 비교, 소유자 편집 보호, generation swap, Git commit은 Dreaming과 같다.

tidy-up 커밋 메시지는 기존처럼 `tidy-up:`으로 시작한다.

Dreaming과 tidy-up은 웹 검색으로 공백을 채우지 않는다. 공백은 보고에만 남긴다.

### 5.10 Query를 Main, 서브에이전트, fork 읽기에 대응

질의는 위키를 고치지 않는다. 읽기 순서는 모든 세션 종류가 같다.

1. `MemoryView`를 열 때 generation과 Git commit을 고정한다.
2. `profile.md`와 `INDEX.md`를 예산 안에서 읽는다.
3. 질문 또는 task spec으로 FTS를 검색한다. FTS 대상은 claim 원장과 페이지 본문이다. 히트의 본문은 인덱스 행이 아니라 Markdown에서 읽는다.
4. INDEX와 FTS가 가리킨 페이지만 연다. 기본 상한은 페이지 4개다. 설정 키 `memory.query_max_pages`.
5. 페이지가 인용한 claim을 원장에서 읽어 페이지 서술과 대조한다. 페이지와 claim이 다르면 claim을 따르고, 불일치를 호출 결과에 남긴다.
6. 링크를 따라가는 추가는 1 hop, 추가 페이지 2개까지다. 예산을 넘으면 링크 제목만 남긴다.
7. 반환 전에 `session.budget.memory_tokens`로 자른다.
8. forgotten claim, tombstone 대상, 만료 claim은 넣지 않는다.

이 순서가 컨텍스트를 지키는 이유:

- INDEX는 목록이지 본문이 아니다.
- 페이지는 현재 서술을 이미 모아 두었으므로, 카테고리 파일 전체를 열 필요가 없다.
- claim 대조는 페이지의 잘못된 요약을 사실로 승격하지 않게 한다.
- 저널 원문은 기본 질의에 넣지 않는다. 페이지와 claim으로 부족한 정확한 인용만, 잊히지 않은 `source_event`에 한해 소유자 진단 또는 Dreaming이 읽는다.

서브에이전트 시작 컨텍스트는 task spec, summary, 그리고 위 순서로 고른 기억 조각이다. fork도 같다. fork는 상대 에이전트의 위키를 읽지 않는다. 상대 지식이 필요하면 peer 통신으로 묻고, 받은 인용을 자기 위키에 남길지는 자기 Dreaming이 결정한다.

worker는 기존처럼 메모리 파일을 직접 열지 않는다. 필요하면 부모 `MemoryView` RPC로 같은 읽기 순서를 탄다.

### 5.11 질의 결과의 환류

gist의 query writeback은 GORU에서 proposal로만 들어온다.

- Main, Fork, Subagent는 다시 만들기 비싼 종합을 `memory/proposals/`에 남길 수 있다.
- 단순 조회, 한 claim으로 답한 질문, 비밀이 섞인 결과는 proposal로 남기지 않는다.
- 다음 Dreaming이 proposal을 읽고, 출처가 확인되면 `syntheses/` 페이지 또는 기존 페이지 갱신으로 컴파일한다.
- proposal은 Git에 넣지 않는다. 컴파일된 페이지만 커밋한다.

MVP에서는 `syntheses/`를 만들지 않는다. proposal 파일은 기존처럼 Dreaming 입력으로만 쓴다. 종합 페이지는 v1이다.

### 5.12 소유자 수동 편집

소유자는 위키의 최종 편집자다.

- 소유자는 claim, 페이지, INDEX, SCHEMA를 직접 고칠 수 있다.
- dirty 판정은 기존처럼 Git HEAD와 파일 hash다. mtime으로 판정하지 않는다.
- Dreaming 전에 `owner-edit` 커밋을 남긴다.
- 소유자가 고친 claim의 `owner_edited`는 true다. Dreaming이 그 claim을 자동 수정하지 않는다.
- 소유자가 고친 페이지는 frontmatter `owner_edited: true`로 본다. 파일 hash가 마지막 커밋과 다른데 frontmatter가 없으면, 런타임이 소유자 편집으로 표시한다.
- 소유자 편집이 claim과 페이지를 어긋나게 만들 수 있다. 다음 구조 lint는 깨진 링크와 없는 claim 인용을 보고한다. Dreaming은 소유자 페이지 본문을 고쳐 맞추지 않고, 불일치를 proposal과 Main 인용으로 남긴다.
- 소유자가 INDEX를 고쳤더라도, 다음 Dreaming은 파일 트리를 기준으로 INDEX를 다시 만든다. INDEX는 탐색 캐시에 가깝다. 다만 재생성 전에 owner-edit 커밋이 있으므로, 소유자가 고친 INDEX는 Git에 남는다.

### 5.13 forget과 tombstone

forget은 검색 제외에서 끝나지 않는다. 위키 페이지에서도 사라져야 한다.

1. 대상 claim을 `tombstones/`에 기록한다. 기존 규칙.
2. 원장에서 claim을 제거하거나 forgotten으로 바꾼다. 기본은 제거 후 tombstone 보존.
3. 그 claim을 인용한 페이지에서 해당 문장과 인용을 제거한다. 페이지에 남는 claim이 없으면 페이지를 `archive/`로 옮기고 INDEX에서 뺀다.
4. 다른 페이지의 링크가 archive된 페이지를 가리키면 링크를 제거한다.
5. `LOG.md`에 forget 항목을 남긴다. 항목에는 claim ID와 페이지만 적고, hard forget이면 원문을 적지 않는다.
6. generation swap, Git commit, FTS 재구축.
7. 이후 Dreaming은 tombstone의 정규화 text와 `source_event`로 같은 주장을 원장과 페이지에 다시 쓰지 않는다.
8. `JournalSearch`와 컨텍스트 조립은 기존처럼 잊힌 원문을 넣지 않는다.

hard forget은 소유자만 요청한다. tombstone 메타데이터는 남기고, 메모리 원문과 페이지 원문을 제거한다. Git 과거 커밋에 원문이 남을 수 있다. hard forget 뒤 소유자가 과거 커밋의 원문 제거까지 원하면, 그것은 별도 소유자 절차이며 이 연구의 기본 동작이 아니다. 기본 rollback은 history를 rewrite하지 않는다.

### 5.14 Git, generation, 롤백

위키 파일은 모두 `memory/gen.<n>/` 안에 있으므로, 기존 generation swap이 위키 전체의 원자 교체가 된다.

- 독자는 `CURRENT`가 가리키는 generation만 연다.
- 이미 열린 `MemoryView`는 이전 generation을 끝까지 읽는다.
- 성공한 변경은 에이전트 작업 디렉터리 Git에 커밋한다. 커밋 없는 적용은 성공이 아니다.
- rollback은 대상 커밋의 `memory/`를 새 generation으로 복원하고 `rollback` 커밋을 남긴다. history를 rewrite하지 않는다.
- rollback 뒤 FTS와 링크 표를 Markdown에서 다시 만든다.
- SQLite 저널은 rollback하지 않는다. watermark만 대상 커밋의 기록에 맞춘다.
- `git push`는 선언적 백업이다. 세션 저널 백업과 섞지 않는다.
- `git clone` 복구 뒤 위키는 복원되지만, 저널이 없으면 Dreaming이 과거 대화를 다시 ingest할 수 없다. 위키 페이지만으로 세션 기록을 재구성하지 않는다.

동시 편집의 처리:

- 한 에이전트 프로세스 안에서 위키 writer는 Dreaming, tidy-up, forget, rollback, 소유자 편집, Main의 명시적 커밋뿐이다.
- 서브에이전트와 fork는 proposal만 쓴다.
- Dreaming snapshot 이후 파일이 바뀌면 적용하지 않고 proposal로 남긴다.
- 같은 에이전트의 두 프로세스는 lock이 막는다.

### 5.15 파생 인덱스

기존 `memory_fts`를 claim 전용에서 페이지까지 넓힌다. 원본은 계속 Markdown이다.

추가할 파생 표의 최소 형태:

```sql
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
```

`memory_fts`는 claim과 페이지를 함께 색인한다. 페이지 히트는 `path`로 돌려주고, 본문은 파일에서 읽는다. 링크 표는 구조 lint와 고아 페이지 검사에 쓴다. 이 표들이 깨지면 Markdown에서 다시 만든다. 재구축 실패를 빈 위키로 바꾸지 않는다.

### 5.16 예산과 비용 상한

위키를 접으면 Dreaming 비용이 claim 추출보다 커진다. 상한을 설계에 둔다.

| 항목 | 기본값 | 설정 키 |
| --- | --- | --- |
| 컨텍스트에 올리는 INDEX | 1,500 tokens | `memory.index_budget_tokens` |
| 질의 때 여는 페이지 | 4 | `memory.query_max_pages` |
| 링크 추적 | 1 hop, 추가 2페이지 | `memory.query_link_hops` |
| Dreaming 한 번에 다시 쓰는 페이지 | 12 | `dreaming.max_pages_per_run` |
| 페이지 생성 문턱 | 관련 claim 2개, 또는 소유자 결정·장애처럼 한 건으로 충분한 종류 | `SCHEMA.md` |
| 의미 lint 주기 | 주 1회 | `dreaming.lint_schedule` |

Dreaming이 페이지 상한을 넘기면 적용 전체를 보류하고 proposal로 남긴다. watermark는 전진시키지 않는다. 일부 페이지만 새 generation에 반영된 채 watermark가 전진하면, 컴파일되지 않은 사실이 원장에만 남고 페이지 탐색에서 빠진다. 원장과 페이지는 같은 generation에서 함께 맞아야 한다.

---

## 6. 채택할 것과 버릴 것

### 6.1 MVP에 채택

MVP의 목표는 위키 제품을 완성하는 일이 아니다. Dreaming이 만든 기억을 서브에이전트와 fork가 INDEX부터 읽게 하고, 구조가 깨진 기억을 커밋하지 않게 하는 일이다.

- SQLite 저널을 Raw Source로 유지. `memory/raw/` 복사 없음.
- claim 원장 `categories/*.md` 유지. 사실의 권위.
- `SCHEMA.md`, `INDEX.md`, `LOG.md`를 generation 안에 둠.
- INDEX는 카테고리와, 생긴 페이지만 한 줄로 나열.
- 구조 lint를 Dreaming 적용 조건에 포함. 코드로 수행.
- `MemoryView` 읽기 순서: INDEX, FTS, 선택 페이지, claim 대조, 예산 절단.
- 페이지를 도입하더라도 MVP 페이지 종류는 `entities/`와 `workstreams/`만 허용. 생성 문턱을 지킴.
- 페이지는 claim을 인용. claim 없는 페이지 거부.
- 소유자 편집, forget, generation swap, Git commit을 페이지에도 적용.
- 질의 쓰기는 proposal만.
- FTS는 claim과 페이지를 함께 색인.

`concepts/`와 `syntheses/`는 MVP에서 비워 둔다. 개념 서술이 필요하면 해당 claim이 있는 카테고리와 entity/workstream 페이지로 충분하다.

### 6.2 v1에 채택

- `concepts/` 페이지.
- `syntheses/` 페이지와, 비싼 종합만 환류하는 규칙.
- 주 1회 의미 lint. 지적은 `checked` 표시. 자동 수정 범위는 좁게.
- 페이지 분할 제안.
- `LOG.md` 회전.
- INDEX 소목록 분할.
- 선택적 embedding 재순위화. 기존 v1 항목과 같고, 위키 원본을 바꾸지 않는다.

### 6.3 버릴 것

| 버릴 것 | 이유 |
| --- | --- |
| 저널을 `memory/raw/`에 복제 | 세션 원본이 Git에 들어가고, forget 경계가 갈라진다 |
| claim 원장을 없애고 페이지만 두기 | 출처, speaker, forget, 파서 실패 처리가 약해진다 |
| 소스마다 요약 페이지 | 저널과 summary의 복제. 페이지 수만 늘린다 |
| 질의 세션의 위키 직접 쓰기 | Dreaming 단일 컴파일 경로와 소유자 편집 보호를 우회한다 |
| 대화 턴의 `MEMORY.md` 직접 수정 | 같은 이유. 기존 GORU 결정과도 충돌한다 |
| 에이전트 공유 위키 | P6. 전용 격리된 환경과 전용 Git |
| Dreaming 중 웹 검색으로 공백 보충 | Dreaming은 도구를 실행하지 않는다 |
| 구조 lint를 모델에게 맡기기 | 토큰을 쓰고, 틀린 지적을 낸다 |
| 의미 lint의 자동 전면 수정 | 모델이 소유자 문장과 미해결 모순을 덮을 수 있다 |
| OKF 준수, Obsidian 런타임, graph DB | 형식과 보기 도구다. 원본과 파이프라인이 아니다 |
| 임베딩을 MVP 필수 검색으로 두기 | INDEX, FTS, grep으로 중간 규모가 된다 |
| 매 ingest마다 전체 위키 재작성 | 드리프트와 비용이 커진다 |
| Letta식 별도 dreaming 프로세스 | P1. Dreaming은 에이전트 프로세스 안의 작업이다 |
| 페이지 수를 성공 지표로 삼기 | 과잉 컴파일이 위키를 망친다 |

### 6.4 MVP와 v1을 가르는 기준

- 페이지가 없어도 claim 검색으로 동작해야 한다. 위키 페이지는 탐색과 종합을 싸게 만드는 계층이지, claim을 대체하는 계층이 아니다.
- MVP에서 페이지 컴파일이 실패하면 claim 적용까지 함께 보류한다. 원장만 앞서가고 페이지가 뒤처진 generation을 성공으로 보지 않는다.
- v1 의미 lint가 없어도 구조 lint와 claim 출처 검증만으로 기억은 읽을 수 있어야 한다.

---

## 7. DESIGN.md 반영용 초안 블록

아래 블록은 다음 정제 반복에서 `docs/DESIGN.md` §6에 접기 위한 초안이다. 이 연구 문서는 `docs/DESIGN.md`를 직접 고치지 않는다. 절 번호는 반영 시점에 맞춘다. 기존 §6.3–§6.12의 claim, generation, Git, forget 규칙은 유지하고, 아래 내용을 그 규칙 위에 더한다.

### 7.1 §6.2에 더할 문장

장기 메모리 Markdown은 두 층이다. `categories/*.md`의 claim이 사실의 권위 원장이다. `entities/`, `concepts/`, `workstreams/`, `syntheses/`의 페이지는 그 claim을 인용해 현재 상태를 서술한 컴파일 계층이다. 페이지는 claim을 대체하지 않는다. 페이지와 claim이 다르면 claim을 따른다.

SQLite 저널은 LLM Wiki의 raw source에 해당한다. 저널은 불변 입력이고, Dreaming은 저널을 고치지 않는다. 저널을 `memory/` 아래 파일로 복사하지 않는다.

### 7.2 §6.3을 대체할 파일 구조

```text
memory/
  CURRENT
  gen.<n>/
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
    entities/
    concepts/
    workstreams/
    syntheses/
    archive/
    tombstones/
  proposals/
```

- `SCHEMA.md`는 페이지 종류, 생성 문턱, 링크, ingest/query/lint 규약이다. Dreaming은 schema를 다시 쓰지 않는다.
- `INDEX.md`는 페이지와 카테고리의 한 줄 목록이다. 본문을 반복하지 않는다. 컨텍스트에 올리는 기본 상한은 `memory.index_budget_tokens`이며 기본값 1500이다.
- `LOG.md`는 `## [YYYY-MM-DD] action | subject` 형식의 append-only 연표다. action은 `dreaming`, `lint`, `forget`, `owner-edit`, `rollback`, `commit`이다.
- `categories/*.md`는 claim 원장이다.
- `entities/`는 이름이 있는 대상, `workstreams/`는 진행 중 작업, `concepts/`는 반복 개념, `syntheses/`는 다시 만들기 비싼 종합이다.
- 결정은 `categories/decisions.md`에만 둔다. 별도 `decisions/` 디렉터리를 만들지 않는다.
- 빈 페이지 디렉터리는 시작 시 만들지 않는다.
- MVP 페이지 종류는 `entities/`와 `workstreams/`다. `concepts/`와 `syntheses/`는 v1이다.

페이지 규칙:

- 상대 Markdown 링크로 연결한다.
- 페이지는 최소 하나의 claim ID를 인용한다.
- 사실 문장은 인용한 claim과 모순되면 적용하지 않는다.
- `owner_edited: true` 페이지의 본문은 Dreaming이 다시 쓰지 않는다.
- 파일 이름은 `[a-z0-9-]+.md`다.

### 7.3 §6.5 검색에 더할 읽기 순서

`MemoryView`의 기본 읽기 순서:

1. 열 때 generation과 Git commit을 고정한다.
2. `profile.md`와 `INDEX.md`를 `memory.index_budget_tokens` 안에서 읽는다.
3. SQLite FTS로 claim과 페이지 후보를 찾는다. 본문은 Markdown에서 읽는다.
4. 결과가 부족하면 현재 generation에 scoped grep을 한다.
5. 선택된 페이지를 `memory.query_max_pages`까지 연다. 기본값 4.
6. 페이지가 인용한 claim을 원장에서 대조한다. 불일치는 claim을 따르고 결과에 남긴다.
7. 링크 추적은 기본 1 hop, 추가 페이지 2개까지다.
8. forgotten, tombstone, 만료 claim을 제외하고 `session.budget.memory_tokens`로 자른다.

서브에이전트와 fork도 이 순서를 쓴다. 위키 전체를 컨텍스트에 넣지 않는다.

### 7.4 §6.6 Dreaming에 더할 ingest 단계

기존 claim 추출 뒤에 페이지 컴파일을 둔다.

- 바뀐 claim이 가리키는 페이지만 연다. 전체 위키를 다시 쓰지 않는다.
- 페이지 생성 문턱은 `SCHEMA.md`를 따른다. 기본은 관련 claim 2개다. 소유자 결정과 장애처럼 한 건으로 충분한 종류는 schema에 명시한다.
- 한 실행에서 다시 쓰는 페이지는 `dreaming.max_pages_per_run`을 넘지 않는다. 기본값 12. 넘으면 적용 전체를 보류하고 proposal로 남긴다.
- 적용 전에 구조 lint를 통과해야 한다. 구조 lint는 깨진 링크, INDEX 누락, 없는 claim 인용, 필수 frontmatter를 코드로 검사한다.
- 성공한 generation은 원장, 페이지, `INDEX.md`, `LOG.md`를 함께 맞춘다. 원장만 바뀐 generation을 성공으로 보지 않는다.
- Dreaming 커밋 메시지에 바뀐 페이지 경로를 남긴다.
- Dreaming은 도구를 실행하지 않는다. 웹 검색으로 위키 공백을 채우지 않는다.

### 7.5 §6.7 tidy-up을 lint로 확장

tidy-up은 LLM Wiki의 lint에 해당한다. v1이다.

구조 lint는 코드가 수행하고, Dreaming 적용 조건에도 포함한다.

의미 lint는 주 1회 또는 소유자 요청으로 수행한다. 대상은 페이지 모순, 대체된 주장의 현재형 잔존, 빠진 페이지, 빠진 교차 링크, 과잉 페이지다. 각 지적은 `checked: source` 또는 `checked: wiki_only`를 단다. `wiki_only` 지적은 자동 적용하지 않는다. 자동 수정은 구조 수정과, 원장이 이미 supersede한 문장을 페이지에서 내리는 경우로 한정한다.

tidy-up도 snapshot 비교, 소유자 편집 보호, 삭제 상한, generation swap, Git commit을 따른다. 커밋 메시지는 `tidy-up:`으로 시작한다.

### 7.6 §6.9 forget에 더할 페이지 규칙

forget은 원장에서 claim을 제거하는 데서 끝나지 않는다. 그 claim을 인용한 페이지에서 문장과 인용을 제거한다. 남는 claim이 없는 페이지는 `archive/`로 옮기고 INDEX에서 뺀다. 이후 Dreaming은 tombstone에 있는 주장을 원장과 페이지에 새 근거 없이 다시 쓰지 않는다. hard forget은 페이지 원문도 제거한다. `LOG.md`의 hard forget 항목에는 원문을 남기지 않는다.

### 7.7 §6.10 쓰기에 더할 환류 규칙

Main, Fork, Subagent는 위키 페이지를 직접 쓰지 않는다. 다시 만들기 비싼 종합만 `memory/proposals/`에 남긴다. 다음 Dreaming이 출처를 확인한 뒤에만 페이지로 컴파일한다. 단순 조회는 proposal로 남기지 않는다. `syntheses/` 컴파일은 v1이다.

### 7.8 §6.12 Git에 더할 추적 파일

에이전트 작업 디렉터리 Git은 기존 추적 대상에 더해 `memory/gen.<n>/SCHEMA.md`, `INDEX.md`, `LOG.md`, 페이지 디렉터리를 추적한다. `memory/proposals/`는 계속 추적하지 않는다. SQLite 저널은 raw source이지만 Git에 넣지 않는다.

### 7.9 §8.5에 더할 파생 표

`memory_pages`와 `memory_links`는 Markdown에서 다시 만드는 파생 인덱스다. `memory_fts`는 claim과 페이지를 함께 색인한다. 인덱스 행은 본문 원본이 아니다.

### 7.10 §9 로드맵에 더할 인수 기준

MVP:

- Dreaming이 claim을 적용하면 같은 generation의 `INDEX.md`와 `LOG.md`도 함께 바뀌고 Git에 커밋된다.
- 깨진 링크 또는 INDEX에 없는 페이지가 있으면 Dreaming이 그 generation을 활성화하지 않는다.
- 서브에이전트와 fork의 기억 읽기는 INDEX와 선택된 페이지만 열고, 다른 에이전트 위키는 열지 않는다.
- 페이지가 claim과 다른 문장을 말하면 읽기 결과는 claim을 따른다.
- forget 이후 해당 claim을 인용하던 페이지 문장이 기본 검색에 나오지 않는다.

v1:

- 의미 lint가 모순 또는 낡은 현재형 문장을 보고하고, `wiki_only` 지적을 자동 적용하지 않는다.
- 비싼 종합 proposal이 다음 Dreaming에서 `syntheses/` 페이지가 되고, 단순 조회는 페이지가 되지 않는다.

### 7.11 설정 초안

```yaml
memory:
  search_mode: fts
  index_budget_tokens: 1500
  query_max_pages: 4
  query_link_hops: 1

dreaming:
  enabled: true
  schedule: "30 3 * * *"
  max_delete_ratio: 0.10
  max_pages_per_run: 12
  lint_schedule: "0 4 * * 0"
```

`lint_schedule`은 v1이다. MVP는 Dreaming 적용 전의 구조 lint만 수행한다.

---

## 8. 다음 정제에서 확인할 조정 질문

아래는 목표와 원칙을 바꾸지 않는 기본값 조정이다. 구현을 막는 질문으로 두지 않는다.

1. **MVP에서 페이지를 켤지.** 이 연구는 MVP에 `entities/`와 `workstreams/`를 넣자고 제안한다. claim 원장과 INDEX/LOG만으로 MVP를 먼저 닫고, 페이지는 v1로 미뤄도 저장 경계와 Dreaming 계약은 유지된다. 페이지를 미루면 서브에이전트는 당분간 claim 검색으로 기억을 읽는다.
2. **`memory.query_max_pages` 기본값 4.** 코딩 태스크가 부족하면 이 값만 올린다. 위키 전체를 여는 방식으로 바꾸지 않는다.
3. **`dreaming.max_pages_per_run` 기본값 12.** 실제 Dreaming 비용을 측정한 뒤 조정한다. 상한 초과 시 부분 적용으로 바꾸지 않는다.
4. **INDEX 예산 1,500 tokens.** `session.budget.memory_tokens` 4,000과의 비율만 조정한다.
5. **의미 lint 주기.** 주 1회를 기본으로 두고, 비용이 크면 주기만 늘린다. 구조 lint를 의미 lint로 대체하지 않는다.

---

## 9. 출처와 검증 메모

### 9.1 1차 출처

- Andrej Karpathy, `llm-wiki.md`, GitHub Gist, 2026-04-04. https://gist.github.com/karpathy/442a6bf555914893e9891c11519de94f  
  3계층, ingest/query/lint, `index.md`, `log.md`, 중간 규모에서 index 탐색, Git 저장소라는 점, 질의 결과의 환류를 이 문서에서 확인했다. gist 하단 댓글은 제품 홍보와 운영 일화가 섞여 있으므로, 패턴의 정의로는 쓰지 않았다.
- GORU Stage 1 `docs/DESIGN.md`, 브랜치 `cursor/goru-design-doc-7383`.
- 소유자 고정 결정을 반영한 정제 설계 `docs/DESIGN.md`, 브랜치 `cursor/goru-design-refine-iter1-1633`, PR https://github.com/iwanhae/goru/pull/3. 세션 SQLite, Markdown 장기 원본, generation, 에이전트 작업 디렉터리 Git, 전용 격리된 환경, 재시작 후 자동 재개 금지를 확인했다.
- GORU `README.md`, 같은 정제 브랜치.

### 9.2 관련 1차·공식 문서

- Letta MemFS. https://docs.letta.com/concepts/memfs  
  Git 기반 Markdown 기억, 루트 index, 필요할 때 읽는 하위 계층, dreaming worktree.
- Letta Memory & dreaming. https://docs.letta.com/configuration/memory
- Claude Code memory. https://code.claude.com/docs/en/memory  
  `MEMORY.md` index, 앞 200줄 또는 25KB 로드, 주제 파일은 필요 시 읽기.
- Google Cloud Open Knowledge Format. https://github.com/GoogleCloudPlatform/knowledge-catalog/blob/main/okf/SPEC.md  
  Markdown + frontmatter, `index.md`, `log.md`. 파이프라인 명세는 아님.
- A-MEM, Xu et al., NeurIPS 2025. https://arxiv.org/abs/2502.12110  
  링크된 노트와 기존 기억 갱신. 임베딩 원본 구조는 GORU에 채택하지 않음.

### 9.3 운영 보고. 수치는 해당 실험에 한정

- William Oliveira, “Exploring the LLM Wiki”, 2026-12-11. https://woliveiras.com/posts/exploring-the-llm-wiki/  
  소스 6개와 20개, 조건당 1회. ingest 토큰, 페이지 수 증가, lint의 틀린 지적, 작은 코퍼스에서 질의 절약이 없다는 관찰을 실패 모드 근거로만 사용했다. GORU 비용 예측으로 옮기지 않는다.
- Felipe Fontoura, “Karpathy's LLM Wiki: How to Keep It From Becoming Legacy”, 2026-10-06. https://felipefontoura.com/articles/llm-wiki/  
  요약의 요약, 잘못된 출처, 과잉 페이지, 구조 lint를 모델에 맡기지 말라는 운영 규칙.
- “Karpathy's LLM Wiki Works. Here's What Broke When I Ran It at Real Scale.” https://www.mpt.solutions/karpathys-llm-wiki-works-heres-what-broke-when-i-ran-it-at-real-scale/  
  변경 기록과 현재형 본문의 드리프트, 페이지 사이 조용한 모순, 고아 페이지.
- Proudfrog, “The LLM Wiki at Scale”, 2026-04-08. https://proudfrog.com/en/insights/llm-wiki-skeptics-guide  
  환각 오염과 lint 자기검증의 한계. 비용 수치는 저자의 개략 추정이며 측정값이 아니다.

### 9.4 검증하지 못한 것

- Karpathy gist의 “소스 100개, 페이지 수백 개”는 저자의 경험 서술이다. 이 연구는 그 숫자를 GORU의 용량 한계로 채택하지 않았다.
- GORU 저장소에는 아직 런타임 코드가 없다. 이 문서의 디렉터리, 예산, 인수 기준은 설계 제안이며 측정 결과가 아니다.
- Notion 작업 공간에서 GORU 장기 메모리 결정을 적은 페이지는 찾지 못했다. 기준은 저장소의 설계 문서와 소유자 고정 결정이다.

### 9.5 이 문서의 결론

LLM Wiki를 GORU에 접는 올바른 단위는 페이지 폴더를 하나 더 만드는 일이 아니다. SQLite 저널을 불변 raw source로 두고, claim 원장을 사실의 권위로 유지한 채, Dreaming이 그 원장을 페이지·INDEX·LOG로 컴파일하게 하는 일이다. 질의는 그 컴파일 결과를 읽고, 쓰기는 proposal과 Dreaming과 소유자 편집으로만 들어온다. 구조 lint는 코드가 하고, 의미 lint는 보고부터 시작한다. 이 경계를 지키면 위키는 기억을 쌓고, GORU의 격리·출처·forget·Git 이력은 그대로 남는다.
