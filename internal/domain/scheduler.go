package domain

import (
	"fmt"
	"sort"
	"strings"
)

const (
	// DefaultPreStandupBudgetMins is the fixed daily micro-sprint queue length.
	DefaultPreStandupBudgetMins = 20
	refreshPrimerDurationMins   = 5
	compressedDiffMinMins       = 10
	fastTrackDiffMinMins        = 5
	compressedDiffTrimMins      = 5
)

// EstimatedDaysRemaining returns the ceiling number of daily sessions required
// to finish all non-completed, non-skipped steps in path at dailyBudgetMins per
// day (defaulting to DefaultPreStandupBudgetMins when dailyBudgetMins <= 0).
func EstimatedDaysRemaining(path LearningPath, dailyBudgetMins int) int {
	if dailyBudgetMins <= 0 {
		dailyBudgetMins = DefaultPreStandupBudgetMins
	}
	remaining := 0
	for _, step := range path.Steps {
		if step.Status != StepCompleted && step.Status != StepSkipped {
			remaining += step.DurationMins
		}
	}
	if remaining <= 0 {
		return 0
	}
	return (remaining + dailyBudgetMins - 1) / dailyBudgetMins
}

// NextPreStandupSteps returns the next sequential pending or in-progress steps
// that fit within budgetMins (defaulting to 20 when budgetMins <= 0). If the
// first eligible step exceeds the budget on its own, it is still returned so
// the learner always has at least one actionable micro-sprint.
func NextPreStandupSteps(path LearningPath, budgetMins int) []LearningStep {
	if budgetMins <= 0 {
		budgetMins = DefaultPreStandupBudgetMins
	}

	candidates := make([]LearningStep, 0, len(path.Steps))
	for _, step := range path.Steps {
		if step.Status == StepPending || step.Status == StepInProgress {
			candidates = append(candidates, cloneStep(step))
		}
	}
	if len(candidates) == 0 {
		return nil
	}

	sort.SliceStable(candidates, func(i, j int) bool {
		return candidates[i].Order < candidates[j].Order
	})

	selected := make([]LearningStep, 0, len(candidates))
	usedMins := 0
	for _, step := range candidates {
		if len(selected) == 0 {
			selected = append(selected, step)
			usedMins += step.DurationMins
			if usedMins >= budgetMins {
				break
			}
			continue
		}
		if usedMins+step.DurationMins > budgetMins {
			break
		}
		selected = append(selected, step)
		usedMins += step.DurationMins
	}
	return selected
}

// RecalibratePath performs a guilt-free schedule recalibration after missedDays
// away from studying:
//   - missedDays <= 0: normalizes order and total minutes without changes.
//   - missedDays >= 1: inserts a 5-minute refresh primer before the next active
//     step if no pending/in-progress refresh step already exists.
//   - missedDays >= 2: compresses remaining pending diff steps by trimming
//     duration down to a minimum of 10 minutes.
//   - missedDays >= 4: fast-tracks low-priority pending diff steps (those not
//     referenced as prerequisites by any remaining active step) down to 5-minute
//     skims while keeping them pending so strict sequential progression is never
//     blocked by a skipped step.
//
// Order is renumbered 1..N, TotalMins is recalculated, and a human-readable
// summary is returned.
func RecalibratePath(path LearningPath, missedDays int) (LearningPath, string) {
	out := cloneLearningPath(path)

	sort.SliceStable(out.Steps, func(i, j int) bool {
		return out.Steps[i].Order < out.Steps[j].Order
	})

	if missedDays <= 0 {
		renumberAndRecalculate(&out)
		return out, "Welcome back — no missed days to recalibrate. Your path is right on track."
	}

	var (
		insertedRefresh bool
		trimmedDiffs    int
		fastTracked     int
	)

	firstActiveIdx := -1
	hasActiveRefresh := false
	for i, step := range out.Steps {
		if step.Status == StepPending || step.Status == StepInProgress {
			if firstActiveIdx == -1 {
				firstActiveIdx = i
			}
			if step.Type == StepTypeRefresh {
				hasActiveRefresh = true
			}
		}
	}

	// Step 1: Insert a 5-min refresh primer if missedDays >= 1 and none is pending.
	if missedDays >= 1 && firstActiveIdx >= 0 && !hasActiveRefresh {
		primer := LearningStep{
			ID:              uniqueStepID(out.Steps, "refresh-primer"),
			Order:           1,
			Title:           "5-Minute Mental Model Refresh",
			DurationMins:    refreshPrimerDurationMins,
			Type:            StepTypeRefresh,
			Prerequisites:   []string{},
			MentalModelNote: "No guilt for stepping away — skim your last completed concept and recall how it maps to your existing stack before diving back in.",
			KataPrompt:      "Re-run or mentally trace your most recent snippet and jot down one invariant you want to keep top of mind.",
			FeynmanQuestion: "In two sentences, what is the core mental model from your last completed step?",
			Status:          StepPending,
		}
		updated := make([]LearningStep, 0, len(out.Steps)+1)
		updated = append(updated, out.Steps[:firstActiveIdx]...)
		updated = append(updated, primer)
		updated = append(updated, out.Steps[firstActiveIdx:]...)
		out.Steps = updated
		insertedRefresh = true
	}

	// Step 2: Compress or fast-track pending diff steps when missedDays >= 2.
	// Never mark steps StepSkipped because strict sequential progression requires
	// every preceding chapter to be StepCompleted before later chapters unlock.
	if missedDays >= 2 {
		prereqRefs := activePrerequisiteSet(out.Steps)
		for i := range out.Steps {
			step := &out.Steps[i]
			if step.Status != StepPending || step.Type != StepTypeDiff {
				continue
			}

			if missedDays >= 4 {
				if _, isPrereq := prereqRefs[step.ID]; !isPrereq {
					if step.DurationMins > fastTrackDiffMinMins {
						step.DurationMins = fastTrackDiffMinMins
						fastTracked++
					}
					continue
				}
			}

			if step.DurationMins > compressedDiffMinMins {
				trimmed := step.DurationMins - compressedDiffTrimMins
				if trimmed < compressedDiffMinMins {
					trimmed = compressedDiffMinMins
				}
				step.DurationMins = trimmed
				trimmedDiffs++
			}
		}
	}

	renumberAndRecalculate(&out)

	parts := []string{
		fmt.Sprintf("Welcome back after %d %s — no guilt, your path has been recalibrated:", missedDays, pluralize(missedDays, "day", "days")),
	}
	if insertedRefresh {
		parts = append(parts, "added a 5-min refresh primer")
	}
	if trimmedDiffs > 0 {
		parts = append(parts, fmt.Sprintf("compressed %d diff %s", trimmedDiffs, pluralize(trimmedDiffs, "step", "steps")))
	}
	if fastTracked > 0 {
		parts = append(parts, fmt.Sprintf("fast-tracked %d low-priority diff %s to 5m", fastTracked, pluralize(fastTracked, "step", "steps")))
	}
	if !insertedRefresh && trimmedDiffs == 0 && fastTracked == 0 {
		parts = append(parts, "kept your existing steps ready to resume")
	}
	summary := strings.Join(parts, " ") + fmt.Sprintf(" (%d mins remaining/active).", out.TotalMins)
	return out, summary
}

