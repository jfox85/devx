package fleet

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"sort"
	"time"

	"github.com/jfox85/devx/internal/directory"
)

func decodeJob(r *http.Request, dst any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 512<<10))
	dec.DisallowUnknownFields()
	return dec.Decode(dst) == nil && dec.Decode(new(any)) == io.EOF
}

const jobSchema = `
CREATE TABLE IF NOT EXISTS jobs (
 id TEXT PRIMARY KEY,
 worker TEXT NOT NULL,
 spec BLOB NOT NULL,
 fingerprint BLOB NOT NULL,
 prompt BLOB,
 state TEXT NOT NULL,
 deadline INTEGER NOT NULL,
 fence INTEGER NOT NULL DEFAULT 0,
 lease INTEGER NOT NULL DEFAULT 0,
 session TEXT NOT NULL DEFAULT '',
 reason TEXT NOT NULL DEFAULT '',
 available INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS job_claims ON jobs(worker,state,available);
CREATE INDEX IF NOT EXISTS job_deadlines ON jobs(state,deadline);
`

type queue struct {
	*Registry
	aead    cipher.AEAD
	signing []byte
	runners map[string]bool
}

var (
	errInvalid       = errors.New("invalid job")
	errQueueConflict = errors.New("job or lease conflict")
	errJobMissing    = errors.New("job not found")
)

func (r *Registry) jobRoutes(mux *http.ServeMux, a Access, keys map[[32]byte]string, ids map[string]bool) error {
	key, err := hex.DecodeString(a.JobKey)
	if err != nil || len(key) != 32 || len(a.Runners) == 0 {
		return errors.New("jobs require a private 32-byte hex key and explicit runners")
	}
	if _, dup := keys[sha256.Sum256([]byte(a.JobKey))]; dup {
		return errors.New("job key must be independent")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return err
	}
	box, err := cipher.NewGCMWithRandomNonce(block)
	if err != nil {
		return err
	}
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte("devx job fingerprint v1"))
	q := &queue{r, box, mac.Sum(nil), map[string]bool{}}
	// Reporting credentials never grant execution or prompt access.
	auth := map[[32]byte]string{sha256.Sum256([]byte(a.OwnerToken)): ""}
	for id, token := range a.Runners {
		sum := sha256.Sum256([]byte(token))
		_, known := keys[sum]
		_, dup := auth[sum]
		if !ids[id] || !directory.ValidToken.MatchString(token) || known || dup || token == a.JobKey {
			return errors.New("invalid or duplicate runner")
		}
		q.runners[id] = true
		auth[sum] = id
	}
	if a.DispatchToken != "" || len(a.Launches) > 0 {
		sum := sha256.Sum256([]byte(a.DispatchToken))
		_, known := keys[sum]
		_, dup := auth[sum]
		if !directory.ValidToken.MatchString(a.DispatchToken) || known || dup || a.DispatchToken == a.JobKey || len(a.Launches) == 0 {
			return errors.New("invalid dispatch settings")
		}
		for _, option := range a.Launches {
			if !option.Valid() || !q.runners[option.Worker] {
				return errors.New("invalid launch option")
			}
		}
	}
	if _, err = r.db.Exec(jobSchema); err != nil {
		return err
	}
	route := func(path string, worker bool, fn func(*http.Request, string) (any, error)) {
		mux.HandleFunc(path, func(w http.ResponseWriter, req *http.Request) {
			id, ok := authenticate(w, req, auth)
			if !ok {
				return
			}
			if worker != (id != "") || (worker && req.Header.Get("X-DevX-Worker") != id) {
				http.Error(w, "wrong role", 403)
				return
			}
			result, err := fn(req, id)
			switch {
			case errors.Is(err, errInvalid):
				http.Error(w, err.Error(), 400)
			case errors.Is(err, errQueueConflict):
				http.Error(w, err.Error(), 409)
			case errors.Is(err, errJobMissing):
				http.Error(w, err.Error(), 404)
			case err != nil:
				http.Error(w, "queue unavailable", 503)
			case result == nil:
				w.WriteHeader(204)
			default:
				respond(w, 200, result)
			}
		})
	}
	route("POST /v1/jobs", false, q.submit)
	route("GET /v1/jobs", false, q.list)
	route("GET /v1/jobs/{id}", false, q.status)
	route("POST /v1/jobs/{id}/cancel", false, q.cancel)
	route("POST /v1/worker/claim", true, q.claim)
	route("POST /v1/worker/jobs/{id}", true, q.transition)
	return nil
}

