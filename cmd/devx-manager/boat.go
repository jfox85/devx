package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/jfox85/devx/internal/directory"
	"github.com/jfox85/devx/internal/fleet"
	"github.com/jfox85/devx/internal/managed"
)

// The broker alone holds provider credentials. Its private control socket is
// never forwarded to guests. Each launch has a non-reusable worker ID.
type boatLease struct {
	Worker     string
	Project    string
	State      string
	Deadline   int64
	RestoredAt int64
	Detail     string
	Token      string
	Port       int
}
type boatState struct {
	Leases   []boatLease
	Projects []string
	Models   managed.Models
}
type boatRequest struct{ Request, Project, Worker string }

var boatID = regexp.MustCompile(`^Boat-[0-9a-f]{24}$`)
var boatRequestID = regexp.MustCompile(`^[0-9a-f]{32}$`)

func (p *pilotServer) boatCall(ctx context.Context, action string, in boatRequest) (boatState, error) {
	var out boatState
	if p.BoatSocket == "" {
		return out, errors.New("disabled")
	}
	tr := &http.Transport{DisableKeepAlives: true, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", p.BoatSocket)
	}}
	c := http.Client{Transport: tr, Timeout: 3 * time.Second}
	data, _ := json.Marshal(in)
	req, _ := http.NewRequestWithContext(ctx, "POST", "http://broker/"+action, bytes.NewReader(data))
	res, err := c.Do(req)
	if err != nil {
		return out, err
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return out, errors.New("broker refused")
	}
	err = json.NewDecoder(io.LimitReader(res.Body, 2<<20)).Decode(&out)
	return out, err
}
func (l boatLease) active() bool {
	return boatID.MatchString(l.Worker) && l.State == "connected" && l.Deadline > time.Now().Unix() && directory.ValidToken.MatchString(l.Token) && l.Port >= 18000 && l.Port <= 19999
}
func (p *pilotServer) lease(ctx context.Context, id string) boatLease {
	if boatID.MatchString(id) {
		state, _ := p.boatCall(ctx, "state", boatRequest{})
		for _, l := range state.Leases {
			if l.Worker == id && l.active() {
				return l
			}
		}
	}
	return boatLease{}
}
func (p *pilotServer) endpoint(r *http.Request, id string) (managed.Endpoint, string, bool) {
	if ep, ok := p.Workers[id]; ok {
		return ep, ep.Origin, true
	}
	if p.lease(r.Context(), id).Worker != "" {
		return managed.Endpoint{Origin: p.Manager, Enrollment: id}, p.Manager + "/pilot/relay/" + id, true
	}
	return managed.Endpoint{}, "", false
}

type boatLeaseView struct {
	Worker, Project, State, Detail string
	Deadline                       int64
}

func (p *pilotServer) boatStatePayload(ctx context.Context, action string, in boatRequest) ([]boatLeaseView, error) {
	state, err := p.boatCall(ctx, action, in)
	if err != nil {
		return nil, err
	}
	rows := []boatLeaseView{}
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, l := range state.Leases {
		stage := l.State
		if l.active() && p.beats[l.Worker].UnixMilli() > l.RestoredAt && time.Since(p.beats[l.Worker]) < 75*time.Second && p.resume[l.Worker] != "" && len(p.projects[l.Worker]) > 0 && len(p.catalogs[l.Worker].Pi.Models) > 0 {
			stage = "ready"
		}
		rows = append(rows, boatLeaseView{l.Worker, l.Project, stage, l.Detail, l.Deadline})
	}
	return rows, nil
}

func (p *pilotServer) boats(w http.ResponseWriter, r *http.Request) {
	var in boatRequest
	action := strings.TrimPrefix(r.URL.Path, "/pilot/api/boat/")
	if p.BoatSocket == "" {
		http.NotFound(w, r)
		return
	}
	if action != "state" {
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024)).Decode(&in) != nil ||
			(action == "start" && (!boatRequestID.MatchString(in.Request) || !directory.ValidID.MatchString(in.Project))) ||
			(action != "start" && !boatID.MatchString(in.Worker)) {
			http.Error(w, "invalid launch", 400)
			return
		}
	}
	rows, err := p.boatStatePayload(r.Context(), action, in)
	if err != nil {
		http.Error(w, "check Boat status", 503)
		return
	}
	if action == "state" {
		writePilotJSONWithETag(w, r, rows)
		return
	}
	p.emitEvent("boats", "state")
	p.emitEvent("directory", "boats")
	result(w, rows)
}

