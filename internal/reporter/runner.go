package reporter

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/jfox85/devx/internal/directory"
)

// Launcher is bound to this worker's own DevX Web process.
type Launcher interface {
	Validate(context.Context, directory.JobSpec) bool
	Start(context.Context, directory.Claim) string
	Status(context.Context, string) string
}

func (w *Worker) CanRun() bool { return len(w.cfg.Launches) > 0 }

func (w *Worker) postJob(ctx context.Context, path string, body any, out any) (int, error) {
	data, err := json.Marshal(body)
	if err != nil {
		return 0, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, w.cfg.Manager+"/v1/worker/"+path, bytes.NewReader(data))
	if err != nil {
		return 0, errUnavailable
	}
	req.Header.Set("Authorization", "Bearer "+w.cfg.RunnerToken)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-DevX-Worker", w.ID())
	res, err := w.client.Do(req)
	if err != nil {
		return 0, errUnavailable
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode == http.StatusNoContent && path == "claim" {
		return res.StatusCode, nil
	}
	if res.StatusCode != 200 {
		return res.StatusCode, errUnavailable
	}
	if json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(out) != nil {
		return 0, errUnavailable
	}
	return 200, nil
}

func (w *Worker) update(ctx context.Context, id string, c directory.Transition) (int, error) {
	var j directory.Job
	status, err := w.postJob(ctx, "jobs/"+id, c, &j)
	if err == nil && (j.ID != id || j.Worker != w.ID() || j.Fence != c.Fence) {
		return 0, errUnavailable
	}
	if err == nil && c.Action == "begin" && j.State != "starting" {
		return 0, errUnavailable
	}
	return status, err
}

// Journal entries contain only the job ID, fence and outcome, never a prompt.
// A durable uncertain marker precedes the first local start attempt. A crash
// can cost a launch but must never launch the same job a second time.
type journalEntry struct {
	ID string `json:"id"`
	directory.Transition
}

func saveEntry(path string, entry journalEntry) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".receipt-")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(f.Name()) }()
	err = json.NewEncoder(f).Encode(entry)
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

func (w *Worker) deliver(ctx context.Context, path string, e journalEntry) {
	for ctx.Err() == nil {
		code, err := w.update(ctx, e.ID, e.Transition)
		if err == nil || code == 409 || code == 404 {
			// Keep a tombstone for irreversible launches even if a manager is
			// subsequently restored from an older backup.
			if e.Action == "busy" || e.Action == "rejected" {
				_ = os.Remove(path)
			} else {
				_ = os.Rename(path, path+".done")
			}
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(10 * time.Second):
		}
	}
}

func (w *Worker) resume(ctx context.Context, dir string) error {
	files, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, file := range files {
		if filepath.Ext(file.Name()) != ".json" {
			continue
		}
		path := filepath.Join(dir, file.Name())
		b, err := os.ReadFile(path)
		var e journalEntry
		if err != nil || json.Unmarshal(b, &e) != nil || e.ID+".json" != file.Name() {
			return errors.New("invalid local launch receipt")
		}
		// A restart loses the in-memory first prompt tracker. Never infer success
		// or retry a prompt based solely on an existing session.
		if e.Action == "accepted" {
			e.Action = "uncertain"
		}
		w.deliver(ctx, path, e)
	}
	return nil
}

func (w *Worker) RunJobs(ctx context.Context, l Launcher) {
	if !w.CanRun() {
		return
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return
	}
	dir := filepath.Join(home, ".config", "devx", "job-receipts", w.ID())
	if os.MkdirAll(dir, 0700) != nil || w.resume(ctx, dir) != nil {
		log.Print("job journal unavailable; dispatch disabled")
		return
	}
	for ctx.Err() == nil {
		var claim directory.Claim
		status, err := w.postJob(ctx, "claim", struct{}{}, &claim)
		delay := 5 * time.Second
		if err == nil && status == 200 {
			w.launch(ctx, dir, l, claim)
			delay = time.Second
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
	}
}

func (w *Worker) launch(ctx context.Context, dir string, l Launcher, c directory.Claim) {
	spec := c.JobSpec
	if c.Worker != w.ID() || c.State != "claimed" || c.Fence < 1 || !(directory.Submission{JobSpec: spec, Prompt: c.Prompt}).Valid() {
		return
	}
	e := journalEntry{ID: c.ID, Transition: directory.Transition{Fence: c.Fence, Action: "rejected"}}
	path := filepath.Join(dir, c.ID+".json")
	if !slices.Contains(w.cfg.Launches, spec.Launch()) || !l.Validate(ctx, spec) || !time.Now().Before(c.Deadline) {
		_, _ = w.update(ctx, e.ID, e.Transition)
		return
	}
	if _, err := os.Lstat(path + ".done"); !os.IsNotExist(err) {
		_, _ = w.update(ctx, e.ID, e.Transition)
		return
	}
	// O_EXCL prevents overlapping local worker processes from both starting.
	lock, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return
	}
	_ = lock.Close()
	e.Action = "uncertain"
	if err = saveEntry(path, e); err != nil {
		_ = os.Remove(path)
		return
	}
	if _, err = w.update(ctx, e.ID, directory.Transition{Fence: c.Fence, Action: "begin"}); err != nil {
		// No local start has happened. A stale claim can just be discarded.
		_ = os.Remove(path)
		return
	}
	action := l.Start(ctx, c)
	switch action {
	case "busy", "rejected":
	case "accepted":
		e.Session = spec.SessionName()
	default:
		action = "uncertain"
	}
	e.Action = action
	if saveEntry(path, e) != nil {
		return
	}
	if action == "accepted" {
		_, _ = w.update(ctx, e.ID, e.Transition)
		go w.observe(ctx, l, path, e)
		return
	}
	w.deliver(ctx, path, e)
}

func (w *Worker) observe(ctx context.Context, l Launcher, path string, e journalEntry) {
	expiry := time.Now().Add(10 * time.Minute)
	renew := time.Now().Add(20 * time.Second)
	for ctx.Err() == nil {
		state := l.Status(ctx, e.Session)
		if state != "starting" || time.Now().After(expiry) {
			switch state {
			case "sent", "skipped", "manual", "failed":
				e.Action = state
			default:
				e.Action = "uncertain"
			}
			if saveEntry(path, e) == nil {
				w.deliver(ctx, path, e)
			}
			return
		}
		if time.Now().After(renew) {
			_, _ = w.update(ctx, e.ID, e.Transition)
			renew = time.Now().Add(20 * time.Second)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(2 * time.Second):
		}
	}
}