// A short transaction serializes queue transitions with claims and cancel.
// Only a claim which has never crossed the start barrier can be reclaimed.
func (q *queue) transaction(ctx context.Context, fn func(*sql.Tx, int64) (any, error)) (any, error) {
	tx, err := q.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	now := q.now().UnixMilli()
	if err = expireJobs(tx, now); err != nil {
		return nil, err
	}
	value, err := fn(tx, now)
	if err != nil {
		return nil, err
	}
	return value, tx.Commit()
}

// ExpireJobs also runs when no clients are polling, so abandoned prompts
// do not stay in the live queue indefinitely.
func (r *Registry) ExpireJobs(ctx context.Context) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err = expireJobs(tx, r.now().UnixMilli()); err != nil {
		return err
	}
	return tx.Commit()
}

func expireJobs(tx *sql.Tx, now int64) error {
	for _, stmt := range []string{
		"UPDATE jobs SET state='expired',prompt=NULL,lease=0,reason='deadline' WHERE state IN ('queued','claimed') AND deadline<=?",
		"UPDATE jobs SET state='queued',lease=0,reason='claim_expired' WHERE state='claimed' AND lease<=?",
		"UPDATE jobs SET state='uncertain',lease=0,reason='contact_lost',prompt=NULL WHERE state IN ('starting','accepted') AND lease<=?",
	} {
		if _, err := tx.Exec(stmt, now); err != nil {
			return err
		}
	}
	return nil
}

const jobColumns = "spec,state,fence,lease,session,reason"

type scanner interface{ Scan(...any) error }

func readJob(s scanner) (directory.Job, error) {
	var j directory.Job
	var spec []byte
	var lease int64
	err := s.Scan(&spec, &j.State, &j.Fence, &lease, &j.Session, &j.Reason)
	if errors.Is(err, sql.ErrNoRows) {
		return j, errJobMissing
	}
	if err != nil {
		return j, err
	}
	if lease > 0 {
		t := time.UnixMilli(lease).UTC()
		j.Lease = &t
	}
	err = json.Unmarshal(spec, &j.JobSpec)
	return j, err
}

func lookup(tx *sql.Tx, id string) (directory.Job, error) {
	return readJob(tx.QueryRow("SELECT "+jobColumns+" FROM jobs WHERE id=?", id))
}

