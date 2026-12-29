package cmd

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/jfox85/devx/session"
)

func TestAutoResumeCommandShowsAndChangesTheSetting(t *testing.T) {
	seedSnoozeSession(t)
	t.Setenv("DEVX_AUTO_RESUME", "on")
	if _, _, err := (session.SessionRef{Name: "s1"}).NoteQuotaStall("c1", "%1", "quota reached. Resets in 2h0m0s.", time.Now()); err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) (string, error) {
		var out bytes.Buffer
		sessionAutoResumeCmd.SetOut(&out)
		err := sessionAutoResumeCmd.RunE(sessionAutoResumeCmd, args)
		return out.String(), err
	}
	for _, step := range []struct {
		args []string
		want string
	}{
		{[]string{"s1"}, "is on for 's1'. It is out of quota and due to continue"},
		{[]string{"s1", "off"}, "is off for 's1'. Its quota is due back"},
		{[]string{"s1"}, "is off for 's1'"},
		{[]string{"s1", "on"}, "is on for 's1'"},
	} {
		if out, err := run(step.args...); err != nil || !strings.Contains(out, step.want) {
			t.Fatalf("%v: out=%q err=%v", step.args, out, err)
		}
	}
	t.Setenv("DEVX_AUTO_RESUME", "off")
	if out, err := run("s1"); err != nil || !strings.Contains(out, "off for every session") {
		t.Fatalf("out=%q err=%v", out, err)
	}
	for _, args := range [][]string{{"s1", "maybe"}, {"missing"}, {"missing", "off"}} {
		if _, err := run(args...); err == nil {
			t.Errorf("%v should fail", args)
		}
	}
}
