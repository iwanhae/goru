# goru

Go 표준 라이브러리만으로 작성된 초경량 로컬 AI 에이전트 하네스입니다.

- 다중 프로바이더 인터페이스 (`internal/llm.Provider`) + OpenAI 호환(`/chat/completions`, `/models` 자동 탐색) 기본 구현
- 승인 없이 자동 실행되는 ReAct 에이전트 루프 (`internal/agent`)
- `$HOME/.goru` 기반 영구 상태 관리 (`config.json` 자동 생성/핫 리로드, 세션별 Append-Only JSONL 저장, `bash` spill 로그 정리)
- `net/http` + `go:embed` 기반 단일 바이너리 웹서버 및 Vite/React SSE 스트리밍 UI (`internal/server`, `web/`)

## 기본 도구

- `read` — 텍스트 파일 읽기(줄 번호, `offset`/`limit` 페이지네이션) 및 디렉터리 목록 조회
- `write` — 파일 생성/덮어쓰기 (상위 디렉터리 자동 생성)
- `edit` — 정확한 문자열 치환 (단일 고유 매칭 기본, `replace_all` 지원)
- `bash` — `sh -c` 명령 실행 (프로세스 그룹 격리, 타임아웃/취소 시 트리 종료, 실시간 출력 스트리밍, tail 절단, `$HOME/.goru/tmp/bash` spill 저장)
- `rg` — 서버 시작 시 `PATH`에 `rg`(ripgrep)가 있으면 자동으로 노출

모든 도구는 `2000줄 / 50KB` 출력 제한을 적용하며, 별도의 경로 접근 제한은 두지 않습니다.

## 빌드 및 실행

### 빌드 (React UI + Go 바이너리)

```bash
cd web && npm install && cd ..
make build
./goru
```

실행한 현재 디렉터리(`cwd`)가 `workdir`로 사용되며, 모든 영구 상태는 `$HOME/.goru` (`GORU_HOME` 환경변수로 재정의 가능)에 저장됩니다. CLI 플래그는 사용하지 않으며 설정은 모두 `$HOME/.goru/config.json`에서 관리합니다.

### 프론트엔드 개발 모드 (HMR)

백엔드(`go run .`)를 `:8080`에 띄운 상태에서 별도 터미널로 실행하세요. `/api` 요청은 자동으로 `http://127.0.0.1:8080`으로 프록시됩니다.

```bash
cd web && npm run dev
```

브라우저에서 `http://localhost:8080`에 접속하세요.

## `$HOME/.goru` 디렉터리 구조

```text
$HOME/.goru/                     # GORU_HOME으로 재정의 가능 (0700)
├── config.json                  # 최초 실행 시 기본 생성 (0600), 수정 시 핫 리로드
├── sessions/
│   └── <session-id>.jsonl       # 세션별 Append-Only JSONL (메타 + 메시지 이력)
└── tmp/
    └── bash/
        └── goru-bash-*.log      # bash 대용량 출력 spill 파일 (시작 시 자동 정리)
```

## `config.json` 설정

최초 실행 시 아래 기본 설정으로 자동 생성됩니다.

```json
{
  "version": 1,
  "server": {
    "addr": ":8080"
  },
  "agent": {
    "default_model": "",
    "max_steps": 0
  },
  "providers": {
    "ollama": {
      "type": "openai",
      "base_url": "http://localhost:11434/v1",
      "api_key": "",
      "auto_discover": true
    }
  },
  "models": {},
  "tools": {
    "bash": {
      "default_timeout_sec": 120,
      "max_timeout_sec": 600,
      "spill_retention_days": 7
    }
  }
}
```

### 다중 프로바이더 / 모델 별칭 예시

```json
{
  "version": 1,
  "server": { "addr": ":8080" },
  "agent": { "default_model": "fast", "max_steps": 0 },
  "providers": {
    "ollama": {
      "type": "openai",
      "base_url": "http://localhost:11434/v1",
      "api_key": "",
      "auto_discover": true
    },
    "openai": {
      "type": "openai",
      "base_url": "https://api.openai.com/v1",
      "api_key": "$OPENAI_API_KEY",
      "auto_discover": false
    }
  },
  "models": {
    "fast": { "provider": "ollama", "model": "gemma4:cloud", "name": "Gemma 4" },
    "smart": { "provider": "openai", "model": "gpt-4o-mini", "name": "GPT-4o mini" }
  },
  "tools": {
    "bash": {
      "default_timeout_sec": 120,
      "max_timeout_sec": 600,
      "spill_retention_days": 7
    }
  }
}
```

- `api_key`는 평문 입력 또는 `"$ENV_VAR"` / `"${ENV_VAR}"` 환경변수 참조를 지원하며 API 응답에 노출되지 않습니다.
- `auto_discover: true`인 프로바이더는 OpenAI 표준 `GET {base_url}/models`로 모델 목록을 자동 탐색해 `<provider>/<model_id>` 키로 병합합니다.
- `config.json` 수정 시 서버 재시작 없이 핫 리로드됩니다 (`server.addr` 변경만 재시작 필요). 문법/검증 오류가 있으면 경고 로그를 남기고 직전 정상 설정을 유지합니다.

## HTTP / SSE 엔드포인트

- `GET /` — 내장 웹 UI
- `GET /api/config` (`?refresh=1`) — 데이터 디렉터리, 작업 디렉터리, 활성 도구, 모델 목록(자동 탐색 포함)
- `GET /api/sessions` — 저장된 세션 목록 (`updated_at` 내림차순)
- `POST /api/sessions` — 새 세션 생성 (`{"model": "..."}` 선택)
- `GET /api/sessions/{id}` — 세션 메타데이터 및 대화 기록 조회
- `PATCH /api/sessions/{id}` — 세션 제목(`title`) 또는 모델(`model`) 변경
- `DELETE /api/sessions/{id}` — 세션 취소 및 디스크 삭제
- `POST /api/sessions/{id}/chat` — SSE(`text/event-stream`) 채팅 스트리밍
- `POST /api/sessions/{id}/cancel` — 실행 중인 에이전트 루프 및 하위 명령 취소
