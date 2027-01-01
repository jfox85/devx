package piagent

import (
	"encoding/json"
	"strings"
	"testing"
)

// Fake provider keys are assembled here so that secret scanners do not take
// the source for a leak.
var (
	fakeSuffix = strings.Repeat("a1B2", 6)
	fakeStripe = "sk_" + "live_" + fakeSuffix
)

func TestRedactCommonCredentialShapes(t *testing.T) {
	nested, err := json.Marshal(`{"client_secret": "two words \" hunter2", "n": 1}`)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name, in string
		leaks    []string // must not survive
		keeps    []string // must survive
	}{
		{"JSON", `{"password": "hunter2hunter2", "user": "ann"}`, []string{"hunter2"}, []string{`"password"`, `"user": "ann"`}},
		{"compact JSON", `{"api_key":"hunter2hunter2","n":1}`, []string{"hunter2"}, []string{`"n":1`}},
		{"JSON header name", `{"x-api-key": "hunter2hunter2"}`, []string{"hunter2"}, nil},
		{"JSON with escaped quote", `{"password": "abcdef\"hunter2", "n": 1}`, []string{"abcdef", "hunter2"}, []string{`"n": 1`}},
		{"JSON cut off in the value", `{"password": "hunter2hunter2`, []string{"hunter2"}, nil},
		{"JSON in a JSON string", string(nested), []string{"two words", "hunter2"}, []string{`\"n\": 1`}},
		{"Python dict", `{'token': 'hunter2hunter2'}`, []string{"hunter2"}, nil},
		{"quoted value with spaces", `DB_PASSWORD="correct horse battery"`, []string{"correct", "horse", "battery"}, []string{"DB_PASSWORD="}},
		{"access key", `access_key: hunter2hunter2`, []string{"hunter2"}, nil},
		{"URL password", "postgres://app:hunter2@db.internal/main", []string{"hunter2"}, []string{"postgres://app:", "@db.internal/main"}},
		{"URL password with an @", "https://app:hun@ter2@db.internal/main", []string{"hun@", "ter2"}, []string{"@db.internal/main"}},
		{"URL password without a user", "redis://:hunter2@cache:6379/0", []string{"hunter2"}, []string{"@cache:6379/0"}},
		{"Basic auth", "Authorization: Basic YW5uOmh1bnRlcjI=", []string{"YW5u"}, nil},
		{"Stripe", "key " + fakeStripe, []string{fakeSuffix}, nil},
		{"webhook secret", "whsec_" + fakeSuffix, []string{fakeSuffix}, nil},
		{"GitLab", "glpat-" + fakeSuffix, []string{fakeSuffix}, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			out := Redact(c.in)
			for _, s := range c.leaks {
				if strings.Contains(out, s) {
					t.Errorf("%q leaked: %s", s, out)
				}
			}
			for _, s := range c.keeps {
				if !strings.Contains(out, s) {
					t.Errorf("%q lost: %s", s, out)
				}
			}
			if !strings.Contains(out, "[REDACTED]") {
				t.Errorf("not marked as redacted: %s", out)
			}
		})
	}
}

func TestRedactLeavesOrdinaryTextAlone(t *testing.T) {
	for _, s := range []string{
		`{"max_tokens": 128000, "model": "gpt"}`,
		"see http://localhost:3000/login and mail ann@example.com",
		`{"url":"http://localhost:3000","email":"ann@example.com"}`,
		"git clone ssh://git@github.com/o/r.git",
		"The token parser handles passwords: yes",
		"basic authentication is off",
	} {
		if out := Redact(s); out != s {
			t.Errorf("changed %q to %q", s, out)
		}
	}
}

// An agent that prints a config file must not hand its secrets to the client.
func TestTaskResultRedactsSecretsInJSON(t *testing.T) {
	m, _ := newTestManager(t)
	a := seedAgent(t, m)
	r, err := m.Send(SendRequest{AgentID: a.ID, Prompt: "p", IdempotencyKey: "k"})
	if err != nil {
		t.Fatal(err)
	}
	answer := `The config is {"db_password": "hunter2hunter2", "stripe": "` + fakeStripe + `"}`
	if err := writeFileAtomic(m.Store.resultPath(a.ID, r.TaskID), []byte(answer)); err != nil {
		t.Fatal(err)
	}
	c, err := m.Result(r.TaskID, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	tv, _, err := m.TaskStatus(r.TaskID)
	if err != nil {
		t.Fatal(err)
	}
	for where, text := range map[string]string{"result": c.Text, "excerpt": tv.Excerpt} {
		if !strings.Contains(text, "The config is") {
			t.Errorf("%s has no answer: %q", where, text)
		}
		if strings.Contains(text, "hunter2") || strings.Contains(text, fakeSuffix) {
			t.Errorf("%s leaks a secret: %s", where, text)
		}
	}
}
