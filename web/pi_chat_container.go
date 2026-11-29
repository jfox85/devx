package web

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os/exec"
	"path/filepath"
	"regexp"
	"time"

	"github.com/jfox85/devx/session"
)

const piChatContainerHelper = "/workspace/.devx/pi-chat/container-proxy.mjs"

var piChatContainerID = regexp.MustCompile(`^[a-f0-9]{64}$`)

// VerifyPiChatContainer pins a session to its recorded full container ID and
// verifies labels and worktree mount; container names may be reused.
func VerifyPiChatContainer(ctx context.Context, sess *session.Session) (string, error) {
	if sess == nil || (sess.Target.Type != "docker" && sess.Target.Type != "gatepost") || !piChatContainerID.MatchString(sess.Target.ContainerID) || sess.Path == "" {
		return "", errPiChatUnavailable
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	command := exec.CommandContext(ctx, "docker", "inspect", sess.Target.ContainerID)
	output := &limitedPiChatBuffer{max: 1 << 20}
	command.Stdout = output
	command.Stderr = io.Discard
	if command.Run() != nil {
		return "", errPiChatUnavailable
	}
	var rows []struct {
		ID     string                             `json:"Id"`
		State  struct{ Running bool }             `json:"State"`
		Config struct{ Labels map[string]string } `json:"Config"`
		Mounts []struct {
			Source, Destination string
			RW                  bool
		} `json:"Mounts"`
	}
	if json.Unmarshal(output.Bytes(), &rows) != nil || len(rows) != 1 {
		return "", errPiChatUnavailable
	}
	r := rows[0]
	if r.ID != sess.Target.ContainerID || !r.State.Running || r.Config.Labels["devx.session"] != sess.Name || r.Config.Labels["devx.project"] != sess.ProjectAlias {
		return "", errPiChatUnavailable
	}
	if sess.Target.Type == "gatepost" && r.Config.Labels["devx.role"] != "agent" {
		return "", errPiChatUnavailable
	}
	mounted := false
	expected, err := filepath.EvalSymlinks(sess.Path)
	if err != nil {
		return "", errPiChatUnavailable
	}
	for _, mount := range r.Mounts {
		source, err := filepath.EvalSymlinks(mount.Source)
		if err == nil && mount.Destination == "/workspace" && source == expected && mount.RW {
			mounted = true
		}
	}
	if !mounted {
		return "", errPiChatUnavailable
	}
	return r.ID, nil
}

type piChatContainer struct {
	Session                       *session.Session
	PaneID, Instance, PiSessionID string
}
type piChatContainerEnvelope struct {
	Operation        string `json:"operation"`
	PaneID           string `json:"pane_id"`
	Worktree         string `json:"worktree"`
	SessionInstance  string `json:"session_instance"`
	SessionCreatedAt string `json:"session_created_at"`
	ContainerID      string `json:"container_id"`
	Instance         string `json:"instance,omitempty"`
	SessionID        string `json:"session_id,omitempty"`
	Method           string `json:"method,omitempty"`
	Path             string `json:"path,omitempty"`
	Body             string `json:"body,omitempty"`
}
type piChatContainerReply struct {
	Status   int             `json:"status"`
	Identity json.RawMessage `json:"identity"`
	Body     json.RawMessage `json:"body"`
}
type limitedPiChatBuffer struct {
	bytes.Buffer
	max int
}

func (b *limitedPiChatBuffer) Write(data []byte) (int, error) {
	if len(data) > b.max-b.Len() {
		return 0, fmt.Errorf("container response too large")
	}
	return b.Buffer.Write(data)
}
func (c *piChatContainer) envelope(operation, method, path string, body []byte) piChatContainerEnvelope {
	return piChatContainerEnvelope{Operation: operation, PaneID: c.PaneID, Worktree: c.Session.Path, SessionInstance: c.Session.InstanceID, SessionCreatedAt: c.Session.CreatedAt.Format(time.RFC3339Nano), ContainerID: c.Session.Target.ContainerID, Instance: c.Instance, SessionID: c.PiSessionID, Method: method, Path: path, Body: string(body)}
}
func (c *piChatContainer) call(ctx context.Context, envelope piChatContainerEnvelope) (piChatContainerReply, error) {
	id, err := VerifyPiChatContainer(ctx, c.Session)
	if err != nil {
		return piChatContainerReply{}, errPiChatUnavailable
	}
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	data, err := json.Marshal(envelope)
	if err != nil || len(data) > 6<<20 {
		return piChatContainerReply{}, errPiChatUnavailable
	}
	command := exec.CommandContext(ctx, "docker", "exec", "-i", id, "node", piChatContainerHelper)
	command.Stdin = bytes.NewReader(data)
	command.Stderr = io.Discard
	command.WaitDelay = time.Second
	output := &limitedPiChatBuffer{max: piChatMaxSnapshot + (64 << 10)}
	command.Stdout = output
	if command.Run() != nil {
		return piChatContainerReply{}, errPiChatUnavailable
	}
	var response piChatContainerReply
	if json.Unmarshal(output.Bytes(), &response) != nil || response.Status < 100 || response.Status > 599 || len(response.Body) > piChatMaxSnapshot {
		return response, errPiChatUnavailable
	}
	return response, nil
}
func (c *piChatContainer) request(ctx context.Context, method, path string, body []byte, result any) (int, error) {
	response, err := c.call(ctx, c.envelope("request", method, path, body))
	if err != nil {
		return response.Status, err
	}
	if response.Status == 404 {
		return 404, nil
	}
	if response.Status < 200 || response.Status >= 300 {
		return response.Status, errPiChatUnavailable
	}
	if json.Unmarshal(response.Body, result) != nil {
		return response.Status, errPiChatUnavailable
	}
	return response.Status, nil
}
func connectContainerPiChat(ctx context.Context, sess *session.Session, paneID, windowID string) (*piChatConnection, error) {
	if !piChatPaneID.MatchString(paneID) || !piChatWindowID.MatchString(windowID) || sess.CreatedAt.IsZero() {
		return nil, errPiChatUnavailable
	}
	clone := *sess
	container := &piChatContainer{Session: &clone, PaneID: paneID}
	response, err := container.call(ctx, container.envelope("discover", "", "", nil))
	if err != nil || response.Status != 200 {
		return nil, errPiChatUnavailable
	}
	var registry struct {
		piChatRegistry
		ContainerID string `json:"container_id"`
	}
	if json.Unmarshal(response.Identity, &registry) != nil || registry.Protocol != 1 || registry.PID < 1 || registry.ContainerID != sess.Target.ContainerID || registry.PaneID != paneID || registry.Worktree != sess.Path || registry.SessionInstance != sess.InstanceID || !piChatStableID.MatchString(registry.Instance) || !piChatStableID.MatchString(registry.SessionID) || registry.Token != "" || registry.Socket != "" {
		return nil, errPiChatUnavailable
	}
	created, err := time.Parse(time.RFC3339Nano, registry.SessionCreatedAt)
	if err != nil || !created.Equal(sess.CreatedAt) {
		return nil, errPiChatUnavailable
	}
	var snapshot piChatSnapshot
	if json.Unmarshal(response.Body, &snapshot) != nil || snapshot.Instance != registry.Instance || snapshot.SessionID != registry.SessionID {
		return nil, errPiChatUnavailable
	}
	container.Instance = registry.Instance
	container.PiSessionID = registry.SessionID
	return &piChatConnection{registry: registry.piChatRegistry, binding: piChatBinding{Instance: registry.Instance, SessionID: registry.SessionID, PaneID: paneID, WindowID: windowID}, container: container}, nil
}
