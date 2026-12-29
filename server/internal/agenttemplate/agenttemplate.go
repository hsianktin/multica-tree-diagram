// Package agenttemplate holds starter instructions for the manager roles that
// Research and Development projects rely on. They are copied into an agent when
// it is created, so later edits belong to the workspace.
package agenttemplate

import (
	_ "embed"
	"strings"
)

type Template struct {
	Name         string `json:"name"`
	Description  string `json:"description"`
	Instructions string `json:"instructions"`
}

//go:embed templates/research-manager.md
var researchManager string

//go:embed templates/development-manager.md
var developmentManager string

//go:embed templates/node-manager.md
var nodeManager string

// All returns the templates in the order they should be listed.
func All() []Template {
	return []Template{
		{"research-manager", "Leads a Research project: shapes the tree, delegates nodes and decides verdicts from evidence.", researchManager},
		{"development-manager", "Leads a Development project: plans issues, assigns workers and reviews deliveries.", developmentManager},
		{"node-manager", "Owns one Research node: splits it into child issues, checks results and reports upward.", nodeManager},
	}
}

func Get(name string) (Template, bool) {
	for _, t := range All() {
		if t.Name == name {
			return t, true
		}
	}
	return Template{}, false
}

// Names lists the valid template names for help text and errors.
func Names() string {
	var names []string
	for _, t := range All() {
		names = append(names, t.Name)
	}
	return strings.Join(names, ", ")
}
