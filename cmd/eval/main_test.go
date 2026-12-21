package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"athena/internal/domain"
)

func TestEvalGoalsFixtureValid(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "eval", "goals.json"))
	if err != nil {
		t.Fatalf("read eval/goals.json: %v", err)
	}
	var goals []evalGoal
	if err := json.Unmarshal(raw, &goals); err != nil {
		t.Fatalf("decode eval/goals.json: %v", err)
	}
	if len(goals) < 5 || len(goals) > 10 {
		t.Fatalf("expected 5..10 fixed learner goals, got %d", len(goals))
	}

	graph, err := domain.LoadSkillGraph(filepath.Join("..", "..", "skills.json"))
	if err != nil {
		t.Fatalf("load skills.json: %v", err)
	}

	seen := make(map[string]struct{}, len(goals))
	for _, g := range goals {
		if g.ID == "" {
			t.Fatalf("goal missing id: %+v", g)
		}
		if _, dup := seen[g.ID]; dup {
			t.Fatalf("duplicate goal id %q", g.ID)
		}
		seen[g.ID] = struct{}{}

		if err := g.Profile.Validate(); err != nil {
			t.Errorf("goal %q profile invalid: %v", g.ID, err)
		}
		for _, skill := range g.Profile.CurrentStack {
			if _, ok := graph.ByName(skill); !ok {
				t.Errorf("goal %q current_stack skill %q not in skills.json", g.ID, skill)
			}
		}
	}
}
