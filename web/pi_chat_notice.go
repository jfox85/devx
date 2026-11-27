package web

// Only allowlisted display fields are projected from the producer details.
// The original bounded message text, including diagnostics, stays available
// for Details and copy.
type piChatSubagentNotice struct {
	Status         string            `json:"status,omitempty"`
	Runs           []piChatNoticeRun `json:"runs,omitempty"`
	Omitted        int               `json:"omitted,omitempty"`
	HasIssues      bool              `json:"has_issues,omitempty"`
	Kind           string            `json:"kind"`
	Agent          string            `json:"agent"`
	Reason         string            `json:"reason"`
	Signal         string            `json:"signal,omitempty"`
	Summary        string            `json:"summary,omitempty"`
	CurrentTool    string            `json:"current_tool,omitempty"`
	ToolDurationMS *int64            `json:"tool_duration_ms,omitempty"`
	ElapsedMS      *int64            `json:"elapsed_ms,omitempty"`
	Turns          *int64            `json:"turns,omitempty"`
	Tokens         *int64            `json:"tokens,omitempty"`
	ToolCount      *int64            `json:"tool_count,omitempty"`
	Step           string            `json:"step,omitempty"`
}

type piChatNoticeRun struct {
	DiagnosticsOmitted int                   `json:"diagnostics_omitted,omitempty"`
	Agent              string                `json:"agent"`
	Status             string                `json:"status"`
	Summary            string                `json:"summary,omitempty"`
	DurationMS         *int64                `json:"duration_ms,omitempty"`
	ResumeNotice       string                `json:"resume_notice,omitempty"`
	Blockers           []piChatNoticeBlocker `json:"blockers,omitempty"`
	BlockersOmitted    int                   `json:"blockers_omitted,omitempty"`
	HasIssues          bool                  `json:"has_issues,omitempty"`
}
type piChatNoticeBlocker struct {
	Agent     string `json:"agent"`
	Summary   string `json:"summary"`
	Addressed *bool  `json:"addressed,omitempty"`
	Stalemate *bool  `json:"stalemate,omitempty"`
}