func activePrerequisiteSet(steps []LearningStep) map[string]struct{} {
	refs := make(map[string]struct{})
	for _, step := range steps {
		if step.Status == StepSkipped {
			continue
		}
		for _, prereq := range step.Prerequisites {
			refs[prereq] = struct{}{}
		}
	}
	return refs
}

func renumberAndRecalculate(lp *LearningPath) {
	for i := range lp.Steps {
		lp.Steps[i].Order = i + 1
	}
	lp.RecalculateTotalMins()
}

func uniqueStepID(steps []LearningStep, base string) string {
	existing := make(map[string]struct{}, len(steps))
	for _, s := range steps {
		existing[s.ID] = struct{}{}
	}
	if _, ok := existing[base]; !ok {
		return base
	}
	for n := 2; ; n++ {
		candidate := fmt.Sprintf("%s-%d", base, n)
		if _, ok := existing[candidate]; !ok {
			return candidate
		}
	}
}

func cloneLearningPath(lp LearningPath) LearningPath {
	out := lp
	out.Steps = make([]LearningStep, len(lp.Steps))
	for i, step := range lp.Steps {
		out.Steps[i] = cloneStep(step)
	}
	return out
}

func cloneStep(step LearningStep) LearningStep {
	out := step
	if step.Prerequisites != nil {
		out.Prerequisites = make([]string, len(step.Prerequisites))
		copy(out.Prerequisites, step.Prerequisites)
	}
	return out
}

func pluralize(n int, singular, plural string) string {
	if n == 1 {
		return singular
	}
	return plural
}

