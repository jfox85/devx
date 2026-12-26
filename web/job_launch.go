package web

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os/exec"
	"strings"
	"time"

	"github.com/jfox85/devx/config"
	"github.com/jfox85/devx/internal/directory"
)

// localLauncher only talks to the Web listener that started this runner.
// Remote input cannot specify a URL, shell argument, target or permission mode.
type localLauncher struct {
	origin, token string
	client        *http.Client
}

func newLocalLauncher(port int, token string) *localLauncher {
	return &localLauncher{fmt.Sprintf("http://127.0.0.1:%d", port), token, &http.Client{
		Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

func (l *localLauncher) Validate(ctx context.Context, s directory.JobSpec) bool {
	if !s.Launch().Valid() || s.Services != "project" || s.BudgetCents != 0 {
		return false
	}
	path, noWorktree := startProjectPath(s.Project)
	if path == "" || noWorktree {
		return false
	}
	if _, _, err := config.AgentCommand(s.Agent, false); err != nil {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "git", "-C", path, "rev-parse", "--verify", s.Revision+"^{commit}").Output()
	return err == nil && strings.TrimSpace(string(out)) == s.Revision
}

func (l *localLauncher) request(ctx context.Context, method, path string, data []byte) (int, string, string) {
	req, err := http.NewRequestWithContext(ctx, method, l.origin+path, bytes.NewReader(data))
	if err != nil {
		return 0, "", ""
	}
	req.Header.Set("Authorization", "Bearer "+l.token)
	req.Header.Set("Content-Type", "application/json")
	res, err := l.client.Do(req)
	if err != nil {
		return 0, "", ""
	}
	defer func() { _ = res.Body.Close() }()
	var result struct{ Name, State string }
	if err := json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&result); err != nil {
		return 0, "", ""
	}
	return res.StatusCode, result.Name, result.State
}

func (l *localLauncher) Start(ctx context.Context, c directory.Claim) string {
	data, err := json.Marshal(startSessionRequest{Prompt: c.Prompt, Name: c.SessionName(), Project: c.Project, Agent: c.Agent, Target: "host", Revision: c.Revision, Title: c.SessionName()})
	if err != nil {
		return "rejected"
	}
	code, name, _ := l.request(ctx, "POST", "/api/sessions/start", data)
	switch code {
	case 429:
		return "busy"
	case 400, 401, 403, 409, 503:
		return "rejected"
	case 202:
		if name == c.SessionName() {
			return "accepted"
		}
	}
	return "uncertain"
}

func (l *localLauncher) Status(ctx context.Context, session string) string {
	code, name, state := l.request(ctx, "GET", "/api/sessions/start-status?name="+url.QueryEscape(session), nil)
	if code == 200 && name == session {
		return state
	}
	return "uncertain"
}
