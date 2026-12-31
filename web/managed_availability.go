package web

import (
	"context"
	"os/exec"
	"strings"
	"time"

	"github.com/jfox85/devx/internal/managed"
	"github.com/jfox85/devx/session"
)

// Take a single snapshot per heartbeat, independent of browser count. No
// history, commands or file names leave the worker. Discovery on Open remains
// authoritative. A failed scan is unknown, never evidence of a stopped chat.
func managedAvailability(ctx context.Context, sidebar map[string]managed.SidebarState, configs ...managed.Config) map[string]string {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	store, err := session.LoadSessions()
	if err != nil {
		return nil
	}
	now := time.Now()
	for _, s := range store.Sessions {
		if s == nil || s.IsLocalOnly() || s.InstanceID == "" {
			continue
		}
		meta := managed.SidebarState{Pinned: s.Pinned}
		if len(configs) > 0 && configs[0].AllowSidebar {
			meta.DisplayName = s.DisplayName
			meta.Editable = true
			meta.Done = !s.EffectiveDoneAt().IsZero()
			meta.Deletable = configs[0].RemovalBinary != "" && !s.IsNoWorktree() && !s.IsContainerized()
			meta.HasRoutes = (len(s.Ports)+len(s.Routes) > 0) && (configs[0].PreviewFile != "" || configs[0].ExternalDomain != "")
		}
		if s.SnoozedAt(now) {
			meta.SnoozedUntil = s.SnoozedUntil.Format(time.RFC3339)
		}
		if s.AttentionFlag && session.IsValidAttentionKind(s.EffectiveAttentionKind()) {
			meta.AttentionKind = s.EffectiveAttentionKind()
			meta.AttentionAt = s.AttentionTime.UTC().Format(time.RFC3339Nano)
			meta.AttentionSeen = s.AttentionSeen()
		}
		if meta != (managed.SidebarState{}) {
			sidebar[s.InstanceID] = meta
		}
	}
	data, err := exec.CommandContext(ctx, "tmux", "list-panes", "-a", "-F", "#{session_name}\t#{pane_id}\t#{window_id}\t#{pane_active}\t#{pane_dead}").Output()
	if err != nil {
		return nil
	}
	return classifyPanes(store, string(data))
}

func classifyPanes(store *session.SessionStore, data string) map[string]string {
	panes := map[string][][]string{}
	for _, line := range strings.Split(strings.TrimSpace(data), "\n") {
		p := strings.Split(line, "\t")
		if len(p) != 5 || !piChatPaneID.MatchString(p[1]) || !piChatWindowID.MatchString(p[2]) {
			return nil
		}
		panes[p[0]] = append(panes[p[0]], p)
	}
	states := map[string]string{}
	for name, s := range store.Sessions {
		if s == nil || s.IsLocalOnly() || s.InstanceID == "" || s.IsContainerized() {
			continue
		}
		windows := panes[name+"-web"]
		if len(windows) == 0 {
			windows = panes[name]
		}
		state := "stopped"
		for _, p := range windows {
			if p[4] != "0" {
				continue
			}
			state = "terminal"
			if p[3] != "1" || s.Path == "" {
				continue
			}
			if _, err := hostPiChat(s, p[1], p[2]); err == nil {
				state = "chat"
				break
			}
		}
		states[s.InstanceID] = state
	}
	return states
}
