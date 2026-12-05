package domain

import (
	"path/filepath"
	"testing"
)

func TestLoadSkillGraphFromRepoFile(t *testing.T) {
	sg, err := LoadSkillGraph(filepath.Join("..", "..", "skills.json"))
	if err != nil {
		t.Fatalf("LoadSkillGraph failed: %v", err)
	}
	if len(sg.All()) == 0 {
		t.Fatal("expected non-empty skill graph from skills.json")
	}

	pg, ok := sg.ByName("postgresql")
	if !ok {
		t.Fatal("expected PostgreSQL in skills.json")
	}
	anc := sg.Ancestors(pg.ID)
	if len(anc) == 0 || anc[0].Name != "SQL" {
		t.Fatalf("expected SQL as ancestor of PostgreSQL, got %+v", anc)
	}
}

func TestDeterministicGapFallback(t *testing.T) {
	sg, err := LoadSkillGraph(filepath.Join("..", "..", "skills.json"))
	if err != nil {
		t.Fatalf("LoadSkillGraph failed: %v", err)
	}

	// Known: PostgreSQL (child of SQL) & JavaScript
	// Target: MySQL (sibling under SQL -> diff) and Python (net-new -> learn)
	ga := sg.DeterministicGapFallback([]string{"PostgreSQL", "JavaScript"}, "Migrate to MySQL and Python")
	if err := ga.Validate(); err != nil {
		t.Fatalf("DeterministicGapFallback produced invalid GapAnalysis: %v", err)
	}

	var foundSQLSkip, foundMySQLDiff, foundPythonLearn bool
	for _, item := range ga.Items {
		switch item.Concept {
		case "SQL":
			foundSQLSkip = item.Status == ConceptStatusSkip
		case "MySQL":
			foundMySQLDiff = item.Status == ConceptStatusDiff
		case "Python":
			foundPythonLearn = item.Status == ConceptStatusLearn
		}
	}
	if !foundSQLSkip {
		t.Errorf("expected SQL to be marked skip (ancestor of PostgreSQL), got items: %+v", ga.Items)
	}
	if !foundMySQLDiff {
		t.Errorf("expected MySQL to be marked diff (sibling of PostgreSQL under SQL), got items: %+v", ga.Items)
	}
	if !foundPythonLearn {
		t.Errorf("expected Python to be marked learn, got items: %+v", ga.Items)
	}
}

func TestDeterministicGapFallbackCustomGoal(t *testing.T) {
	sg := NewSkillGraph(nil)
	ga := sg.DeterministicGapFallback([]string{"Python"}, "Build a Zig compiler")
	if err := ga.Validate(); err != nil {
		t.Fatalf("expected valid fallback for custom goal, got %v", err)
	}
	if ga.LearnCount != 1 {
		t.Errorf("LearnCount = %d, want 1", ga.LearnCount)
	}
}
