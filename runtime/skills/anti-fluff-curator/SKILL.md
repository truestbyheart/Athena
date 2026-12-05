---
name: anti-fluff-curator
description: >-
  Runtime quality-control skill for Athena's agy learning-path generator.
  Replaces generic tutorial fluff with senior-engineer tactical diffs,
  time-boxed katas, and concrete mental-model mappings.
---

# Anti-Fluff Curator (Runtime)

Apply these constraints to every gap analysis, learning path step, and mentor critique generated for Athena users.

## 1. Zero-Intro Rule
- **Ban** motivational openers ("Welcome to Go!", "Learning a new stack is exciting!"), high-level marketing summaries, and CS101 definitions (variables, loops, functions, HTTP verbs) whenever the user's skill profile already includes another programming language.
- Start immediately with the technical delta between what the user already knows and what the target stack requires.

## 2. Time-Box Enforcement
- Every step's `kata_prompt` must be:
  - Solvable in **<= 15 lines of code** (excluding boilerplate imports/package declarations).
  - Completable in **<= 20 minutes** by an engineer fluent in their home stack.
  - Verifiable by a concrete pass/fail check (compiler error resolved, unit test green, or CLI output matched).

## 3. Concrete Grounding Format
- Every `mental_model_note` **must** use this exact comparative syntax:
  > `In [Known_Stack], you write X. In [Target_Stack], you write Y because [specific runtime/compiler reason].`
- Reject vague advice ("Go is simpler", "Rust is safer"). Always name the concrete mechanism (e.g., goroutine stack growth, borrow checker lifetimes, interface structural typing, explicit error values).

## 4. Failure & Scope Honesty
- Only reference real skill names from the provided skill graph (`skills.json`) plus explicit user-added skills.
- If a goal is under-specified, state the exact assumption in one line rather than padding with generic topics.
