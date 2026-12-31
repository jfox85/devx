package main

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/jfox85/devx/internal/directory"
	"github.com/jfox85/devx/internal/managed"
)

func (p *pilotServer) listProjects(w http.ResponseWriter) {
	options := map[string][]string{}
	p.mu.Lock()
	for worker, aliases := range p.projects {
		if len(aliases) > 0 && time.Since(p.beats[worker]) <= 75*time.Second {
			options[worker] = slices.Clone(aliases)
		}
	}
	p.mu.Unlock()
	result(w, options)
}

// The manager never executes a launch. Bind one request to an explicit
// worker, its current process, an advertised alias and a new branch name.
func (p *pilotServer) issueCreate(w http.ResponseWriter, r *http.Request, u ownerSession) {
	var in struct {
		Worker, Project, Name, Agent, Model string
		Yolo                                bool
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024)).Decode(&in) != nil || !directory.ValidID.MatchString(in.Name) || !directory.ValidID.MatchString(in.Project) {
		http.Error(w, "invalid project or branch", 400)
		return
	}
	ep, origin, known := p.endpoint(r, in.Worker)
	p.mu.Lock()
	boot := p.resume[in.Worker]
	ok := p.catalogs[in.Worker].Allows(in.Agent, in.Model, in.Yolo) && known && boot != "" && time.Since(p.beats[in.Worker]) <= 75*time.Second && slices.Contains(p.projects[in.Worker], in.Project)
	p.mu.Unlock()
	if !ok {
		http.Error(w, "creation unavailable", 409)
		return
	}
	now := time.Now()
	end := now.Add(managed.ResumeLifetime)
	if u.End.Before(end) {
		end = u.End
	}
	g := managed.Grant{RegisteredClaims: jwt.RegisteredClaims{Issuer: p.Manager, Subject: managed.Create, Audience: jwt.ClaimStrings{in.Worker}, IssuedAt: jwt.NewNumericDate(now), ExpiresAt: jwt.NewNumericDate(end), ID: managed.Random()}, WorkerOrigin: ep.Origin, Enrollment: ep.Enrollment, Login: u.ID, Epoch: p.epoch, ResumeEpoch: boot, Scope: managed.Create, Agent: in.Agent, Model: in.Model, Yolo: in.Yolo, Name: in.Name, Project: in.Project}
	token, err := g.Sign(p.key)
	if err != nil {
		http.Error(w, "cannot authorize", 500)
		return
	}
	result(w, map[string]string{"token": token, "origin": origin})
}

func (p *pilotServer) launchOptions(w http.ResponseWriter) {
	out := map[string]any{}
	live := map[string]bool{}
	if state, err := p.boatCall(context.Background(), "state", boatRequest{}); err == nil && len(state.Projects) > 0 {
		for _, l := range state.Leases {
			if l.active() {
				live[l.Worker] = true
			}
		}
		out["new-boat"] = map[string]any{"projects": state.Projects, "catalog": managed.Catalog{Pi: state.Models, Agy: managed.Models{Error: "Unavailable"}}, "fresh": true}
	}
	p.mu.Lock()
	for id, aliases := range p.projects {
		if boatID.MatchString(id) && (!live[id] || len(p.catalogs[id].Pi.Models) == 0) {
			continue
		}
		if len(aliases) > 0 && time.Since(p.beats[id]) <= 75*time.Second {
			out[id] = map[string]any{"projects": slices.Clone(aliases), "catalog": p.catalogs[id], "leased": live[id]}
		}
	}
	p.mu.Unlock()
	result(w, out)
}