// Dynamic credentials are resolved only for ingestion, never for directory reads.
func (p *pilotServer) boatReport(w http.ResponseWriter, r *http.Request) {
	l := p.lease(r.Context(), r.Header.Get("X-DevX-Worker"))
	if l.Worker == "" || p.registry == nil {
		http.Error(w, "inactive", 403)
		return
	}
	h, err := p.registry.Handler(fleet.Access{OwnerToken: p.access.OwnerToken, Workers: []fleet.WorkerKey{{ID: l.Worker, Token: l.Token}}})
	if err != nil {
		http.Error(w, "invalid key", 403)
		return
	}
	h.ServeHTTP(w, r)
}

// Boat SSH terminates on a broker-owned loopback port. Strip all ambient
// credentials in both directions, including cookies and Tailscale identity.
func (p *pilotServer) relay(w http.ResponseWriter, r *http.Request) {
	id, path, ok := strings.Cut(strings.TrimPrefix(r.URL.Path, "/pilot/relay/"), "/")
	socket := path == "api/terminal/socket" && strings.EqualFold(r.Header.Get("Upgrade"), "websocket") && r.Header.Get("Origin") == p.Manager
	if len(r.Header.Values("Tailscale-User-Login")) != 1 || r.Header.Get("Tailscale-User-Login") != p.Owner || !ok || !strings.HasPrefix(path, "api/") || (!socket && !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ")) || (r.Method != "POST" && r.Method != "GET") {
		http.Error(w, "invalid worker request", 403)
		return
	}
	l := p.lease(r.Context(), id)
	if l.Worker == "" {
		http.Error(w, "worker offline", 503)
		return
	}
	// Only the owner's browser comes through here; agent jobs do not.
	if r.Method == "POST" && !p.markOwnerUse(id) {
		http.Error(w, "could not record use of this VM", 503)
		return
	}
	_ = http.NewResponseController(w).SetWriteDeadline(time.Time{})
	target := &url.URL{Scheme: "http", Host: "127.0.0.1:" + strconv.Itoa(l.Port)}
	proxy := httputil.ReverseProxy{Rewrite: func(pr *httputil.ProxyRequest) {
		pr.SetURL(target)
		pr.Out.URL.Path = "/" + path
		pr.Out.URL.RawPath = ""
		pr.Out.Header = http.Header{"Origin": {p.Manager}}
		copyHeaders(pr.Out.Header, r.Header, "Authorization", "Content-Type", "Accept", "Range", "Last-Event-ID")
		if socket {
			copyHeaders(pr.Out.Header, r.Header, "Connection", "Upgrade", "Sec-Websocket-Key", "Sec-Websocket-Version", "Sec-Websocket-Protocol")
		}
	}, ModifyResponse: func(res *http.Response) error {
		h := res.Header
		res.Header = http.Header{"Cache-Control": {"no-store"}, "Content-Security-Policy": {"default-src 'none'; sandbox"}, "X-Content-Type-Options": {"nosniff"}}
		copyHeaders(res.Header, h, "Content-Type", "Content-Length", "Content-Range", "Content-Disposition", "Accept-Ranges", "Content-Encoding")
		if socket {
			copyHeaders(res.Header, h, "Connection", "Upgrade", "Sec-Websocket-Accept", "Sec-Websocket-Protocol")
		}
		return nil
	}}
	proxy.ServeHTTP(w, r)
}
func copyHeaders(dst, src http.Header, names ...string) {
	for _, k := range names {
		for _, v := range src.Values(k) {
			dst.Add(k, v)
		}
	}
}
