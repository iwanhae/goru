---
name: writing
description: Write and edit prose in ASD-STE100 Simplified Technical English. Use when you write or review documentation, skill files, commit messages, pull request text, issue text, or UI copy. Trigger on "write", "rewrite", "edit text", "simplify", "clarify", or "STE-100".
---

# Writing

Write prose in ASD-STE100 Simplified Technical English. Keep the meaning intact. Make the text easy to read for a person who does not know the context. This skill applies to prose only. Keep code identifiers, commands, and file paths in their original form.

## Rules

- Use short sentences. Write 20 words or fewer for an instruction. Write 25 words or fewer for a description.
- Use the active voice. Use the imperative mood for an instruction.
- Put one instruction in each sentence. Put a procedure in a vertical list.
- Use one word for one meaning. Use the same term across the whole text.
- Use common, approved words. Do not use idioms, metaphors, slang, or phrasal verbs.
- Avoid `-ing` forms when a clear alternative exists. Use a `that` or `which` clause, or write a second sentence.
- Use `must` for a requirement. Use `can` for a capability. Do not use `should` when the rule is not optional.
- Do not omit words such as "the", "a", or "that" to shorten a sentence. Keep the grammar correct.
- Put the condition first, then the action. For example: "If the file is missing, return an error."
- Write the reason before the result. Do not make the reader guess the context.
- Use a colon before a list or an example. Use a table when the data has two or more columns.
- Do not use contractions. Do not use `e.g.` or `i.e.`; write "for example" or "that is".
- Define a technical name at the first use when a new reader may not know it.

## Review

1. Find each sentence that has more than 25 words. Split it.
2. Find each passive sentence. Rewrite it in the active voice when the actor is known.
3. Find each `-ing` form, idiom, or phrasal verb. Replace it with a clear verb.
4. Find each pair of words that describe the same thing. Keep one term.
5. Read the text again. Keep the original meaning and the original facts.

## Priority

- The instruction of the user wins over this skill.
- Code, tests, and lint messages are the behavior contracts. Do not change their content to satisfy a style rule.
- Keep technical facts exact. Do not remove a limit, a condition, or a consequence to make the text shorter.