// SyncUnfinishedStepsWithGaps updates the unfinished portion of path to match
// the current gaps while preserving all completed steps untouched. Existing
// unfinished steps whose concepts are still present in gaps are kept intact
// (preserving study sections and katas), removed gap concepts are dropped from
// unfinished steps, and newly added learn/diff concepts are appended before the
// capstone.
func SyncUnfinishedStepsWithGaps(path LearningPath, profile SkillProfile, gaps GapAnalysis) LearningPath {
	out := cloneLearningPath(path)

	sort.SliceStable(out.Steps, func(i, j int) bool {
		return out.Steps[i].Order < out.Steps[j].Order
	})

	completed := make([]LearningStep, 0, len(out.Steps))
	unfinished := make([]LearningStep, 0, len(out.Steps))
	var existingCapstone *LearningStep
	capstoneCompleted := false

	for _, step := range out.Steps {
		if step.Status == StepCompleted {
			completed = append(completed, step)
			if step.Type == StepTypeCapstone {
				capstoneCompleted = true
			}
			continue
		}
		if step.Type == StepTypeCapstone && existingCapstone == nil {
			cp := cloneStep(step)
			existingCapstone = &cp
			continue
		}
		unfinished = append(unfinished, step)
	}

	knownStack := strings.Join(profile.CurrentStack, ", ")
	if knownStack == "" {
		knownStack = "your current stack"
	}
	targetGoal := strings.TrimSpace(profile.TargetGoal)
	if targetGoal == "" {
		targetGoal = strings.TrimSpace(out.CapstoneProject)
	}
	if targetGoal == "" {
		targetGoal = "your target stack"
	}

	rebuilt := make([]LearningStep, 0, len(completed)+len(gaps.Items)+1)
	rebuilt = append(rebuilt, completed...)

	var prevID string
	if len(rebuilt) > 0 {
		prevID = rebuilt[len(rebuilt)-1].ID
	}

	usedUnfinished := make([]bool, len(unfinished))
	for _, item := range gaps.Items {
		if item.Status == ConceptStatusSkip {
			continue
		}
		if conceptCoveredBySteps(item.Concept, rebuilt) {
			continue
		}

		matchedIdx := -1
		for i, candidate := range unfinished {
			if usedUnfinished[i] {
				continue
			}
			if conceptCoveredBySteps(item.Concept, []LearningStep{candidate}) {
				matchedIdx = i
				break
			}
		}

		if matchedIdx >= 0 {
			usedUnfinished[matchedIdx] = true
			kept := cloneStep(unfinished[matchedIdx])
			if prevID != "" {
				kept.Prerequisites = []string{prevID}
			} else {
				kept.Prerequisites = []string{}
			}
			rebuilt = append(rebuilt, kept)
			prevID = kept.ID
			continue
		}

		stepType := StepTypeKata
		if item.Status == ConceptStatusDiff {
			stepType = StepTypeDiff
		}
		dur := item.EstimatedMins
		if dur < 10 {
			dur = 15
		}
		if dur > 25 {
			dur = 25
		}
		mappedFrom := strings.TrimSpace(item.MappedFrom)
		if mappedFrom == "" {
			mappedFrom = knownStack
		}
		reason := strings.TrimSpace(item.Reason)
		if reason == "" {
			reason = "required by your updated skill gap analysis"
		}
		prereqs := []string{}
		if prevID != "" {
			prereqs = []string{prevID}
		}

		stepID := uniqueStepID(rebuilt, "gap-"+slugStepToken(item.Concept))
		newStep := LearningStep{
			ID:            stepID,
			Order:         len(rebuilt) + 1,
			Title:         fmt.Sprintf("Bridge %s", item.Concept),
			DurationMins:  dur,
			Type:          stepType,
			Prerequisites: prereqs,
			MentalModelNote: fmt.Sprintf(
				"In %s, you rely on familiar patterns. In %s, focus on %s because %s.",
				mappedFrom,
				targetGoal,
				item.Concept,
				reason,
			),
			KataPrompt: fmt.Sprintf(
				"Write a minimal <=15-line working example exercising %s for %s and verify its output.",
				item.Concept,
				targetGoal,
			),
			FeynmanQuestion: fmt.Sprintf(
				"In two sentences, explain how %s differs from %s and when you would reach for it.",
				item.Concept,
				mappedFrom,
			),
			Status: StepPending,
		}
		rebuilt = append(rebuilt, newStep)
		prevID = stepID
	}

	if !capstoneCompleted {
		prereqs := []string{}
		if prevID != "" {
			prereqs = []string{prevID}
		}
		if existingCapstone != nil {
			existingCapstone.Prerequisites = prereqs
			rebuilt = append(rebuilt, *existingCapstone)
		} else {
			rebuilt = append(rebuilt, LearningStep{
				ID:              uniqueStepID(rebuilt, "step-capstone"),
				Order:           len(rebuilt) + 1,
				Title:           fmt.Sprintf("Capstone: %s", targetGoal),
				DurationMins:    20,
				Type:            StepTypeCapstone,
				Prerequisites:   prereqs,
				MentalModelNote: fmt.Sprintf("Combine the bridged concepts from %s into one end-to-end vertical slice for %s.", knownStack, targetGoal),
				KataPrompt:      fmt.Sprintf("Assemble the previous steps into a minimal runnable vertical slice for %s and confirm it passes a smoke test.", targetGoal),
				FeynmanQuestion: fmt.Sprintf("In two sentences, explain the main architectural trade-off in your %s vertical slice.", targetGoal),
				Status:          StepPending,
			})
		}
	}

	out.Steps = rebuilt
	renumberAndRecalculate(&out)
	return out
}

func slugStepToken(s string) string {
	var b strings.Builder
	lastDash := false
	for _, r := range strings.ToLower(strings.TrimSpace(s)) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			lastDash = false
		} else if !lastDash && b.Len() > 0 {
			b.WriteByte('-')
			lastDash = true
		}
		if b.Len() >= 24 {
			break
		}
	}
	res := strings.Trim(b.String(), "-")
	if res == "" {
		return "skill"
	}
	return res
}
