package fleet

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/jfox85/devx/internal/directory"
)

// Access is operator-controlled. A worker cannot enroll itself, choose its
// identity in a request, or use its credential to read the directory.
type Access struct {
	OwnerToken    string             `json:"owner_token"`
	Workers       []WorkerKey        `json:"workers"`
	ViewerToken   string             `json:"viewer_token,omitempty"`
	Origins       map[string]string  `json:"origins,omitempty"`
	DispatchToken string             `json:"dispatch_token,omitempty"`
	Launches      []directory.Launch `json:"launches,omitempty"`
	JobKey        string             `json:"job_key,omitempty"`
	Runners       map[string]string  `json:"runners,omitempty"`
}

type WorkerKey struct {
	ID    string `json:"id"`
	Token string `json:"token"`
}

func (r *Registry) Handler(access Access) (http.Handler, error) {
	if !directory.ValidToken.MatchString(access.OwnerToken) {
		return nil, errors.New("invalid owner token")
	}
	// Index fixed-size digests rather than holding plaintext bearer credentials.
	keys := map[[32]byte]string{sha256.Sum256([]byte(access.OwnerToken)): ""}
	if access.ViewerToken != "" {
		if !directory.ValidToken.MatchString(access.ViewerToken) || access.ViewerToken == access.OwnerToken {
			return nil, errors.New("invalid viewer token")
		}
		keys[sha256.Sum256([]byte(access.ViewerToken))] = ""
	}
	ids := map[string]bool{}
	for _, wk := range access.Workers {
		digest := sha256.Sum256([]byte(wk.Token))
		_, dup := keys[digest]
		if dup || ids[wk.ID] || !directory.ValidID.MatchString(wk.ID) || !directory.ValidToken.MatchString(wk.Token) {
			return nil, errors.New("invalid or duplicate worker credentials")
		}
		keys[digest] = wk.ID
		ids[wk.ID] = true
	}
	for id, origin := range access.Origins {
		if !ids[id] || !directory.ValidOrigin(origin) {
			return nil, errors.New("invalid worker origin")
		}
	}
	mux := http.NewServeMux()
	if access.JobKey != "" || len(access.Runners) > 0 || access.DispatchToken != "" || len(access.Launches) > 0 {
		if err := r.jobRoutes(mux, access, keys, ids); err != nil {
			return nil, err
		}
	}
	worker := func(pattern string, heartbeat bool) {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, req *http.Request) {
			id, ok := authenticate(w, req, keys)
			if !ok {
				return
			}
			if id == "" || (req.Header.Get("X-DevX-Worker") != "" && req.Header.Get("X-DevX-Worker") != id) {
				http.Error(w, "worker credential required", 403)
				return
			}
			r.ingest(w, req, id, heartbeat)
		})
	}
	worker("POST /v1/worker/heartbeat", true)
	worker("POST /v1/worker/sessions", false)
	owner := func(w http.ResponseWriter, req *http.Request) {
		id, ok := authenticate(w, req, keys)
		if !ok {
			return
		}
		if id != "" {
			http.Error(w, "owner credential required", 403)
			return
		}
		r.directory(w, req, access.Origins)
	}
	mux.HandleFunc("GET /v1/sessions", owner)
	mux.HandleFunc("GET /v1/sessions/{id}", owner)
	return mux, nil
}

func authenticate(w http.ResponseWriter, r *http.Request, keys map[[32]byte]string) (string, bool) {
	w.Header().Set("Cache-Control", "no-store")
	token, bearer := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	id, ok := keys[sha256.Sum256([]byte(token))]
	if !bearer || !ok || len(r.Header.Values("Authorization")) != 1 {
		w.Header().Set("WWW-Authenticate", "Bearer")
		http.Error(w, "unauthorized", 401)
		return "", false
	}
	return id, true
}

func respond(w http.ResponseWriter, code int, result any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(result)
}

func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<20))
	dec.DisallowUnknownFields()
	err := dec.Decode(v)
	if err == nil {
		err = dec.Decode(new(any))
		if err == io.EOF {
			return true
		}
	}
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		http.Error(w, "report too large", 413)
	} else {
		http.Error(w, "invalid JSON body", 400)
	}
	return false
}

func (r *Registry) ingest(w http.ResponseWriter, req *http.Request, worker string, heartbeat bool) {
	var generation int64
	var report *Report
	if heartbeat {
		var msg struct {
			Generation int64 `json:"generation"`
		}
		if !decode(w, req, &msg) {
			return
		}
		generation = msg.Generation
	} else {
		report = &Report{}
		if !decode(w, req, report) {
			return
		}
		if !report.Valid() {
			http.Error(w, "invalid session report", 400)
			return
		}
		generation = report.Generation
	}
	if generation < 1 || generation >= 1<<53 {
		http.Error(w, "invalid generation", 400)
		return
	}
	receipt, err := r.sync(req.Context(), worker, generation, report)
	switch {
	case errors.Is(err, errConflict):
		respond(w, 409, receipt)
	case err != nil:
		http.Error(w, "registry unavailable", 500)
	default:
		respond(w, 200, receipt)
	}
}

func compositeID(s string) bool {
	worker, id, ok := strings.Cut(s, "~")
	return ok && directory.ValidID.MatchString(worker) && directory.ValidID.MatchString(id)
}

func parseQuery(req *http.Request) (query, bool) {
	q := query{id: req.PathValue("id"), limit: 50}
	if q.id != "" {
		q.limit = 1
		return q, compositeID(q.id) && req.URL.RawQuery == ""
	}
	values, err := url.ParseQuery(req.URL.RawQuery)
	if err != nil {
		return q, false
	}
	for name, v := range values {
		if len(v) != 1 {
			return q, false
		}
		switch name {
		case "worker":
			q.worker = v[0]
			if !directory.ValidID.MatchString(q.worker) {
				return q, false
			}
		case "state":
			q.state = v[0]
			if !directory.ValidState(q.state) {
				return q, false
			}
		case "cursor":
			q.after = v[0]
			if !compositeID(q.after) {
				return q, false
			}
		case "limit":
			q.limit, err = strconv.Atoi(v[0])
			if err != nil || q.limit < 1 || q.limit > 100 {
				return q, false
			}
		default:
			return q, false
		}
	}
	return q, true
}

func (r *Registry) directory(w http.ResponseWriter, req *http.Request, origins map[string]string) {
	q, ok := parseQuery(req)
	if !ok {
		http.Error(w, "invalid query", 400)
		return
	}
	page, err := r.read(req.Context(), q)
	if err != nil {
		http.Error(w, "registry unavailable", 500)
		return
	}
	for i, s := range page.Sessions {
		if s.Online {
			page.Sessions[i].Origin = origins[s.Worker]
		}
	}
	if q.id == "" {
		respond(w, 200, page)
		return
	}
	if len(page.Sessions) == 0 {
		http.NotFound(w, req)
		return
	}
	respond(w, 200, page.Sessions[0])
}
