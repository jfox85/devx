// devx-access is an opt-in, loopback-only worker service. Leave the local
// Web server, tmux sessions and existing reporter running during rollout.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"github.com/jfox85/devx/internal/managed"
	"github.com/jfox85/devx/web"
	"log"
	"net/http"
	"os"
	"time"
)

func main() {
	file := flag.String("config", "", "private enrollment file")
	reporter := flag.String("reporter", "", "existing worker configuration")
	flag.Parse()
	var c managed.Config
	var r struct{ ID, Token, Manager string }
	for path, v := range map[string]any{*file: &c, *reporter: &r} {
		info, e := os.Lstat(path)
		if e != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
			log.Fatal("expected private configuration files")
		}
		data, e := os.ReadFile(path)
		if e != nil || json.Unmarshal(data, v) != nil {
			log.Fatal("invalid worker configuration")
		}
	}
	if c.Worker != r.ID || (c.Manager != r.Manager && (c.HeartbeatRelay != r.Manager || r.Manager != "http://127.0.0.1:17980")) {
		log.Fatal("reporter does not match enrollment")
	}
	c.Reporter = r.Token
	h, err := web.NewManagedAccess(context.Background(), c)
	if err != nil {
		log.Fatal(err)
	}
	srv := http.Server{Addr: "127.0.0.1:7791", Handler: h, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 30 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 16384}
	log.Fatal(srv.ListenAndServe())
}
