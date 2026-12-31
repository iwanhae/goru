---
name: issue-writing
description: Write, rewrite, and review GitHub issues for this repository from observed evidence. Use when the user asks to file, create, update, or rewrite an issue, a bug report, or an enhancement request, or to convert investigation findings to an issue. Trigger on "이슈", "버그 리포트", "file issue", "create issue", "rewrite issue", or "make an issue".
---

# Issue Writing

Write a clear GitHub issue from observed evidence. Use `gh` to create or edit issues. Write the issue in ASD-STE100 Simplified Technical English. Apply the `writing` skill rules to all prose. Follow the instruction of the user when it conflicts with this skill.

## Workflow

1. Read `gh issue list --state all --limit 20` to find related issues. Add `Related: #N` for related issues. Keep separate problems in separate issues when the user asks for separate issues.
2. Collect evidence before you write:
   - Reproduce the failure when possible. Record the command, the API request, the status code, and the response.
   - For a live session, read `GET /api/sessions/<id>` and `$HOME/.goru/sessions/<id>.jsonl`. Use UTC timestamps.
   - Find each code path that controls the behavior. Record the file and the line range.
   - Separate a proven cause from a hypothesis. Put only proven facts in `Observed behavior`. Write an unproven cause as a hypothesis in `Context` or `Desired direction`.
   - Do not change the product during the investigation unless the user asks for a fix.
3. Select the label. Use `bug` for wrong behavior. Use `enhancement` for new behavior or a design change.
4. Write the title. Name the failure and the scope in one line. Do not use a vague title such as "Session problem". Do not start the title with "Fix".
5. Write the body with the sections in `Body Template`. Omit a section only when it has no useful content. Keep the section order.
6. Write the body to a temporary file. Create the issue with `gh issue create --title "..." --label bug --body-file <path>`. For an edit, run `gh issue edit <number> --title "..." --body-file <path>`. Do not put the body in a shell argument.
7. Run `gh issue view <number>` and check the result.

## Body Template

```markdown
## Context

[The system behavior in question. Cite the code paths and the line numbers that establish the cause.]

## Observed behavior

[The facts from the reproduction or the live session. Use UTC timestamps, IDs, endpoints, and exact text.]

## Why this is a problem

- [User impact, cost, contract violation, or failed invariant.]

## Reproduction

1. [Step.]

## Desired direction

- [The behavior contract that must hold. Do not write a full implementation plan.]

## References

- `path/to/file.go:line`

Related: #N
```

## Content Rules

### Context

- State how the system works before the failure. Cite the code or the storage path.
- Include the condition that triggers the failure.
- Do not prescribe a fix.

### Observed behavior

- Use a vertical list in time order when the sequence matters.
- Write UTC timestamps in backticks: `15:14:17`.
- Include session IDs, task IDs, tool names, HTTP statuses, and exact error text.
- State what the evidence proves. For example: "This was not the cancel endpoint: child `99f10fae0eae4bbe` continued to run."
- Do not write speculation without a label.

### Why this is a problem

- Explain the impact on the user or the system. Explain the violated contract or invariant.
- Keep each bullet to one problem. Do not repeat `Observed behavior`.

### Reproduction

- Write numbered steps. Start each step with a verb. State a required condition before the step that uses it.
- Give one minimal path. Do not add optional background setup.

### Desired direction

- State the required behavior. Use `must` for a requirement and `can` for a capability.
- Do not give a line-by-line implementation plan.

### References

- List file paths and line ranges in backticks. Use `path:line` or `path:start-end`.
- Add `Related: #N` for related issues.

## Style

- Apply the `writing` skill to each sentence.
- Use active voice. Use short sentences. Keep each description at 25 words or fewer.
- Use one term for one concept in the whole issue. Keep code identifiers for status values and tool names.
- Do not use contractions, idioms, metaphors, slang, or phrasal verbs.
- Avoid `-ing` forms when a clear verb exists.
- Put the condition first. For example: "If the stream closes, the run ends."
- Keep all technical facts, limits, numbers, and identifiers exact.
- Write in English for issue titles and bodies.

## Review Checklist

1. Does the title name the failure and the scope?
2. Does each cause claim cite a code path or an observation?
3. Does the timeline use UTC timestamps and exact artifacts?
4. Does `Why this is a problem` state the user or system impact?
5. Does `Reproduction` use numbered steps with no filler?
6. Does each sentence use active voice and 25 words or fewer?
7. Are all code identifiers, paths, timestamps, and statuses unchanged?

## Priority

- The instruction of the user wins, including language, length, and requested sections.
- Apply the `writing` skill rules to all prose. Keep code identifiers, commands, paths, and quoted output in their original form.
- Keep technical facts exact. Do not remove a limit, a condition, or a consequence to shorten the text.
