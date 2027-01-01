---
name: design-tools
description: Design and review LLM tools for this repository's agent runtime. Use when you add or change a tool under internal/tool/, write a tool description or parameter schema, or review tool results and failure messages. Trigger on "new tool", "tool schema", "tool description", "tool error", or a change to the Tool interface or Registry.
---

# Design Tools

Use this skill to design a tool for the LLM agent in this repository. Use it also to review an existing tool, its description, or its failure messages. A tool is a contract between deterministic code and a non-deterministic model. Write the contract for the model, not for an API client.

## Modes

### Design a new tool

1. Read `internal/tool/tool.go`, the closest existing tool, and `internal/agent/prompt.go`.
2. Define the task that the model must complete. Do not wrap one API endpoint. Find the steps that the model repeats, and put them in one tool.
3. Select the name and the parameters. Apply the rules in `Tool Design Rules`.
4. Write `Spec()` and `Execute()` in a new file under `internal/tool/`.
5. Add guidelines in `buildGuidelinesSection` when the tool replaces a shell command or overlaps with another tool.
6. Add a test for each failure contract. Run `make test` and `make lint`.

### Review a tool

1. Read the tool file, `Spec()`, and the tests.
2. Check the tool against `Tool Design Rules`. Check each failure path against `Failure Message Policy`.
3. Report only the violations. Give the file, line, and a concrete fix for each violation.
4. If the user asks for fixes, apply them and run `make test` and `make lint`.

## Tool Design Rules

### Select the tools

- Build one tool for a workflow, not one tool for each API endpoint. For example, a tool that finds an open slot and books a meeting is better than three separate tools.
- Keep one clear purpose for each tool. Remove or merge a tool that overlaps with another tool.
- Put related tools under one name pattern. Use the same verb for the same action in all tools.
- Prefer a targeted search or read over a tool that returns a full list. Return only the data that the model needs for the next step.

### Name and schema

- Use clear, specific parameter names. Write `path`, not `p`. Write `old_text`, not `old`.
- Write parameters as a JSON Schema object in a Go map. Set `type`, `description`, and `required`.
- Give each default value and each maximum value in the parameter description. Do not hide a default in code only.
- Do not add a parameter that the tool does not use. Do not accept a field that is not in the schema.
- Use a strict data model. Reject an unknown field and name the allowed fields in the failure message.

### Write descriptions

- Write the description for a new team member. State what the tool does and when to use it.
- Name the tool that the model must use instead when a different tool is better.
- State the facts that the model cannot see: limits, truncation, side effects, path rules, and output format.
- Keep the description short and accurate. A small change in a description can change tool selection.

### Design results

- Return high-signal data. Do not return internal identifiers or fields that the model cannot use.
- Add pagination, a filter, a range, or a limit when the output can be large. Give a safe default value.
- Add a truncation note at the end when the output is cut. Tell the model how to get the remaining data.
- Keep the cut note in the last line and in square brackets. Keep the output as valid UTF-8.
- An empty result is not a failure. Return `(empty file)`, `(empty directory)`, `(no output)`, or `No matches found` with `IsError: false`.
- Set `IsError: true` for a failure. Do not report a failure in the text with `IsError: false`.

## Failure Message Policy

The model reads the message and must recover from it without human help. Use one short plain-text message. State what failed, the value or path that caused the failure, and the next action. Give no `Error:` prefix, no JSON wrapper, and no stack trace.

- Write in active voice. Use the field name, path, or value that caused the failure.
- Give one action when the model can correct the problem. Do not write "try again".
- Keep a partial output before the failure. Put the failure note in the last line and in square brackets.
- Use the distinct message for each failure type in the table below.
- Keep a fixed agent-side note when a tool call does not complete: `[cancelled before it ran]`, `[not run: <reason>]`, or `[not run: the run ended before a result was recorded]`.

| Situation | Message |
| --- | --- |
| Unknown tool | `unknown tool "foo"; available tools: edit, read, rg, shell, write` |
| Malformed JSON | `invalid arguments: malformed JSON at byte N` |
| Wrong type | `invalid arguments: limit must be an integer` |
| Unknown field | `invalid arguments: unknown field "foo" (allowed: path, offset, limit)` |
| Missing required value | `path is required` |
| Empty required value | `old_text is required` |
| Recoverable check | `old_text not found in <path>; read the file and copy the exact text` |
| OS or process error | `stat <path>: <error>` |
| Timeout | partial output + `[Command timed out after Ns]` |
| Cancel | partial output + `[Command cancelled]` |
| Non-zero exit | output + `[Exit code: N]` |
| Truncation | `[Output truncated; ...]` in the last line, with the next action |
| Empty result, not a failure | `(empty file)`, `(empty directory)`, `(no output)`, `No matches found` |

Decode tool arguments with `decodeArgs(raw, &args)` in `internal/tool/tool.go`. `decodeArgs` rejects unknown fields and maps JSON errors to the messages in the table. Do not call `json.Unmarshal` directly in a tool.

## goru Tool Layer

- Interface: `Tool` in `internal/tool/tool.go` has two methods. `Spec()` returns `llm.ToolSpec`. `Execute(ctx, raw)` returns `Result`.
- Result: `Result` has `Output string` and `IsError bool`. The agent sends `Output` to the model and uses `IsError` for the transcript and the event stream.
- Registry: use `NewRegistry(tools...)`. `Names()` keeps the registration order. `Specs()` is the only source for tool descriptions in the system prompt.
- Prompt: `buildSystemPrompt` in `internal/agent/prompt.go` builds the `<tools>` section from `Registry.Specs()`. Do not add a second description map.
- Guidelines: `buildGuidelinesSection` selects a tool by its spec name. Add a guideline when a new tool replaces a shell command or overlaps with another tool.
- Helpers: use `resolvePath`, `truncateHead`, `truncateTail`, and `decodeArgs` from `internal/tool/tool.go`, and `TrimHeadUTF8`, `TrimTailUTF8`, `SliceUTF8`, and `UTF8PrefixLen` from `internal/textutil`. Do not write a new path, truncation, or bounded UTF-8 helper in a tool file.
- Errors: use `Result{Output: ..., IsError: true}`. Do not return an empty output for a failure. Do not hide a failure in an error-free result.
- Tests: extend the existing tool test file. Each test must cover one realistic failure. Check `IsError`, the message, and that the failure did not change any state.
- Limits: Go code uses only the standard library. Keep each file and module under the repository lint limits.

## Priority

- The instruction of the user wins over this skill.
- The behavior contracts in code, tests, and lint messages win over this skill. Note the deviation one time, then continue.
- `AGENTS.md` rules are mandatory. Use English in repository files. Do not add implicit fallbacks.

## Attribution

This skill synthesizes Anthropic's "Writing effective tools for agents — with agents" and public MCP tool design guides. The rules are restated for this repository and are not copied from the source text.
