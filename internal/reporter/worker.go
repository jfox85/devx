// Package reporter publishes a narrow, read-only projection of the local
// session store. It never runs commands received from the manager.
package reporter

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"time"

	devxconfig "github.com/jfox85/devx/config"
	"github.com/jfox85/devx/internal/directory"
	"github.com/jfox85/devx/session"
)

type config struct {
	ID          string             `json:"id"`
	Manager     string             `json:"manager"`
	Token       string             `json:"token"`
	RunnerToken string             `json:"runner_token,omitempty"`
	Launches    []directory.Launch `json:"launches,omitempty"`
	ViewerToken string             `json:"viewer_token,omitempty"`
}

type Worker struct {
	cfg    config
	client http.Client
}

func Load(path string) (*Worker, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !filepath.IsAbs(path) || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || info.Size() > 16384 {
		return nil, errors.New("worker config requires an absolute path to a private file (0600)")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	dec := json.NewDecoder(f)
	dec.DisallowUnknownFields()
	var c config
	if dec.Decode(&c) != nil || dec.Decode(new(any)) != io.EOF ||
		!directory.ValidID.MatchString(c.ID) || !directory.ValidOrigin(c.Manager) ||
		!directory.ValidToken.MatchString(c.Token) || (c.ViewerToken != "" && (!directory.ValidToken.MatchString(c.ViewerToken) || c.ViewerToken == c.Token)) {
		return nil, errors.New("invalid worker configuration")
	}
	if len(c.Launches) > 0 || c.RunnerToken != "" {
		if !directory.ValidToken.MatchString(c.RunnerToken) || c.Token == c.RunnerToken || c.RunnerToken == c.ViewerToken || len(c.Launches) == 0 {
			return nil, errors.New("runner requires independent credentials and launch policy")
		}
		for _, l := range c.Launches {
			if !l.Valid() || l.Worker != c.ID {
				return nil, errors.New("invalid launch policy")
			}
		}
	}
	return &Worker{cfg: c, client: http.Client{Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}, nil
}

func (w *Worker) ID() string    { return w.cfg.ID }
func (w *Worker) CanView() bool { return w.cfg.ViewerToken != "" }

var errUnavailable = errors.New("directory unavailable")
var errStale = errors.New("another reporter has superseded this worker")

func (w *Worker) exchange(ctx context.Context, path string, body, reply any) error {
	method, token := http.MethodGet, w.cfg.ViewerToken
	var buf bytes.Buffer
	if body != nil {
		method, token = http.MethodPost, w.cfg.Token
		if err := json.NewEncoder(&buf).Encode(body); err != nil || buf.Len() > 4<<20 {
			return errors.New("invalid or oversized report")
		}
	}
	req, err := http.NewRequestWithContext(ctx, method, w.cfg.Manager+path, &buf)
	if err != nil {
		return errUnavailable
	}
	req.Header.Set("Authorization", "Bearer "+token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-DevX-Worker", w.ID())
	}
	res, err := w.client.Do(req)
	if err != nil {
		return errUnavailable
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != 200 && !(body != nil && res.StatusCode == 409) {
		return errUnavailable
	}
	if json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(reply) != nil {
		return errUnavailable
	}
	if res.StatusCode == 409 {
		return errUnavailable
	}
	return nil
}

func (w *Worker) Page(ctx context.Context, cursor string) (directory.Page, error) {
	var p directory.Page
	if !w.CanView() || len(cursor) > 193 {
		return p, errUnavailable
	}
	path := "/v1/sessions?limit=100"
	if cursor != "" {
		path += "&cursor=" + url.QueryEscape(cursor)
	}
	err := w.exchange(ctx, path, nil, &p)
	if p.Sessions == nil {
		return p, errUnavailable
	}
	return p, err
}

// SessionID agrees with the existing instance migration, without modifying
// older stores. Local-only records never get directory links.
func SessionID(s *session.Session) string {
	if s == nil || s.IsLocalOnly() || !session.IsValidSessionName(s.Name) {
		return ""
	}
	if session.ValidInstanceID(s.InstanceID) {
		return s.InstanceID
	}
	if s.InstanceID == "" && !s.CreatedAt.IsZero() {
		return session.DeriveInstanceID(s.Name, s.Path, s.CreatedAt)
	}
	return ""
}

func summaries() (map[string]directory.Summary, error) {
	// LoadSessions normalizes absent metadata to an empty store for local
	// onboarding. Only an explicit sessions map is safe to mirror as a deletion.
	data, err := os.ReadFile(devxconfig.GetSessionsPath())
	var store session.SessionStore
	if err != nil || json.Unmarshal(data, &store) != nil || store.Sessions == nil {
		return nil, errors.New("session store unavailable")
	}
	rows := make(map[string]directory.Summary, len(store.Sessions))
	for name, s := range store.Sessions {
		if s == nil {
			return nil, errors.New("missing session record")
		}
		id := SessionID(s)
		if id == "" {
			continue
		}
		if _, dup := rows[id]; dup || s.Name != name {
			return nil, errors.New("inconsistent session identity")
		}
		row := directory.Summary{SessionID: id, Name: s.Name, State: "idle"}
		if directory.Label(s.ProjectAlias) {
			row.Project = s.ProjectAlias
		}
		if directory.Label(s.Branch) {
			row.Branch = s.Branch
		}
		if directory.ValidID.MatchString(s.Agent) {
			row.Agent = s.Agent
		}
		if at, ok := s.ActivityAt(); ok && at.UnixMilli() > 0 {
			row.Activity = at.UnixMilli()
		}
		switch {
		case s.AttentionFlag:
			row.State = "attention"
		case !s.EffectiveWorkingSince().IsZero():
			row.State = "working"
		case !s.EffectiveDoneAt().IsZero():
			row.State = "done"
		}
		rows[id] = row
	}
	return rows, nil
}

// Only the reporting goroutine owns this state. A generation is the start
// time in microseconds. Clock rollback fails closed at the manager.
type stream struct {
	generation, sequence int64
	lastSync, lastFull   time.Time
	fingerprint          string
	acked                map[string]directory.Summary
}

func (w *Worker) Run(ctx context.Context) {
	s := stream{generation: time.Now().UnixMicro()}
	var failed bool
	delay := 5 * time.Second
	for ctx.Err() == nil {
		err := w.sync(ctx, &s, time.Now())
		if ctx.Err() != nil {
			return
		}
		if errors.Is(err, errStale) {
			log.Print(err)
			return
		}
		if err != nil {
			if !failed {
				log.Printf("worker reporting paused: %v", err)
			}
			failed = true
			delay = min(30*time.Second, delay*2)
		} else {
			if failed {
				log.Print("worker reporting resumed")
			}
			failed = false
			delay = 5 * time.Second
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
	}
}

func (w *Worker) heartbeat(ctx context.Context, s *stream, now time.Time) error {
	var receipt directory.Receipt
	err := w.exchange(ctx, "/v1/worker/heartbeat", map[string]int64{"generation": s.generation}, &receipt)
	if receipt.Generation > s.generation {
		return errStale
	}
	if err != nil {
		return err
	}
	if receipt.Generation != s.generation || receipt.SnapshotRequired || receipt.NextSequence != s.sequence+1 {
		s.acked = nil // the next poll will reconcile using a full snapshot
		return nil
	}
	s.lastSync = now
	return nil
}

func (w *Worker) sync(ctx context.Context, s *stream, now time.Time) error {
	fp := session.SessionsMetadataFingerprint()
	if fp == "missing" {
		return errors.New("waiting for a session store")
	}
	full := s.acked == nil || now.Sub(s.lastFull) >= 5*time.Minute
	if !full && fp == s.fingerprint {
		if now.Sub(s.lastSync) < 30*time.Second {
			return nil
		}
		return w.heartbeat(ctx, s, now)
	}
	rows, err := summaries()
	if err != nil {
		return err
	}
	report := directory.Report{Kind: "delta", Generation: s.generation, Sequence: s.sequence + 1, Sessions: []directory.Summary{}}
	if full {
		report.Kind = "snapshot"
	} else {
		for id := range s.acked {
			if _, ok := rows[id]; !ok {
				report.Removed = append(report.Removed, id)
			}
		}
	}
	for id, row := range rows {
		if full || row != s.acked[id] {
			report.Sessions = append(report.Sessions, row)
		}
	}
	if !full && len(report.Sessions)+len(report.Removed) == 0 {
		s.fingerprint = fp
		// Even constant local edits to private fields should not starve heartbeats.
		if now.Sub(s.lastSync) < 30*time.Second {
			return nil
		}
		return w.heartbeat(ctx, s, now)
	}
	// A lost reply might mean the report committed. Never reuse the sequence
	// for different content, and replace the whole set on the next attempt.
	s.sequence++
	s.acked = nil
	var receipt directory.Receipt
	err = w.exchange(ctx, "/v1/worker/sessions", report, &receipt)
	if receipt.Generation > s.generation {
		return errStale
	}
	if err != nil || receipt.Generation != s.generation || receipt.SnapshotRequired || receipt.NextSequence != s.sequence+1 {
		return errUnavailable
	}
	s.acked, s.fingerprint, s.lastSync = rows, fp, now
	if full {
		s.lastFull = now
	}
	return nil
}
