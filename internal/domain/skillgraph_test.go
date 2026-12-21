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

func TestDeterministicGapFallbackOrdersParentsBeforeChildren(t *testing.T) {
	sg, err := LoadSkillGraph(filepath.Join("..", "..", "skills.json"))
	if err != nil {
		t.Fatalf("LoadSkillGraph failed: %v", err)
	}

	// Django has ID 57 and parent Python (ID 75). Python MUST precede Django.
	ga := sg.DeterministicGapFallback([]string{"JavaScript"}, "Build a Django API")
	if err := ga.Validate(); err != nil {
		t.Fatalf("Validate failed: %v", err)
	}

	pythonIdx, djangoIdx := -1, -1
	for i, item := range ga.Items {
		switch item.Concept {
		case "Python":
			pythonIdx = i
		case "Django":
			djangoIdx = i
		}
	}
	if pythonIdx < 0 || djangoIdx < 0 {
		t.Fatalf("expected both Python and Django in gaps, got %+v", ga.Items)
	}
	if pythonIdx >= djangoIdx {
		t.Fatalf("expected Python (idx %d) before Django (idx %d); items=%+v", pythonIdx, djangoIdx, ga.Items)
	}
}

func TestDeterministicGapFallbackMatchesAliasesAndWordBoundaries(t *testing.T) {
	sg, err := LoadSkillGraph(filepath.Join("..", "..", "skills.json"))
	if err != nil {
		t.Fatalf("LoadSkillGraph failed: %v", err)
	}

	// "Go" should resolve to "Golang" via alias; "Django" should NOT false-match "Go".
	ga := sg.DeterministicGapFallback([]string{"Python"}, "Build a Go microservice with Postgres")
	var foundGolang, foundPostgres bool
	for _, item := range ga.Items {
		if item.Concept == "Golang" {
			foundGolang = true
		}
		if item.Concept == "PostgreSQL" {
			foundPostgres = true
		}
	}
	if !foundGolang {
		t.Errorf("expected alias 'Go' to match Golang, got items: %+v", ga.Items)
	}
	if !foundPostgres {
		t.Errorf("expected alias 'Postgres' to match PostgreSQL, got items: %+v", ga.Items)
	}

	djangoGA := sg.DeterministicGapFallback([]string{"Python"}, "Build a Django web app")
	for _, item := range djangoGA.Items {
		if item.Concept == "Golang" {
			t.Errorf("word boundary bug: 'Django' should not match alias 'Go' -> Golang")
		}
	}

	// Common English prose words ("node", "next") should not pull in Node.js / Next.js.
	k8sGA := sg.DeterministicGapFallback([]string{"Docker"}, "Deploy a multi-node Kubernetes cluster for the next release")
	for _, item := range k8sGA.Items {
		if item.Concept == "Node.js" || item.Concept == "Next.js" {
			t.Errorf("prose alias false positive: %q matched in %+v", item.Concept, k8sGA.Items)
		}
	}
}

func TestGapAnalysisValidateAgainstGraph(t *testing.T) {
	sg, err := LoadSkillGraph(filepath.Join("..", "..", "skills.json"))
	if err != nil {
		t.Fatalf("LoadSkillGraph failed: %v", err)
	}

	valid := GapAnalysis{
		Items: []ConceptDiff{
			{Concept: "Python", Status: ConceptStatusSkip, Reason: "Known", EstimatedMins: 0},
			{Concept: "Go", Status: ConceptStatusLearn, Reason: "Alias for Golang", EstimatedMins: 20},
		},
	}
	if err := valid.ValidateAgainstGraph(sg); err != nil {
		t.Fatalf("expected valid gap analysis to pass graph check, got: %v", err)
	}

	invalid := GapAnalysis{
		Items: []ConceptDiff{
			{Concept: "Python", Status: ConceptStatusSkip, Reason: "Known", EstimatedMins: 0},
			{Concept: "QuantumFluxFramework", Status: ConceptStatusLearn, Reason: "Invented", EstimatedMins: 20},
		},
	}
	if err := invalid.ValidateAgainstGraph(sg); err == nil {
		t.Fatal("expected ValidateAgainstGraph to reject unknown concept QuantumFluxFramework")
	}
}
