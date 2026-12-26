# goru

Go 표준 라이브러리만으로 작성된 초경량 로컬 AI 에이전트 하네스입니다.

- 다중 프로바이더 인터페이스 (`internal/llm.Provider`) + OpenAI 호환(`/chat/completions`) 기본 구현
- 승인 없이 자동 실행되는 ReAct 에이전트 루프 (`internal/agent`)
- `net/http` + `go:embed` 기반 단일 바이너리 웹서버 및 Vite/React SSE 스트리밍 UI (`internal/server`, `web/`)

## 기본 도구

- `read` — 텍스트 파일 읽기(줄 번호, `offset`/`limit` 페이지네이션) 및 디렉터리 목록 조회
- `write` — 파일 생성/덮어쓰기 (상위 디렉터리 자동 생성)
- `edit` — 정확한 문자열 치환 (단일 고유 매칭 기본, `replace_all` 지원)
- `bash` — `sh -c` 명령 실행 (프로세스 그룹 격리, 타임아웃/취소 시 트리 종료, 실시간 출력 스트리밍, tail 절단)
- `rg` — 서버 시작 시 `PATH`에 `rg`(ripgrep)가 있으면 자동으로 노출

모든 도구는 `2000줄 / 50KB` 출력 제한을 적용하며, 별도의 경로 접근 제한은 두지 않습니다.

## 빌드 및 실행

### 빌드 (React UI + Go 바이너리)

```bash
cd web && npm install && cd ..
make build
./goru --base-url http://localhost:11434/v1 --model qwen2.5-coder
```

### 프론트엔드 개발 모드 (HMR)

백엔드(`go run .`)를 `:8080`에 띄운 상태에서 별도 터미널로 실행하세요. `/api` 요청은 자동으로 `http://127.0.0.1:8080`으로 프록시됩니다.

```bash
cd web && npm run dev
```

### 로컬 Ollama 예시

```bash
go run . --base-url http://localhost:11434/v1 --model qwen2.5-coder
```

### OpenAI 호환 API 예시

```bash
OPENAI_BASE_URL=https://api.openai.com/v1 \
OPENAI_API_KEY=sk-... \
GORU_MODEL=gpt-4o-mini \
go run . --addr :8080 --workdir .
```

브라우저에서 `http://localhost:8080`에 접속하세요.

## 플래그 및 환경변수

| 플래그 | 환경변수 | 기본값 | 설명 |
|---|---|---|---|
| `--addr` | `GORU_ADDR` | `:8080` | HTTP 리슨 주소 |
| `--workdir` | `GORU_WORKDIR` | `.` | 도구 기본 작업 디렉터리 |
| `--base-url` | `OPENAI_BASE_URL` | `http://localhost:11434/v1` | OpenAI 호환 Base URL |
| `--api-key` | `OPENAI_API_KEY` | `""` | API 키 (로컬 서버는 생략 가능) |
| `--model` | `GORU_MODEL` | `qwen2.5-coder` | 모델 이름 |
| `--max-steps` | `GORU_MAX_STEPS` | `0` | 턴당 최대 루프 횟수 (`0` = 무제한, 도달 시 도구 비활성화 후 요약 종료) |

## HTTP / SSE 엔드포인트

- `GET /` — 내장 웹 UI
- `GET /api/config` — 모델, Base URL, 작업 디렉터리, 활성 도구 목록
- `GET /api/sessions` — 세션 목록
- `POST /api/sessions` — 새 세션 생성
- `GET /api/sessions/{id}` — 세션 대화 기록 조회
- `DELETE /api/sessions/{id}` — 세션 삭제
- `POST /api/sessions/{id}/chat` — SSE(`text/event-stream`) 채팅 스트리밍
- `POST /api/sessions/{id}/cancel` — 실행 중인 에이전트 루프 및 하위 명령 취소
