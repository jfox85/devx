package web

// Only allowlisted display fields are projected from the producer details.
// The original bounded message text, including diagnostics, stays available
// for Details and copy.
type piChatSubagentNotice struct {
	Kind           string `json:"kind"`
	Agent          string `json:"agent"`
	Reason         string `json:"reason"`
	Signal         string `json:"signal,omitempty"`
	Summary        string `json:"summary,omitempty"`
	CurrentTool    string `json:"current_tool,omitempty"`
	ToolDurationMS *int64 `json:"tool_duration_ms,omitempty"`
	ElapsedMS      *int64 `json:"elapsed_ms,omitempty"`
	Turns          *int64 `json:"turns,omitempty"`
	Tokens         *int64 `json:"tokens,omitempty"`
	ToolCount      *int64 `json:"tool_count,omitempty"`
	Step           string `json:"step,omitempty"`
}
