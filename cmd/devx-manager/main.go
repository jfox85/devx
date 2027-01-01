// Command devx-manager serves the optional session directory. Ordinary DevX
// installations have no dependency on this binary or its configuration.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"syscall"
	"time"

	"github.com/jfox85/devx/internal/fleet"
	"github.com/jfox85/devx/internal/httpgzip"
)

func main() {
	dir := flag.String("dir", "", "private directory containing access.json and registry.db (required)")
	ui := flag.String("ui-dir", "", "optional DevX web/dist directory for the read-only session list")
	port := flag.Int("port", 7788, "loopback HTTP port")
	pilot := flag.String("pilot-dir", "", "optional owner UI behind Tailscale Serve")
	flag.Parse()
	if *dir == "" || *port < 1 || *port > 65535 || flag.NArg() != 0 {
		flag.Usage()
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, *dir, *port, *ui, *pilot); err != nil {
		log.Fatal(err)
	}
}

func loadAccess(dir string) (fleet.Access, error) {
	var access fleet.Access
	name := filepath.Join(dir, "access.json")
	for _, path := range []string{dir, name} {
		info, err := os.Lstat(path)
		if err != nil {
			return access, err
		}
		if runtime.GOOS != "windows" && info.Mode().Perm()&0077 != 0 {
			return access, fmt.Errorf("%s must be private to the owner", path)
		}
		if (path == dir && !info.IsDir()) || (path == name && !info.Mode().IsRegular()) {
			return access, fmt.Errorf("invalid configuration path %s", path)
		}
	}
	f, err := os.Open(name)
	if err != nil {
		return access, err
	}
	defer func() { _ = f.Close() }()
	dec := json.NewDecoder(f)
	dec.DisallowUnknownFields()
	if dec.Decode(&access) != nil || dec.Decode(new(any)) != io.EOF {
		return access, errors.New("invalid access.json")
	}
	return access, nil
}

func run(ctx context.Context, dir string, port int, uiDir string, pilot ...string) error {
	access, err := loadAccess(dir)
	if err != nil {
		return err
	}
	reg, err := fleet.Open(filepath.Join(dir, "registry.db"))
	if err != nil {
		return err
	}
	defer func() { _ = reg.Close() }()
	handler, err := reg.Handler(access)
	if err != nil {
		return err
	}
	if uiDir != "" {
		root, err := os.OpenRoot(uiDir)
		if err != nil {
			return err
		}
		defer func() { _ = root.Close() }()
		handler, err = withUI(handler, root.FS(), access.ViewerToken)
		if err != nil {
			return err
		}
	}
	if len(pilot) > 0 && pilot[0] != "" {
		if access.ViewerToken == "" {
			return errors.New("pilot requires viewer")
		}
		root, err := os.OpenRoot(pilot[0])
		if err != nil {
			return err
		}
		defer func() { _ = root.Close() }()
		handler, err = withPilot(handler, access, dir, root.FS(), reg)
		if err != nil {
			return err
		}
	}
	handler = httpgzip.Middleware(handler)
	srv := &http.Server{
		Handler: handler, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second,
		WriteTimeout: 30 * time.Second, IdleTimeout: time.Minute, MaxHeaderBytes: 16 << 10,
	}
	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		return err
	}
	log.Printf("DevX directory listening on http://%s", ln.Addr())
	done := make(chan error, 1)
	go func() { done <- srv.Serve(ln) }()
	var sweep <-chan time.Time
	if access.JobKey != "" {
		ticker := time.NewTicker(time.Minute)
		defer ticker.Stop()
		sweep = ticker.C
	}
	for {
		select {
		case <-sweep:
			if err := reg.ExpireJobs(ctx); err != nil {
				log.Print("job expiry unavailable")
			}
		case err := <-done:
			return err
		case <-ctx.Done():
			shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			return srv.Shutdown(shutdown)
		}
	}
}
