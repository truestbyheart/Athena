package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"athena/internal/agent"
	"athena/internal/config"
	"athena/internal/domain"
)

type evalGoal struct {
	ID      string              `json:"id"`
	Profile domain.SkillProfile `json:"profile"`
}

type goalResult struct {
	GoalID        string `json:"goal_id"`
	TargetGoal    string `json:"target_goal"`
	Passed        bool   `json:"passed"`
	UsedFallback  bool   `json:"used_fallback"`
	DurationMs    int64  `json:"duration_ms"`
	GapsValid     bool   `json:"gaps_valid"`
	GapsInGraph   bool   `json:"gaps_in_graph"`
	PathValid     bool   `json:"path_valid"`
	PrereqOrderOK bool   `json:"prereq_order_ok"`
	GapCoverageOK bool   `json:"gap_coverage_ok"`
	StepCount     int    `json:"step_count"`
	TotalMins     int    `json:"total_mins"`
	EstimatedDays int    `json:"estimated_days"`
	SkippedCount  int    `json:"skipped_count"`
	DiffCount     int    `json:"diff_count"`
	LearnCount    int    `json:"learn_count"`
	Error         string `json:"error,omitempty"`
}

type evalReport struct {
	Timestamp   time.Time    `json:"timestamp"`
	Model       string       `json:"model"`
	AgyBin      string       `json:"agy_bin"`
	Timeout     string       `json:"timeout"`
	TotalGoals  int          `json:"total_goals"`
	PassedGoals int          `json:"passed_goals"`
	Results     []goalResult `json:"results"`
}

func main() {
	goalsPath := flag.String("goals", "./eval/goals.json", "Path to fixed learner goals JSON")
	outPath := flag.String("out", "", "Path to write JSON evaluation report (default: eval/results/eval_<timestamp>.json)")
	filter := flag.String("filter", "", "Optional substring filter on goal id")
	timeoutFlag := flag.Duration("timeout", 0, "Per-goal timeout override (default: AGY_TIMEOUT / 2m)")
	allowFallback := flag.Bool("allow-fallback", false, "Allow deterministic fallback instead of failing on agy error")
	flag.Parse()

	cfg, err := config.Load()
	if err != nil {
		fmt.Fprintf(os.Stderr, "load config: %v\n", err)
		os.Exit(1)
	}
	timeout := cfg.AGYTimeout
	if *timeoutFlag > 0 {
		timeout = *timeoutFlag
	}

	graph, err := domain.LoadSkillGraph(cfg.SkillsGraphPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "load skill graph %q: %v\n", cfg.SkillsGraphPath, err)
		os.Exit(1)
	}

	rawGoals, err := os.ReadFile(*goalsPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "read goals %q: %v\n", *goalsPath, err)
		os.Exit(1)
	}
	var goals []evalGoal
	if err := json.Unmarshal(rawGoals, &goals); err != nil {
		fmt.Fprintf(os.Stderr, "decode goals %q: %v\n", *goalsPath, err)
		os.Exit(1)
	}

	wsRoot, err := os.MkdirTemp("", "athena-eval-*")
	if err != nil {
		fmt.Fprintf(os.Stderr, "create temp workspace root: %v\n", err)
		os.Exit(1)
	}
	defer func() { _ = os.RemoveAll(wsRoot) }()

	runner := agent.NewRunner(wsRoot, cfg.RuntimeSkillsDir, cfg.AGYBin, timeout, nil)
	runner.Model = cfg.AGYModel
	runner.Effort = cfg.AGYEffort
	runner.Mode = cfg.AGYMode
	runner.DisableFallback = !*allowFallback

	now := time.Now().UTC()
	report := evalReport{
		Timestamp: now,
		Model:     cfg.AGYModel,
		AgyBin:    cfg.AGYBin,
		Timeout:   timeout.String(),
	}

	for _, g := range goals {
		if f := strings.TrimSpace(*filter); f != "" && !strings.Contains(strings.ToLower(g.ID), strings.ToLower(f)) {
			continue
		}
		report.TotalGoals++
		res := runGoal(context.Background(), runner, graph, g, *allowFallback)
		if res.Passed {
			report.PassedGoals++
		}
		report.Results = append(report.Results, res)
		status := "PASS"
		if !res.Passed {
			status = "FAIL"
		}
		fmt.Printf("[%s] %-24s steps=%d mins=%d days=%d ms=%d fallback=%t",
			status, res.GoalID, res.StepCount, res.TotalMins, res.EstimatedDays, res.DurationMs, res.UsedFallback)
		if res.Error != "" {
			fmt.Printf(" err=%s", res.Error)
		}
		fmt.Println()
	}

	targetOut := strings.TrimSpace(*outPath)
	if targetOut == "" {
		targetOut = filepath.Join("eval", "results", fmt.Sprintf("eval_%s.json", now.Format("20060102T150405Z")))
	}
	if err := os.MkdirAll(filepath.Dir(targetOut), 0o755); err != nil {
		fmt.Fprintf(os.Stderr, "mkdir results dir: %v\n", err)
		os.Exit(1)
	}
	encoded, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		fmt.Fprintf(os.Stderr, "marshal report: %v\n", err)
		os.Exit(1)
	}
	encoded = append(encoded, '\n')
	if err := os.WriteFile(targetOut, encoded, 0o644); err != nil {
		fmt.Fprintf(os.Stderr, "write report %q: %v\n", targetOut, err)
		os.Exit(1)
	}

	fmt.Printf("\nSummary: %d/%d passed (saved to %s)\n", report.PassedGoals, report.TotalGoals, targetOut)
	if report.TotalGoals == 0 {
		fmt.Fprintln(os.Stderr, "error: no goals matched the filter")
		os.Exit(1)
	}
	if report.PassedGoals < report.TotalGoals {
		os.Exit(1)
	}
}

