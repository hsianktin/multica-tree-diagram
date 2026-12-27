package proptree

import (
	"maps"
	"slices"
	"strings"
)

// ProofInput is the recorded internal review or delivery for a single node.
type ProofInput struct {
	Kind       string     `json:"kind"`
	Arguments  []Argument `json:"arguments"`
	IsAssumed  bool       `json:"is_assumed"`
	Refutation string     `json:"refutation"`
	Delivery   string     `json:"delivery"`
}

type Argument struct {
	Title      string   `json:"title"`
	Review     string   `json:"review"`
	PremiseIDs []string `json:"premise_ids"`
}

type ArgumentResult struct {
	IsValid    bool     `json:"is_valid"`
	Missing    []string `json:"missing"`
	Conditions []string `json:"conditions"`
}

type ProofResult struct {
	Input     ProofInput       `json:"input"`
	Status    string           `json:"status"`
	Arguments []ArgumentResult `json:"arguments"`
}

// ProofHasCycle checks the declared graph, including arguments awaiting review.
func ProofHasCycle(inputs map[string]ProofInput) bool {
	const visiting, visited = 1, 2
	state := make(map[string]int, len(inputs))
	var visit func(string) bool
	visit = func(id string) bool {
		switch state[id] {
		case visiting:
			return true
		case visited:
			return false
		}
		state[id] = visiting
		for _, argument := range inputs[id].Arguments {
			for _, premise := range argument.PremiseIDs {
				if visit(premise) {
					return true
				}
			}
		}
		state[id] = visited
		return false
	}
	for id := range inputs {
		if visit(id) {
			return true
		}
	}
	return false
}

// EvaluateProofs derives the current review snapshot from scratch. Each viable
// argument carries one witness per premise, preferring an unconditional witness.
func EvaluateProofs(inputs map[string]ProofInput) map[string]ProofResult {
	type witness struct {
		valid      bool
		conditions []string
	}
	type evaluated struct {
		result ProofResult
		best   witness
	}

	// The write API rejects cycles. In inconsistent input, evaluate each
	// result along simple paths so a cycle cannot use its own conclusion.
	cacheable := !ProofHasCycle(inputs)
	cache := make(map[string]evaluated, len(inputs))
	stack := make(map[string]bool)
	var visit func(string) evaluated
	visit = func(id string) evaluated {
		if stack[id] {
			return evaluated{}
		}
		if cached, ok := cache[id]; ok {
			return cached
		}
		input, ok := inputs[id]
		if !ok {
			return evaluated{}
		}
		stack[id] = true
		defer delete(stack, id)

		current := evaluated{result: ProofResult{Input: input, Status: "open", Arguments: make([]ArgumentResult, 0, len(input.Arguments))}}
		if input.Kind == "manuscript" || input.Kind == "audit" {
			current.result.Status = input.Delivery
		} else {
			for _, argument := range input.Arguments {
				route := ArgumentResult{Missing: []string{}, Conditions: []string{}}
				conditions := map[string]bool{}
				for _, premise := range argument.PremiseIDs {
					dependency := visit(premise).best
					if !dependency.valid {
						route.Missing = append(route.Missing, premise)
					}
					for _, condition := range dependency.conditions {
						conditions[condition] = true
					}
				}
				route.IsValid = argument.Review == "checked" && len(route.Missing) == 0 && strings.TrimSpace(input.Refutation) == ""
				if route.IsValid {
					route.Conditions = append(route.Conditions, slices.Sorted(maps.Keys(conditions))...)
					if !current.best.valid || len(route.Conditions) < len(current.best.conditions) {
						current.best = witness{valid: true, conditions: route.Conditions}
					}
				}
				current.result.Arguments = append(current.result.Arguments, route)
			}
			switch {
			case strings.TrimSpace(input.Refutation) != "":
				current.result.Status = "refuted"
			case current.best.valid && len(current.best.conditions) == 0:
				current.result.Status = "checked"
			case input.Kind == "assumption" && input.IsAssumed:
				current.result.Status = "assumed"
				current.best = witness{valid: true, conditions: []string{id}}
			case current.best.valid:
				current.result.Status = "conditional"
			}
		}
		if cacheable {
			cache[id] = current
		}
		return current
	}

	results := make(map[string]ProofResult, len(inputs))
	for id := range inputs {
		results[id] = visit(id).result
	}
	return results
}