func (q *queue) submit(r *http.Request, _ string) (any, error) {
	var input directory.Submission
	if !decodeJob(r, &input) || !input.Valid() || !q.runners[input.Worker] {
		return nil, errInvalid
	}
	input.Deadline = input.Deadline.UTC()
	body, err := json.Marshal(input)
	if err != nil {
		return nil, errInvalid
	}
	h := hmac.New(sha256.New, q.signing)
	h.Write(body)
	fingerprint := h.Sum(nil)
	spec, err := json.Marshal(input.JobSpec)
	if err != nil {
		return nil, errInvalid
	}
	return q.transaction(r.Context(), func(tx *sql.Tx, now int64) (any, error) {
		var prior []byte
		err := tx.QueryRow("SELECT fingerprint FROM jobs WHERE id=?", input.ID).Scan(&prior)
		if err == nil {
			if !hmac.Equal(prior, fingerprint) {
				return nil, errQueueConflict
			}
			return lookup(tx, input.ID)
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
		deadline := input.Deadline.UnixMilli()
		if deadline <= now || deadline > now+int64((24*time.Hour)/time.Millisecond) {
			return nil, errInvalid
		}
		prompt := q.aead.Seal(nil, nil, []byte(input.Prompt), spec)
		_, err = tx.Exec("INSERT INTO jobs(id,worker,spec,fingerprint,prompt,state,deadline) VALUES(?,?,?,?,?,'queued',?)", input.ID, input.Worker, spec, fingerprint, prompt, deadline)
		if err != nil {
			return nil, err
		}
		return lookup(tx, input.ID)
	})
}

func (q *queue) list(r *http.Request, _ string) (any, error) {
	return q.transaction(r.Context(), func(tx *sql.Tx, now int64) (any, error) {
		rows, err := tx.Query("SELECT " + jobColumns + " FROM jobs ORDER BY rowid DESC LIMIT 100")
		if err != nil {
			return nil, err
		}
		defer func() { _ = rows.Close() }()
		jobs := []directory.Job{}
		for rows.Next() {
			j, err := readJob(rows)
			if err != nil {
				return nil, err
			}
			jobs = append(jobs, j)
		}
		runners := make([]string, 0, len(q.runners))
		for runner := range q.runners {
			runners = append(runners, runner)
		}
		sort.Strings(runners)
		return map[string]any{"jobs": jobs, "workers": runners}, rows.Err()
	})
}

func (q *queue) status(r *http.Request, _ string) (any, error) {
	return q.transaction(r.Context(), func(tx *sql.Tx, _ int64) (any, error) { return lookup(tx, r.PathValue("id")) })
}

func (q *queue) cancel(r *http.Request, _ string) (any, error) {
	id := r.PathValue("id")
	return q.transaction(r.Context(), func(tx *sql.Tx, _ int64) (any, error) {
		j, err := lookup(tx, id)
		if err != nil {
			return nil, err
		}
		switch j.State {
		case "cancelled":
			return j, nil
		case "queued", "claimed":
			if _, err = tx.Exec("UPDATE jobs SET state='cancelled',prompt=NULL,lease=0,reason='' WHERE id=?", id); err != nil {
				return nil, err
			}
			return lookup(tx, id)
		default:
			return nil, errQueueConflict
		}
	})
}

const leaseMillis = int64(time.Minute / time.Millisecond)

func (q *queue) claim(r *http.Request, worker string) (any, error) {
	return q.transaction(r.Context(), func(tx *sql.Tx, now int64) (any, error) {
		var id string
		var spec, secret []byte
		err := tx.QueryRow("SELECT id,spec,prompt FROM jobs WHERE worker=? AND state='queued' AND available<=? ORDER BY rowid LIMIT 1", worker, now).Scan(&id, &spec, &secret)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		prompt, err := q.aead.Open(nil, nil, secret, spec)
		if err != nil {
			return nil, err
		}
		_, err = tx.Exec("UPDATE jobs SET state='claimed',fence=fence+1,lease=?,reason='' WHERE id=?", now+leaseMillis, id)
		if err != nil {
			return nil, err
		}
		j, err := lookup(tx, id)
		if err != nil || j.Worker != worker || j.ID != id {
			return nil, errQueueConflict
		}
		return directory.Claim{Job: j, Prompt: string(prompt)}, nil
	})
}

func (q *queue) transition(r *http.Request, worker string) (any, error) {
	var change directory.Transition
	if !decodeJob(r, &change) || change.Fence < 1 {
		return nil, errInvalid
	}
	return q.transaction(r.Context(), func(tx *sql.Tx, now int64) (any, error) {
		j, err := lookup(tx, r.PathValue("id"))
		if err != nil {
			return nil, err
		}
		if j.Worker != worker {
			return nil, errJobMissing
		}
		if j.Fence != change.Fence {
			return nil, errQueueConflict
		}
		if change.Session != "" && change.Session != j.SessionName() {
			return nil, errInvalid
		}
		state, reason, session, lease, available := j.State, "", j.Session, now+leaseMillis, int64(0)
		switch change.Action {
		case "renew":
			if state != "claimed" && state != "starting" && state != "accepted" {
				return nil, errQueueConflict
			}
		case "begin":
			if state != "claimed" {
				return nil, errQueueConflict
			}
			state = "starting"
		case "busy":
			// Only an explicit pre-acceptance rejection permits another launch.
			if state != "starting" {
				return nil, errQueueConflict
			}
			state, reason, lease, available = "queued", "worker_busy", 0, now+min(j.Fence, 6)*5000
		case "rejected":
			if state != "claimed" && state != "starting" {
				return nil, errQueueConflict
			}
			state, reason, lease = "failed", "rejected", 0
		case "accepted":
			if change.Session == "" || (state != "starting" && state != "accepted" && state != "uncertain") {
				return nil, errQueueConflict
			}
			state, session = "accepted", change.Session
		case "sent", "manual", "failed", "skipped", "uncertain":
			if state == change.Action && j.Session == change.Session {
				return j, nil
			}
			if state != "starting" && state != "accepted" && state != "uncertain" {
				return nil, errQueueConflict
			}
			if change.Action != "uncertain" && change.Session == "" {
				return nil, errInvalid
			}
			if change.Session != "" {
				session = change.Session
			}
			state, lease = change.Action, 0
			if state == "skipped" || state == "uncertain" {
				reason, state = state, "uncertain"
			}
		default:
			return nil, errInvalid
		}
		_, err = tx.Exec(`UPDATE jobs SET state=?,session=?,reason=?,lease=?,available=?,
 prompt=CASE WHEN ? IN ('queued','claimed','starting','accepted') THEN prompt ELSE NULL END WHERE id=?`, state, session, reason, lease, available, state, j.ID)
		if err != nil {
			return nil, err
		}
		return lookup(tx, j.ID)
	})
}
