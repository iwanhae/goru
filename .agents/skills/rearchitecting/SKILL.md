---
name: rearchitecting
description: Treat a bug or failure as evidence that the current architecture rests on a wrong assumption. Recover hidden assumptions, redefine them from the issue and the domain, and derive the simplest structure they entail, allowing breaking changes and large rewrites. Use when asked for root-cause analysis, fundamental redesign, or when a local fix keeps exposing a structural problem. Trigger on "근본 원인", "구조적 문제", "아키텍처 개선", "재설계", "rearchitect", "wrong assumption", "root cause", or "architecture redesign".
---

# Rearchitecting

An issue is not only a local defect. It is evidence that an assumption behind the current structure is false. The current code, persistence format, API, UI, and tests show what the old architecture assumed. They are not requirements.

Do not repair the symptom inside the old assumptions. Recover the assumptions, redefine them from the issue and the domain, and derive the simplest structure that follows from them. Breaking changes are expected. Preserve real user requirements, not implementation accidents.

By default, analyze and design only. Change files only when the user asks for implementation.

## Workflow

### 1. Gather evidence

- Collect the observed failure, related code paths, existing tests, and constraints from the user.
- Separate evidence from hypotheses. Do not start a fix before you know which assumption failed.
- State the requested scope: diagnosis, design, or implementation.

### 2. Recover the hidden assumptions

Read the code, persistence, API, UI, and tests. Write the assumptions that the current structure makes. Each assumption must be a sentence that the current code treats as true.

Ask:
- Where does the code assume that truth lives? Is memory, the store, or the transport the source of truth?
- Who owns lifecycle, cancellation, and recovery?
- What does the code assume is durable, and what does it assume is temporary?
- Which facts must stay consistent? Does the code make that change atomic?
- Who can observe or consume a result? Does observation change state?
- What does the code assume about transport, disconnects, restarts, and failures?
- Which compatibility or migration layers exist, and why?
- Which tests encode an implementation assumption instead of a user contract?

Write an Assumption Ledger:

| Assumption in current design | What the issue proves | Correct assumption | Mechanism that exists only for the old assumption |
| --- | --- | --- | --- |

### 3. Redefine the assumptions from the issue

- Mark each assumption that the evidence disproves.
- Write the assumptions that must be true from the domain and the user requirement.
- Justify each new assumption with evidence or a requirement. Do not keep an assumption because the current code uses it.
- Example: "The HTTP request owns the run" becomes "The runtime owns the run. The transport only observes it."
- Example: "A read operation cannot consume a result" becomes "Showing a final result and recording that the parent consumed it are one fact."

### 4. Derive the simplest structure from a blank page

Ignore the current implementation. Use only the corrected assumptions and the feature requirements.

- Define the domain concepts, state, ownership, persistence, transitions, observation, and recovery that the assumptions require.
- Give each fact one owner and one persisted form.
- Give each lifecycle one owner.
- Do not add a second execution path for the same concept.
- Do not add restore, repair, or suppress paths unless the new assumptions require them.
- Derive recovery as replay of persisted state.
- Make every run observable.
- Describe the result with type sketches, ownership, state transitions, and invariants.

### 5. Test the simplicity

A simple target structure must pass these checks:

- A new engineer can explain the whole flow in one short paragraph.
- No operation has two execution paths.
- No fact is copied between memory and storage with manual synchronization.
- Intermediate flags and states such as `claimed`, `pending`, `suppress*`, `restore*`, or `needLoad` have a clear reason to exist.
- No failure path needs a manual rollback function.
- The UI does not guess server state from local transport state.
- The proposal deletes more mechanisms than it adds. Reject a proposal that moves the complexity to another layer.

### 6. Request independent derivations when the problem is large

For a large problem, start two or three subagents. Give each subagent the corrected assumptions and the feature requirements. Do not give the current implementation as a required shape. Make the work read-only.

Use different lenses, for example:
- state machine and ownership
- radical deletion and the smallest model
- contracts, observation, and recovery

If the models converge, the assumptions are strong. If they diverge, an assumption is still open. Compare the results and write one target model.

### 7. Compare the target with the current structure

List the real change that the target model requires:

- Mechanisms, fields, states, paths, and restore logic to delete
- Storage formats, APIs, UI state, configuration, and commands to break
- Tests to delete or rewrite, and the old assumption each test encoded
- User-visible behavior that changes on purpose
- Invariants to enforce by types, single entry points, lint rules, or contract tests
- A staged path where each stage has value on its own. Do not keep a compatibility layer or a second model for an old assumption.

## Output Contract

Report the result in this order:

1. **Falsified assumptions** — the assumptions that the issue disproves.
2. **Corrected assumptions** — the assumptions that the issue and the domain require.
3. **Target structure** — the simplest model, with types, ownership, and state transitions.
4. **Why this is simpler** — the concepts that disappear and the result of the simplicity checks.
5. **Invariants** — the rules that make the failure class impossible, and how the code enforces them.
6. **Breaking changes** — storage, API, UI, and test contracts to break or remove.
7. **Staged path** — steps with independent value and no compatibility layer.
8. **Risks and open assumptions** — what still needs a decision.

## Guardrails

- Do not treat the current implementation as a requirement. It is evidence of the old assumptions.
- Do not add a guard for the symptom when the assumption is wrong.
- Do not add a migration layer unless the user asks for compatibility.
- Prefer deletion over a new abstraction. Reject a proposal that moves complexity to another layer.
- Do not leave duplicate state, duplicate execution paths, or manual restore steps.
- Explain each deletion by the old assumption that caused it.
- Keep real user requirements: features, safety, and observability. Break implementation shape, not the feature.
- Keep repository rules: `AGENTS.md`, code, tests, and lint messages.
- Change files only when the user asks for implementation.

## Priority

- The user's explicit instruction wins.
- The repository's code, tests, lint messages, and `AGENTS.md` rules win over this skill. Note the deviation once, then continue.
- Keep repository files in English.
