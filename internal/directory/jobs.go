package directory

import (
	"regexp"
	"strings"
	"time"
)

// JobSpec is immutable. The request ID is chosen before submission and stays
// the same across transport retries. Prompts are never part of a status read.
type JobSpec struct {
	ID          string    `json:"id"`
	Worker      string    `json:"worker"`
	Project     string    `json:"project"`
	Revision    string    `json:"revision"`
	Agent       string    `json:"agent"`
	Profile     string    `json:"profile_digest"`
	Services    string    `json:"services"`
	Deadline    time.Time `json:"deadline"`
	BudgetCents int64     `json:"budget_cents"`
}

type Submission struct {
	JobSpec
	Prompt string `json:"prompt"`
}

type Job struct {
	JobSpec
	State   string     `json:"state"`
	Fence   int64      `json:"fence"`
	Lease   *time.Time `json:"lease_until,omitempty"`
	Session string     `json:"session,omitempty"`
	Reason  string     `json:"reason,omitempty"`
}

type Claim struct {
	Job
	Prompt string `json:"prompt,omitempty"`
}

type Transition struct {
	Fence   int64  `json:"fence"`
	Action  string `json:"action"`
	Session string `json:"session,omitempty"`
}

var (
	requestID   = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{15,63}$`)
	ValidCommit = regexp.MustCompile(`^([0-9a-f]{40}|[0-9a-f]{64})$`)
	digest      = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

func (s Submission) Valid() bool {
	return requestID.MatchString(s.ID) && ValidID.MatchString(s.Worker) && ValidID.MatchString(s.Project) &&
		ValidCommit.MatchString(s.Revision) && digest.MatchString(s.Profile) && ValidID.MatchString(s.Agent) &&
		s.Services == "project" && s.BudgetCents == 0 && !s.Deadline.IsZero() &&
		len(s.Prompt) <= 64<<10 && strings.TrimSpace(s.Prompt) != "" && !strings.ContainsRune(s.Prompt, 0)
}

// SessionName is independent of prompt contents and stable across restarts.
func (j JobSpec) SessionName() string { return "job-" + j.ID }
