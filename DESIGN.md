# Design System: Athena — Crisp Slate Certification Runner

**Direction:** Modern EdTech & Technical Certification Exam Platform (inspired by CodeSignal, Coursera, and Dribbble Certification Runners).

## Color Palette
| Token | Hex | Role |
| :--- | :--- | :--- |
| `canvas` | `#F7F8FA` | Cool light-slate workspace background |
| `surface` | `#FFFFFF` | Elevated cards, navbars, question stages |
| `border` | `#E2E8F0` | 1px crisp neutral dividers (`slate-200`) |
| `ink` | `#0F172A` | Primary headings & body copy (`slate-900`) |
| `muted` | `#64748B` | Secondary labels & metadata (`slate-500`) |
| `cobalt` | `#2563EB` | Primary actions, active rings, selected tabs (`blue-600`) |
| `cobalt-dark` | `#1D4ED8` | Primary hover & focus (`blue-700`) |
| `cobalt-soft` | `#EFF6FF` | Selected MCQ option & active step tint (`blue-50`) |
| `emerald` | `#10B981` | Answered questions, mastered concepts, passed status |
| `amber` | `#F59E0B` | Flagged for review, partial mastery, unanswered warnings |
| `rose` | `#EF4444` | Missing concepts, `<5m` timer alert, errors |
| `ide-bg` | `#0F172A` | Split-pane coding editor & live CLI trace surface |

## Typography
- **UI & Headings:** `Inter` (`font-sans`) — clean geometric sans-serif, zero serifs.
- **Timers, Code & Scores:** `JetBrains Mono` (`font-mono`, `tabular-nums`).

## Core Exam Ergonomics
- **3-Step Onboarding Wizard** (`1. Developer Profile` → `2. Stack & Languages` → `3. Goal & Exam Length`).
- **Single-Question Focus Exam Runner** (`← Previous` / `Next →`, jump-to-question rail, linear progress bar, `01:30:00` countdown HUD, and **Guarded Submit Confirmation Modal**).
- **Split-Pane Coding Workbench** (problem statement + constraints on left, dark IDE editor on right).
