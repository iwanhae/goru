---
name: rearchitecting
description: Treat a bug or failure as evidence that the current architecture rests on a wrong premise or a misread requirement. Recover the hidden premises, restate the real requirements, and derive the simplest structure they entail, allowing breaking changes and large rewrites. Use when asked for root-cause analysis, fundamental redesign, or when a local fix keeps exposing a structural problem. Trigger on "근본 원인", "구조적 문제", "아키텍처 개선", "재설계", "rearchitect", "wrong premise", "misread requirement", "root cause", or "architecture redesign".
---

# Rearchitecting

An issue is not only a local defect. It is evidence that the current architecture rests on a false premise or a misread requirement.

The goal is not a better architecture for its own sake. The goal is to recover the real requirements and true premises, then derive the simplest structure that follows from them. The current code, persistence format, API, UI, and tests show what the old architecture assumed. They are not requirements. Breaking changes are acceptable because the structure is a consequence, not a requirement.

Do not repair the symptom inside the false premises. Separate the real requirement from the old structure, recover the true premises, and derive the simplest structure from them. Preserve real user requirements, not implementation accidents.

By default, analyze and design only. Change files only when the user asks for implementation.

## Workflow

### 1. Gather evidence

- Collect the observed failure, related code paths, existing tests, and constraints from the user.
- Separate evidence from hypotheses. Do not start a fix before you know which premise failed or which requirement was misread.
- State the requested scope: diagnosis, design, or implementation.

### 2. Recover the hidden premises and requirement interpretations

Read the code, persistence, API, UI, and tests. Write the premises that the current structure makes. Each premise must be a sentence that the current code treats as true. Write also the requirement that the code believes it serves.

Ask:
- Where does the code assume that truth lives? Is memory, the store, or the transport the source of truth?
- Who owns lifecycle, cancellation, and recovery?
- What does the code assume is durable, and what does it assume is temporary?
- Which facts must stay consistent? Does the code make that change atomic?
- Who can observe or consume a result? Does observation change state?
- What does the code assume about transport, disconnects, restarts, and failures?
- Which compatibility or migration layers exist, and why?
- Which requirement does the code believe it serves? Is that the real requirement or an implementation constraint?
- Which tests encode an implementation premise instead of a user contract?

Write a Premise Ledger:

| Premise or requirement interpretation | What the evidence shows | True premise or real requirement | Mechanism that exists only for the false premise |
| --- | --- | --- | --- |

### 3. Redefine premises and restate the real requirements

- Mark each premise that the evidence disproves and each requirement interpretation that conflicts with the real user need.
- Write the real requirements from the domain, the user request, and the observed behavior. Keep each requirement as an observable contract, not an implementation shape.
- Write the premises that must be true to satisfy the real requirements. Justify each premise with evidence or a requirement. Do not keep a premise because the current code uses it.
- Example: the premise "The HTTP request owns the run" becomes "The runtime owns the run. The transport only observes it."
- Example: the interpretation "A read operation must not change state" becomes "Showing a final result and recording that the parent consumed it are one fact."

### 4. Derive the simplest structure from a blank page

Ignore the current implementation. Use only the real requirements and the true premises.

- Define the domain concepts, state, ownership, persistence, transitions, observation, and recovery that the requirements and premises require.
- Give each fact one owner and one persisted form.
- Give each lifecycle one owner.
- Do not add a second execution path for the same concept.
- Do not add restore, repair, or suppress paths unless the true premises require them.
- Derive recovery as replay of persisted state.
- Make every run observable.
- Describe the result with type sketches, ownership, state transitions, and invariants.

### 5. Test the simplicity

A simple target structure must pass these checks:

- Each real requirement maps to one observable contract.
- No mechanism exists only because of a false premise or a misread requirement.
- A new engineer can explain the whole flow in one short paragraph.
- No operation has two execution paths.
- No fact is copied between memory and storage with manual synchronization.
- Intermediate flags and states such as `claimed`, `pending`, `suppress*`, `restore*`, or `needLoad` have a clear reason to exist.
- No failure path needs a manual rollback function.
- The UI does not guess server state from local transport state.
- The proposal deletes more mechanisms than it adds. Reject a proposal that moves the complexity to another layer.

### 6. Request independent derivations when the problem is large

For a large problem, start two or three subagents. Give each subagent the real requirements and the true premises. Do not give the current implementation as a required shape. Make the work read-only.

Use different lenses, for example:
- state machine and ownership
- radical deletion and the smallest model
- contracts, observation, and recovery

If the models converge, the requirements and premises are strong. If they diverge, a premise or requirement is still open. Compare the results and write one target model.

### 7. Compare the target with the current structure

List the real change that the target model requires:

- Mechanisms, fields, states, paths, and restore logic to delete
- Storage formats, APIs, UI state, configuration, and commands to break
- Tests to delete or rewrite, and the false premise or misread requirement each test encoded
- User-visible behavior that changes on purpose
- Invariants to enforce by types, single entry points, lint rules, or contract tests
- A staged path where each stage has value on its own. Do not keep a compatibility layer or a second model for a false premise.

## Output Contract

Report the result in this order:

1. **Falsified premises and misread requirements** — the premises the issue disproves and the requirements it shows were misread.
2. **Real requirements and true premises** — what the system must do, and what must be true to do it.
3. **Target structure** — the simplest model, with types, ownership, and state transitions.
4. **Why this is simpler** — the concepts that disappear and the result of the simplicity checks.
5. **Invariants** — the rules that keep the real requirements true and make the failure class impossible, and how the code enforces them.
6. **Breaking changes** — storage, API, UI, and test contracts to break or remove.
7. **Staged path** — steps with independent value and no compatibility layer.
8. **Risks and open premises or requirements** — what still needs a decision.

## Guardrails

- Do not treat the current implementation as a requirement. It is evidence of the old premises.
- Separate real requirements from implementation constraints. Do not harden a misread requirement.
- Do not add a guard for the symptom when the premise is false.
- Do not add a migration layer unless the user asks for compatibility.
- Prefer deletion over a new abstraction. Reject a proposal that moves complexity to another layer.
- Do not leave duplicate state, duplicate execution paths, or manual restore steps.
- Explain each deletion by the false premise or misread requirement that caused it.
- Keep real user requirements: features, safety, and observability. Break implementation shape, not the feature.
- Keep repository rules: `AGENTS.md`, code, tests, and lint messages.
- Change files only when the user asks for implementation.

## Priority

- The user's explicit instruction wins.
- The repository's code, tests, lint messages, and `AGENTS.md` rules win over this skill. Note the deviation once, then continue.
- Keep repository files in English.