func runGoal(ctx context.Context, runner *agent.Runner, graph *domain.SkillGraph, g evalGoal, allowFallback bool) goalResult {
	start := time.Now()
	res := goalResult{
		GoalID:     g.ID,
		TargetGoal: g.Profile.TargetGoal,
	}

	jobID := fmt.Sprintf("eval-%s-%d", g.ID, start.UnixNano())
	gaps, lp, usedFallback, err := runner.GeneratePath(ctx, "eval-runner", jobID, g.Profile, graph)
	res.DurationMs = time.Since(start).Milliseconds()
	res.UsedFallback = usedFallback
	if err != nil {
		res.Error = err.Error()
		return res
	}

	res.StepCount = len(lp.Steps)
	res.TotalMins = lp.TotalMins
	res.EstimatedDays = domain.EstimatedDaysRemaining(lp, domain.DefaultPreStandupBudgetMins)
	res.SkippedCount = gaps.SkippedCount
	res.DiffCount = gaps.DiffCount
	res.LearnCount = gaps.LearnCount

	var errs []string
	if e := gaps.Validate(); e == nil {
		res.GapsValid = true
	} else {
		errs = append(errs, "gaps.Validate: "+e.Error())
	}
	if e := gaps.ValidateAgainstGraph(graph); e == nil {
		res.GapsInGraph = true
	} else {
		errs = append(errs, "gaps.ValidateAgainstGraph: "+e.Error())
	}
	if e := lp.Validate(); e == nil {
		res.PathValid = true
	} else {
		errs = append(errs, "lp.Validate: "+e.Error())
	}
	if e := lp.ValidatePrerequisiteOrder(); e == nil {
		res.PrereqOrderOK = true
	} else {
		errs = append(errs, "lp.ValidatePrerequisiteOrder: "+e.Error())
	}
	if e := lp.ValidateGapCoverage(gaps); e == nil {
		res.GapCoverageOK = true
	} else {
		errs = append(errs, "lp.ValidateGapCoverage: "+e.Error())
	}

	if len(errs) > 0 {
		res.Error = strings.Join(errs, "; ")
	}
	res.Passed = (allowFallback || !usedFallback) && res.GapsValid && res.GapsInGraph && res.PathValid && res.PrereqOrderOK && res.GapCoverageOK
	return res
}
