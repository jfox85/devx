package managed

import "slices"

// Only chat-capable host agents can receive a managed launch prompt.
type Models struct {
	Models  []string          `json:"models"`
	Names   map[string]string `json:"names,omitempty"`
	Default string            `json:"default"`
	Error   string            `json:"error,omitempty"`
}

type Catalog struct {
	Pi        Models `json:"pi"`
	Agy       Models `json:"agy"`
	AllowYolo bool   `json:"allowYolo,omitempty"`
}

func (c Catalog) Allows(agent, model string, yolo bool) bool {
	switch agent {
	case "", "pi":
		return !yolo && (model == "" || slices.Contains(c.Pi.Models, model))
	case "agy-chat":
		return (!yolo || c.AllowYolo) && len(c.Agy.Models) > 0 && (model == "" || slices.Contains(c.Agy.Models, model))
	}
	return false
}
