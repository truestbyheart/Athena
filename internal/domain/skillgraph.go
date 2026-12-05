package domain

import (
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"
)

// SkillNode mirrors one entry in skills.json.
type SkillNode struct {
	ID       int    `json:"id"`
	Name     string `json:"name"`
	ParentID *int   `json:"parent_id"`
}

// SkillGraph provides deterministic lookups and fallback gap analysis over skills.json.
type SkillGraph struct {
	nodes    []SkillNode
	byID     map[int]SkillNode
	byName   map[string]SkillNode
	children map[int][]SkillNode
}

// LoadSkillGraph parses a skills.json taxonomy file into an indexed SkillGraph.
func LoadSkillGraph(path string) (*SkillGraph, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read skill graph %q: %w", path, err)
	}
	var nodes []SkillNode
	if err := json.Unmarshal(raw, &nodes); err != nil {
		return nil, fmt.Errorf("decode skill graph %q: %w", path, err)
	}
	return NewSkillGraph(nodes), nil
}

// NewSkillGraph builds an indexed SkillGraph from a slice of SkillNode entries.
func NewSkillGraph(nodes []SkillNode) *SkillGraph {
	sg := &SkillGraph{
		nodes:    append([]SkillNode(nil), nodes...),
		byID:     make(map[int]SkillNode, len(nodes)),
		byName:   make(map[string]SkillNode, len(nodes)),
		children: make(map[int][]SkillNode),
	}
	for _, n := range sg.nodes {
		sg.byID[n.ID] = n
		sg.byName[strings.ToLower(strings.TrimSpace(n.Name))] = n
		if n.ParentID != nil {
			sg.children[*n.ParentID] = append(sg.children[*n.ParentID], n)
		}
	}
	return sg
}

// All returns a copy of all skill nodes in the graph.
func (sg *SkillGraph) All() []SkillNode {
	return append([]SkillNode(nil), sg.nodes...)
}

// ByID looks up a skill by its taxonomy ID.
func (sg *SkillGraph) ByID(id int) (SkillNode, bool) {
	n, ok := sg.byID[id]
	return n, ok
}

// ByName looks up a skill by name (case-insensitive).
func (sg *SkillGraph) ByName(name string) (SkillNode, bool) {
	n, ok := sg.byName[strings.ToLower(strings.TrimSpace(name))]
	return n, ok
}

// Children returns the direct child skills of parentID.
func (sg *SkillGraph) Children(parentID int) []SkillNode {
	return append([]SkillNode(nil), sg.children[parentID]...)
}

// Ancestors returns parent nodes from immediate parent up to the root,
// guarding against cycles.
func (sg *SkillGraph) Ancestors(id int) []SkillNode {
	var out []SkillNode
	visited := map[int]bool{id: true}
	curr, ok := sg.byID[id]
	for ok && curr.ParentID != nil {
		pid := *curr.ParentID
		if visited[pid] {
			break
		}
		visited[pid] = true
		parent, exists := sg.byID[pid]
		if !exists {
			break
		}
		out = append(out, parent)
		curr = parent
	}
	return out
}

// RootID returns the top-level ancestor ID for a skill node.
func (sg *SkillGraph) RootID(id int) int {
	anc := sg.Ancestors(id)
	if len(anc) == 0 {
		return id
	}
	return anc[len(anc)-1].ID
}

// DeterministicGapFallback computes a valid GapAnalysis purely from skills.json
// when the agy/LLM agent call fails or times out.
func (sg *SkillGraph) DeterministicGapFallback(knownSkills []string, targetGoal string) GapAnalysis {
	knownIDs := make(map[int]string)
	knownRoots := make(map[int]string)

	for _, name := range knownSkills {
		node, ok := sg.ByName(name)
		if !ok {
			continue
		}
		knownIDs[node.ID] = node.Name
		rootID := sg.RootID(node.ID)
		if _, exists := knownRoots[rootID]; !exists {
			knownRoots[rootID] = node.Name
		}
		for _, anc := range sg.Ancestors(node.ID) {
			knownIDs[anc.ID] = anc.Name
		}
	}

	// Collect candidate target nodes referenced in targetGoal (plus their direct children).
	goalLower := strings.ToLower(targetGoal)
	candidateMap := make(map[int]SkillNode)
	for _, node := range sg.nodes {
		nameLower := strings.ToLower(node.Name)
		if nameLower != "" && strings.Contains(goalLower, nameLower) {
			candidateMap[node.ID] = node
			for _, anc := range sg.Ancestors(node.ID) {
				candidateMap[anc.ID] = anc
			}
			for _, child := range sg.Children(node.ID) {
				candidateMap[child.ID] = child
			}
		}
	}

	// Sort candidate IDs deterministically so output order is stable.
	ids := make([]int, 0, len(candidateMap))
	for id := range candidateMap {
		ids = append(ids, id)
	}
	sort.Ints(ids)

	var items []ConceptDiff
	for _, id := range ids {
		node := candidateMap[id]
		if _, alreadyKnown := knownIDs[node.ID]; alreadyKnown {
			items = append(items, ConceptDiff{
				Concept:       node.Name,
				Status:        ConceptStatusSkip,
				MappedFrom:    node.Name,
				Reason:        "Already covered by your current skill profile.",
				EstimatedMins: 0,
			})
			continue
		}

		rootID := sg.RootID(node.ID)
		if mappedFrom, sharedRoot := knownRoots[rootID]; sharedRoot {
			items = append(items, ConceptDiff{
				Concept:       node.Name,
				Status:        ConceptStatusDiff,
				MappedFrom:    mappedFrom,
				Reason:        fmt.Sprintf("Shares core taxonomy root with %s; focus on syntax and idiom differences.", mappedFrom),
				EstimatedMins: 15,
			})
			continue
		}

		items = append(items, ConceptDiff{
			Concept:       node.Name,
			Status:        ConceptStatusLearn,
			Reason:        "Net-new skill in the target goal not present in your current stack.",
			EstimatedMins: 20,
		})
	}

	// Guarantee a valid non-empty GapAnalysis even if targetGoal mentions custom skills outside skills.json.
	if len(items) == 0 {
		items = append(items, ConceptDiff{
			Concept:       strings.TrimSpace(targetGoal),
			Status:        ConceptStatusLearn,
			Reason:        "Custom target goal outside skills.json taxonomy (deterministic fallback).",
			EstimatedMins: 20,
		})
	}

	ga := GapAnalysis{Items: items}
	ga.RecalculateCounts()
	return ga
}
