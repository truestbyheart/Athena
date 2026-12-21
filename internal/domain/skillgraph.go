package domain

import (
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"
)

// skillAliases maps common developer shorthand/aliases (lowercase) to canonical
// skill names in skills.json (lowercase).
var skillAliases = map[string]string{
	"go":          "golang",
	"js":          "javascript",
	"ts":          "typescript",
	"py":          "python",
	"k8s":         "kubernetes",
	"postgres":    "postgresql",
	"psql":        "postgresql",
	"node":        "node.js",
	"nodejs":      "node.js",
	"react":       "react.js",
	"reactjs":     "react.js",
	"vue":         "vue.js",
	"vuejs":       "vue.js",
	"next":        "next.js",
	"nextjs":      "next.js",
	"express":     "express.js",
	"expressjs":   "express.js",
	"nest":        "nest.js",
	"nestjs":      "nest.js",
	"gcp":         "google cloud",
	"dotnet":      ".net",
	"csharp":      "c#",
	"cpp":         "c++",
	"ml":          "machine learning",
	"mongo":       "mongodb",
	"tailwindcss": "tailwind",
	"rest":        "rest api",
	"sql server":  "mssql",
}

// goalScanAliases is the subset of skillAliases safe to match inside free-form
// target goal prose without false-matching common English words like "node",
// "next", "rest", or "express".
var goalScanAliases = map[string]string{
	"go":          "golang",
	"js":          "javascript",
	"ts":          "typescript",
	"py":          "python",
	"k8s":         "kubernetes",
	"postgres":    "postgresql",
	"psql":        "postgresql",
	"nodejs":      "node.js",
	"react":       "react.js",
	"reactjs":     "react.js",
	"vue":         "vue.js",
	"vuejs":       "vue.js",
	"nextjs":      "next.js",
	"expressjs":   "express.js",
	"nestjs":      "nest.js",
	"gcp":         "google cloud",
	"dotnet":      ".net",
	"csharp":      "c#",
	"cpp":         "c++",
	"ml":          "machine learning",
	"mongo":       "mongodb",
	"tailwindcss": "tailwind",
	"sql server":  "mssql",
}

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

// ByName looks up a skill by name (case-insensitive), falling back to known
// shorthand aliases (e.g. "Go" -> "Golang", "JS" -> "JavaScript").
func (sg *SkillGraph) ByName(name string) (SkillNode, bool) {
	norm := strings.ToLower(strings.TrimSpace(name))
	if norm == "" {
		return SkillNode{}, false
	}
	if n, ok := sg.byName[norm]; ok {
		return n, true
	}
	if canonical, ok := skillAliases[norm]; ok {
		if n, exists := sg.byName[canonical]; exists {
			return n, true
		}
	}
	return SkillNode{}, false
}

// Depth returns the number of ancestors above id (0 for root skills).
func (sg *SkillGraph) Depth(id int) int {
	return len(sg.Ancestors(id))
}

// ValidateAgainstGraph verifies that every concept in g exists in graph (by
// exact case-insensitive name or known alias). If graph is nil or empty, it is
// a no-op.
func (g GapAnalysis) ValidateAgainstGraph(graph *SkillGraph) error {
	return g.ValidateAgainstGraphWithAllowed(graph, nil)
}

// ValidateAgainstGraphWithAllowed verifies that every concept in g exists in
// graph or in extraAllowed (case-insensitive, e.g. verified diagnostic exam concepts).
func (g GapAnalysis) ValidateAgainstGraphWithAllowed(graph *SkillGraph, extraAllowed []string) error {
	if graph == nil || len(graph.nodes) == 0 {
		return nil
	}
	allowed := make(map[string]struct{}, len(extraAllowed))
	for _, a := range extraAllowed {
		if norm := strings.ToLower(strings.TrimSpace(a)); norm != "" {
			allowed[norm] = struct{}{}
		}
	}
	var unknown []string
	seen := make(map[string]struct{})
	for _, item := range g.Items {
		concept := strings.TrimSpace(item.Concept)
		if concept == "" {
			continue
		}
		if _, ok := graph.ByName(concept); ok {
			continue
		}
		key := strings.ToLower(concept)
		if _, ok := allowed[key]; ok {
			continue
		}
		if _, dup := seen[key]; !dup {
			seen[key] = struct{}{}
			unknown = append(unknown, concept)
		}
	}
	if len(unknown) > 0 {
		return fmt.Errorf("unknown gap concept(s) not in skills_graph.json: %s (map each concept to a valid skill name from @input/skills_graph.json)", strings.Join(unknown, ", "))
	}
	return nil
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

	// Collect candidate target nodes referenced in targetGoal (by canonical name
	// or shorthand alias with word boundaries), plus their ancestors and direct children.
	goalLower := strings.ToLower(targetGoal)
	candidateMap := make(map[int]SkillNode)
	addCandidate := func(node SkillNode) {
		candidateMap[node.ID] = node
		for _, anc := range sg.Ancestors(node.ID) {
			candidateMap[anc.ID] = anc
		}
		for _, child := range sg.Children(node.ID) {
			candidateMap[child.ID] = child
		}
	}
	for _, node := range sg.nodes {
		nameLower := strings.ToLower(strings.TrimSpace(node.Name))
		if nameLower != "" && containsWholeTerm(goalLower, nameLower) {
			addCandidate(node)
		}
	}
	for alias, canonical := range goalScanAliases {
		if containsWholeTerm(goalLower, alias) {
			if node, ok := sg.byName[canonical]; ok {
				addCandidate(node)
			}
		}
	}

	// Sort candidates topologically (parents before children via Depth ASC),
	// tie-breaking by parent ID then node ID for deterministic ordering.
	ids := make([]int, 0, len(candidateMap))
	for id := range candidateMap {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool {
		di, dj := sg.Depth(ids[i]), sg.Depth(ids[j])
		if di != dj {
			return di < dj
		}
		pi, pj := 0, 0
		if candidateMap[ids[i]].ParentID != nil {
			pi = *candidateMap[ids[i]].ParentID
		}
		if candidateMap[ids[j]].ParentID != nil {
			pj = *candidateMap[ids[j]].ParentID
		}
		if pi != pj {
			return pi < pj
		}
		return ids[i] < ids[j]
	})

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
		concept := strings.TrimSpace(targetGoal)
		if concept == "" {
			concept = "Target Stack Proof-of-Concept"
		}
		items = append(items, ConceptDiff{
			Concept:       concept,
			Status:        ConceptStatusLearn,
			Reason:        "Custom target goal outside skills.json taxonomy (deterministic fallback).",
			EstimatedMins: 20,
		})
	}

	ga := GapAnalysis{Items: items}
	ga.RecalculateCounts()
	return ga
}
