package directory

// Launch is a locally approved combination. Only the prompt and request
// metadata vary. The manager cannot choose a shell command or arbitrary ref.
type Launch struct {
	Worker   string `json:"worker"`
	Project  string `json:"project"`
	Revision string `json:"revision"`
	Agent    string `json:"agent"`
	Profile  string `json:"profile_digest"`
}

func (l Launch) Valid() bool {
	return ValidID.MatchString(l.Worker) && ValidID.MatchString(l.Project) && ValidCommit.MatchString(l.Revision) &&
		(l.Agent == "pi" || l.Agent == "agy-chat") && digest.MatchString(l.Profile)
}

func (j JobSpec) Launch() Launch {
	return Launch{j.Worker, j.Project, j.Revision, j.Agent, j.Profile}
}
