package ui

import (
	"strings"

	"athena/internal/domain"
)

func conceptBadgeClass(status domain.ConceptStatus) string {
	switch status {
	case domain.ConceptStatusSkip:
		return "bg-emerald-500/15 text-emerald-300 border-emerald-500/30"
	case domain.ConceptStatusDiff:
		return "bg-amber-500/15 text-amber-300 border-amber-500/30"
	case domain.ConceptStatusLearn:
		return "bg-indigo-500/15 text-indigo-300 border-indigo-500/30"
	default:
		return "bg-slate-800 text-slate-300 border-slate-700"
	}
}

func stepTypeBadgeClass(t domain.StepType) string {
	switch t {
	case domain.StepTypeDiff:
		return "bg-amber-500/15 text-amber-300 border-amber-500/30"
	case domain.StepTypeKata:
		return "bg-cyan-500/15 text-cyan-300 border-cyan-500/30"
	case domain.StepTypeTest:
		return "bg-violet-500/15 text-violet-300 border-violet-500/30"
	case domain.StepTypeCapstone:
		return "bg-indigo-500/15 text-indigo-300 border-indigo-500/30"
	case domain.StepTypeRefresh:
		return "bg-sky-500/15 text-sky-300 border-sky-500/30"
	default:
		return "bg-slate-800 text-slate-300 border-slate-700"
	}
}

func stepStatusBadgeClass(s domain.StepStatus) string {
	switch s {
	case domain.StepCompleted:
		return "bg-emerald-500/15 text-emerald-300 border-emerald-500/30"
	case domain.StepInProgress:
		return "bg-cyan-500/15 text-cyan-300 border-cyan-500/30"
	case domain.StepSkipped:
		return "bg-slate-800 text-slate-400 border-slate-700 line-through"
	default:
		return "bg-slate-800 text-slate-300 border-slate-700"
	}
}

func riskBadgeClass(risk string) string {
	switch strings.ToLower(strings.TrimSpace(risk)) {
	case "high":
		return "bg-rose-500/15 text-rose-300 border-rose-500/30"
	case "medium":
		return "bg-amber-500/15 text-amber-300 border-amber-500/30"
	default:
		return "bg-emerald-500/15 text-emerald-300 border-emerald-500/30"
	}
}

func reorderedStepIDsCSV(steps []domain.LearningStep, i, j int) string {
	if len(steps) == 0 {
		return ""
	}
	ids := make([]string, len(steps))
	for idx, s := range steps {
		ids[idx] = s.ID
	}
	if i >= 0 && i < len(ids) && j >= 0 && j < len(ids) {
		ids[i], ids[j] = ids[j], ids[i]
	}
	return strings.Join(ids, ",")
}

func completedStepCount(steps []domain.LearningStep) int {
	n := 0
	for _, s := range steps {
		if s.Status == domain.StepCompleted {
			n++
		}
	}
	return n
}

func preStandupTotalMins(steps []domain.LearningStep) int {
	total := 0
	for _, s := range steps {
		total += s.DurationMins
	}
	return total
}
