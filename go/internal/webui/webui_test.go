package webui

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"factory/go/internal/hm"
	"factory/go/internal/web/data"

	_ "modernc.org/sqlite"
)

var fixedNow = time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)

// fixture is a runner-only home made by hm.InitHome, with the tests' rows inserted through a separate writable handle.
type fixture struct {
	t    *testing.T
	home string
	db   string
	srv  *Server
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	home := filepath.Join(t.TempDir(), "myhome")
	if _, err := hm.InitHome(home, hm.InitOptions{NoreplyEmail: "1+zz@users.noreply.github.com"}); err != nil {
		t.Fatal(err)
	}
	f := &fixture{t: t, home: home, db: filepath.Join(home, "db", "factory.db")}
	f.srv = New(Config{Home: home, DBPath: f.db, Now: func() time.Time { return fixedNow }, Version: "test"})
	return f
}

func (f *fixture) exec(q string, args ...any) {
	f.t.Helper()
	db, err := sql.Open("sqlite", f.db)
	if err != nil {
		f.t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(q, args...); err != nil {
		f.t.Fatalf("%s: %v", q, err)
	}
}

func (f *fixture) project(id string) {
	f.exec(`INSERT INTO projects(id, name, gh_repo, base_branch, created) VALUES(?,?,?,?,?)`, id, id, "zz-test/"+id, "main", "2026-11-01T00:00:00Z")
}

func (f *fixture) goal(id, project, status, org string) {
	f.exec(`INSERT INTO goals(id, project_id, title, status, priority, created, updated, org) VALUES(?,?,?,?,?,?,?,?)`,
		id, project, "goal "+id, status, 1, "2026-11-01T00:00:00Z", "2026-11-01T00:00:00Z", org)
}

func (f *fixture) task(id, goal, status, updated string) {
	f.exec(`INSERT INTO tasks(id, goal_id, title, status, created, updated) VALUES(?,?,?,?,?,?)`,
		id, goal, "title "+id, status, "2026-11-01T00:00:00Z", updated)
}

func (f *fixture) run(run hm.Run) {
	b, err := json.Marshal(run)
	if err != nil {
		f.t.Fatal(err)
	}
	f.exec(`INSERT INTO hm_runs(task, state, data, updated) VALUES(?,?,?,?)`, run.Task, run.State, string(b), "2026-11-30T11:30:00+01:00")
}

func (f *fixture) session(sid, task, role, agent, model string) {
	f.exec(`INSERT INTO hm_sessions(sid, task, role, agent, model, effort, started) VALUES(?,?,?,?,?,?,?)`,
		sid, task, role, agent, model, "medium", "2026-11-30T10:00:00+01:00")
}

func (f *fixture) get(path string) *httptest.ResponseRecorder {
	return f.do(http.MethodGet, path)
}

func (f *fixture) do(method, path string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	f.srv.Handler().ServeHTTP(rec, httptest.NewRequest(method, path, nil))
	return rec
}

func decode[T any](t *testing.T, rec *httptest.ResponseRecorder) T {
	t.Helper()
	var v T
	if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil {
		t.Fatalf("not JSON: %v\n%s", err, rec.Body.String())
	}
	return v
}

func TestOverviewOnAnEmptyRunnerHome(t *testing.T) {
	f := newFixture(t)
	rec := f.get("/api/v1/overview")
	if rec.Code != 200 {
		t.Fatalf("code %d: %s", rec.Code, rec.Body)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/json; charset=utf-8" {
		t.Errorf("content type %q", ct)
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
		t.Errorf("cache control %q", cc)
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(rec.Body.Bytes(), &raw); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"needs_you", "running", "goals", "projects", "recent"} {
		if string(raw[k]) != "[]" {
			t.Errorf("%s = %s, want []", k, raw[k])
		}
	}
	o := decode[Overview](t, rec)
	if o.Counts != (Counts{}) {
		t.Errorf("counts %+v", o.Counts)
	}
	if o.Now != "2026-11-30T12:00:00Z" {
		t.Errorf("now %q", o.Now)
	}
}

// fillOverview: one project, an active goal with tasks, an open ask, a running run with a claude and a codex session,
// a held run, and a merged run.
func fillOverview(f *fixture) {
	f.project("www")
	f.project("api")
	f.exec(`INSERT INTO hm_config(key, value) VALUES('projects','www')`)
	f.goal("G-1", "www", "active", "claude")
	f.goal("G-2", "www", "done", "claude")
	f.task("T-1", "G-1", "in_progress", "2026-11-30T09:00:00Z")
	f.task("T-2", "G-1", "blocked", "2026-11-30T09:00:00Z")
	f.task("T-3", "G-1", "done", "2026-11-28T09:00:00Z")
	f.task("T-4", "G-1", "done", "2026-10-01T09:00:00Z") // outside the 7 days
	f.task("T-5", "G-2", "todo", "2026-11-01T00:00:00Z")
	f.exec(`INSERT INTO hm_asks(project, goal, task, question, asked_by, asked) VALUES('www','G-1','T-1','which db?','x','2026-11-30T08:00:00+01:00')`)
	f.exec(`INSERT INTO hm_asks(project, question, asked_by, asked, status) VALUES('www','old one','x','2026-11-01T08:00:00Z','answered')`)
	f.run(hm.Run{Task: "T-1", Goal: "G-1", Project: "www", State: hm.Working, Round: 2, Dispatched: "2026-11-30T09:30:00+01:00", PRURL: "https://github.com/zz-test/www/pull/7"})
	f.session("s1", "T-1", "coder", "claude", "claude-sonnet-5-5")
	f.session("s2", "T-1", "judge", "", "codex-mini")
	f.run(hm.Run{Task: "T-2", Goal: "G-1", Project: "www", State: hm.Held, MergeHold: "judge HOLD: touches the guard", Ended: "2026-11-30T10:00:00Z"})
	f.session("s3", "T-2", "coder", "claude", "claude-opus-5-5")
	f.run(hm.Run{Task: "T-3", Goal: "G-1", Project: "www", State: hm.Merged, Outcome: "merged", Merged: "2026-11-28T09:00:00Z", Ended: "2026-11-28T09:00:00Z"})
}

func TestOverviewListsEachThingWhereItBelongs(t *testing.T) {
	f := newFixture(t)
	fillOverview(f)
	o := decode[Overview](t, f.get("/api/v1/overview"))

	var ask, hold *NeedsYou
	for i := range o.NeedsYou {
		switch o.NeedsYou[i].Kind {
		case "ask":
			ask = &o.NeedsYou[i]
		case "hold":
			hold = &o.NeedsYou[i]
		}
	}
	if len(o.NeedsYou) != 2 || ask == nil || hold == nil {
		t.Fatalf("needs_you: %+v", o.NeedsYou)
	}
	if ask.Question != "which db?" || ask.Task != "T-1" || ask.Project != "www" || ask.Goal != "G-1" || ask.Asked != "2026-11-30T07:00:00Z" {
		t.Errorf("ask: %+v", ask)
	}
	if hold.Task != "T-2" || hold.Reason != "judge HOLD: touches the guard" || hold.State != hm.Held {
		t.Errorf("hold: %+v", hold)
	}

	if len(o.Running) != 1 {
		t.Fatalf("running: %+v", o.Running)
	}
	r := o.Running[0]
	if r.Task != "T-1" || r.Title != "title T-1" || r.State != hm.Working || r.Round != 2 || r.Started != "2026-11-30T08:30:00Z" ||
		r.Updated != "2026-11-30T10:30:00Z" || r.PRURL != "https://github.com/zz-test/www/pull/7" {
		t.Errorf("running: %+v", r)
	}
	if len(r.Sessions) != 2 || r.Sessions[0].Harness != HarnessClaudeCode || r.Sessions[0].Role != "coder" ||
		r.Sessions[1].Harness != HarnessCodex || r.Sessions[1].Model != "codex-mini" || r.Sessions[1].Started != "2026-11-30T09:00:00Z" {
		t.Errorf("sessions: %+v", r.Sessions)
	}

	if len(o.Goals) != 1 || o.Goals[0].ID != "G-1" {
		t.Fatalf("goals: %+v", o.Goals)
	}
	if got := o.Goals[0].Tasks; got["in_progress"] != 1 || got["blocked"] != 1 || got["done"] != 2 || len(got) != 3 {
		t.Errorf("goal task counts: %v", got)
	}

	if len(o.Projects) != 2 || o.Projects[0].ID != "api" || o.Projects[0].Dispatches || o.Projects[1].ID != "www" || !o.Projects[1].Dispatches ||
		o.Projects[1].GHRepo != "zz-test/www" || o.Projects[1].BaseBranch != "main" || o.Projects[1].OpenTasks != 2 { // T-5 belongs to a done goal: not open work
		t.Errorf("projects: %+v", o.Projects)
	}

	if len(o.Recent) != 1 || o.Recent[0].Task != "T-3" || o.Recent[0].Outcome != "merged" || o.Recent[0].Time != "2026-11-28T09:00:00Z" {
		t.Errorf("recent: %+v", o.Recent)
	}
	if o.Counts != (Counts{Running: 1, NeedsYou: 2, Open: 2, Done7d: 1}) {
		t.Errorf("counts: %+v", o.Counts)
	}
}

func TestOverviewRecentIsNewestFirstAndCappedAtTwenty(t *testing.T) {
	f := newFixture(t)
	f.project("www")
	f.goal("G-1", "www", "active", "claude")
	for i := 0; i < 25; i++ {
		id := "T-" + string(rune('a'+i))
		ended := fixedNow.Add(-time.Duration(i+1) * time.Hour).Format(time.RFC3339)
		f.task(id, "G-1", "done", ended)
		f.run(hm.Run{Task: id, Goal: "G-1", Project: "www", State: hm.Merged, Ended: ended})
	}
	o := decode[Overview](t, f.get("/api/v1/overview"))
	if len(o.Recent) != 20 || o.Recent[0].Task != "T-a" || o.Recent[19].Task != "T-t" {
		t.Fatalf("recent: %d, first %q last %q", len(o.Recent), o.Recent[0].Task, o.Recent[len(o.Recent)-1].Task)
	}
	for i := 1; i < len(o.Recent); i++ {
		if o.Recent[i].Time > o.Recent[i-1].Time {
			t.Fatalf("not newest first at %d", i)
		}
	}
}

func TestOverviewHeldOnTheOwnerMergeIsNeedsYou(t *testing.T) {
	f := newFixture(t)
	f.project("www")
	f.goal("G-1", "www", "active", "claude")
	f.task("T-1", "G-1", "in_progress", "2026-11-30T09:00:00Z")
	f.task("T-2", "G-1", "in_progress", "2026-11-30T09:00:00Z")
	f.run(hm.Run{Task: "T-1", Goal: "G-1", Project: "www", State: hm.Failed, FailReason: "merge blocked: tier T3, the owner merges", Ended: "2026-11-30T10:00:00Z"})
	f.run(hm.Run{Task: "T-2", Goal: "G-1", Project: "www", State: hm.Failed, FailReason: "gate failed", Ended: "2026-11-30T10:00:00Z"})
	o := decode[Overview](t, f.get("/api/v1/overview"))
	if len(o.NeedsYou) != 1 || o.NeedsYou[0].Task != "T-1" || !strings.Contains(o.NeedsYou[0].Reason, "the owner merges") {
		t.Errorf("needs_you: %+v", o.NeedsYou)
	}
	if len(o.Recent) != 1 || o.Recent[0].Task != "T-2" {
		t.Errorf("recent: %+v", o.Recent)
	}
}

func TestOverviewHeldRunWithItsAskIsListedOnce(t *testing.T) {
	f := newFixture(t)
	f.project("www")
	f.goal("G-1", "www", "active", "claude")
	f.task("T-1", "G-1", "in_progress", "2026-11-30T09:00:00Z")
	f.run(hm.Run{Task: "T-1", Goal: "G-1", Project: "www", State: hm.Held, Round: 2, MergeHold: "judge HOLD"})
	f.exec(`INSERT INTO hm_asks(ref, project, goal, task, question, asked_by, asked) VALUES(?,?,?,?,?,?,?)`,
		"held:T-1:2", "www", "G-1", "T-1", "T-1 is held for you", "runner", "2026-11-30T10:00:00Z")
	o := decode[Overview](t, f.get("/api/v1/overview"))
	if len(o.NeedsYou) != 1 || o.NeedsYou[0].Kind != "ask" || o.Counts.NeedsYou != 1 {
		t.Errorf("needs_you: %+v counts %+v", o.NeedsYou, o.Counts)
	}
}

func TestOverviewHarnessFilterKeepsTasksThatHaveNotRunYet(t *testing.T) {
	f := newFixture(t)
	f.project("www")
	f.goal("G-1", "www", "active", "claude")
	f.goal("G-2", "www", "active", "claude")
	f.task("T-1", "G-1", "in_progress", "2026-11-30T09:00:00Z")
	f.task("T-2", "G-1", "todo", "2026-11-30T09:00:00Z")
	f.task("T-3", "G-1", "ready", "2026-11-30T09:00:00Z")
	f.task("T-4", "G-2", "in_progress", "2026-11-30T09:00:00Z")
	f.session("s1", "T-1", "coder", "claude", "claude-x")
	f.session("s4", "T-4", "coder", "codex", "gpt-x") // G-2's org says claude, its only session says codex
	f.exec(`INSERT INTO hm_asks(ref, project, goal, task, question, asked_by, asked) VALUES('', '', '', '', 'which way?', 'planner', '2026-11-30T10:00:00Z')`)

	o := decode[Overview](t, f.get("/api/v1/overview?harness=claude-code"))
	if len(o.Goals) != 1 || o.Goals[0].ID != "G-1" || o.Goals[0].Tasks["todo"] != 1 || o.Goals[0].Tasks["ready"] != 1 || o.Counts.Open != 3 {
		t.Errorf("claude-code: goals %+v counts %+v", o.Goals, o.Counts)
	}
	if len(o.NeedsYou) != 1 {
		t.Errorf("a planner ask has no harness and stays: %+v", o.NeedsYou)
	}
	o = decode[Overview](t, f.get("/api/v1/overview?harness=codex"))
	if len(o.Goals) != 1 || o.Goals[0].ID != "G-2" || o.Counts.Open != 1 {
		t.Errorf("codex: goals %+v counts %+v", o.Goals, o.Counts)
	}
}

func TestOverviewFilters(t *testing.T) {
	f := newFixture(t)
	fillOverview(f)
	// T-1 has a claude and a codex session; T-2 only a claude one. A codex goal has a codex-only task.
	f.goal("G-3", "api", "active", "codex")
	f.task("T-6", "G-3", "in_progress", "2026-11-30T09:00:00Z")
	f.run(hm.Run{Task: "T-6", Goal: "G-3", Project: "api", State: hm.Judging, Dispatched: "2026-11-30T08:00:00Z"})
	f.session("s6", "T-6", "coder", "codex", "gpt-x")

	running := func(q string) []string {
		var ids []string
		for _, r := range decode[Overview](t, f.get("/api/v1/overview"+q)).Running {
			ids = append(ids, r.Task)
		}
		return ids
	}
	if got := strings.Join(running(""), ","); got != "T-6,T-1" {
		t.Errorf("unfiltered running: %s", got)
	}
	if got := strings.Join(running("?harness=codex"), ","); got != "T-6,T-1" {
		t.Errorf("codex: %s", got)
	}
	if got := strings.Join(running("?harness=claude-code"), ","); got != "T-1" {
		t.Errorf("claude-code: %s", got)
	}
	if got := running("?harness=cursor"); len(got) != 0 {
		t.Errorf("cursor: %v", got)
	}
	if got := strings.Join(running("?project=api"), ","); got != "T-6" {
		t.Errorf("project api: %s", got)
	}

	o := decode[Overview](t, f.get("/api/v1/overview?harness=claude-code"))
	for _, n := range o.NeedsYou {
		if n.Task != "T-1" && n.Task != "T-2" {
			t.Errorf("claude-code needs_you has %+v", n)
		}
	}
	for _, g := range o.Goals {
		if g.ID == "G-3" {
			t.Errorf("claude-code goals has the codex goal")
		}
	}

	for _, q := range []string{"?project=nope", "?harness=nope", "?project=nope&harness=codex"} {
		o := decode[Overview](t, f.get("/api/v1/overview"+q))
		if f.get("/api/v1/overview"+q).Code != 200 || len(o.NeedsYou)+len(o.Running)+len(o.Goals)+len(o.Projects)+len(o.Recent) != 0 || o.Counts != (Counts{}) {
			t.Errorf("%s: not empty: %+v", q, o)
		}
	}
}

func TestMetaDefaultAndConfiguredHarnesses(t *testing.T) {
	f := newFixture(t)
	m := decode[Meta](t, f.get("/api/v1/meta"))
	if m.Version != "test" || m.Now != "2026-11-30T12:00:00Z" || m.HomeName != "myhome" || strings.Contains(m.HomeName, string(os.PathSeparator)) {
		t.Errorf("meta: %+v", m)
	}
	if strings.Join(m.Harnesses, ",") != "claude-code,codex" {
		t.Errorf("harnesses: %v", m.Harnesses)
	}
	if len(m.Pages) != 9 {
		t.Fatalf("pages: %+v", m.Pages)
	}
	built := 0
	for _, p := range m.Pages {
		if p.Built {
			built++
			if p.Title != "Overview" {
				t.Errorf("built page %+v", p)
			}
		}
		if !strings.HasPrefix(p.API, "/api/v1/") || p.Path == "" || p.Title == "" {
			t.Errorf("page %+v", p)
		}
	}
	if built != 1 {
		t.Errorf("built pages: %d", built)
	}
	if strings.Contains(f.get("/api/v1/meta").Body.String(), f.home) {
		t.Error("meta leaks the full home path")
	}

	f.exec(`INSERT INTO hm_config(key, value) VALUES('machine_name','box1')`)
	if m := decode[Meta](t, f.get("/api/v1/meta")); m.Machine != "box1" {
		t.Errorf("machine %q", m.Machine)
	}
	// `hivemill ui` sets only DBPathFn; meta must read the machine name through it too.
	fn := New(Config{Home: f.home, DBPathFn: func() string { return f.db }, Now: func() time.Time { return fixedNow }, Version: "test"})
	rec := httptest.NewRecorder()
	fn.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/meta", nil))
	if m := decode[Meta](t, rec); m.Machine != "box1" {
		t.Errorf("machine through DBPathFn %q", m.Machine)
	}

	hs, err := ParseHarnesses("claude-code, cursor")
	if err != nil {
		t.Fatal(err)
	}
	f.srv = New(Config{Home: f.home, DBPath: f.db, Harnesses: hs, Now: func() time.Time { return fixedNow }})
	if got := decode[Meta](t, f.get("/api/v1/meta")).Harnesses; strings.Join(got, ",") != "claude-code,cursor" {
		t.Errorf("configured: %v", got)
	}
}

func TestParseHarnesses(t *testing.T) {
	if hs, err := ParseHarnesses(""); err != nil || strings.Join(hs, ",") != "claude-code,codex" {
		t.Errorf("default: %v %v", hs, err)
	}
	_, err := ParseHarnesses("claude-code,gemini")
	if err == nil || !strings.Contains(err.Error(), "gemini") {
		t.Errorf("unknown name: %v", err)
	}
	if hs, _ := ParseHarnesses("codex,codex"); len(hs) != 1 {
		t.Errorf("duplicates: %v", hs)
	}
}

func TestHarnessOf(t *testing.T) {
	for _, c := range []struct{ agent, model, org, want string }{
		{"claude", "", "", HarnessClaudeCode},
		{"", "claude-opus-5-5", "", HarnessClaudeCode},
		{"", "codex-mini", "", HarnessCodex},
		{"codex", "claude-x", "", HarnessCodex},
		{"Cursor", "", "", HarnessCursor},
		{"", "", "codex", HarnessCodex},
		{"", "", "claude", HarnessClaudeCode},
		{"", "gpt-x", "", HarnessOther},
		{"", "", "", HarnessOther},
	} {
		if got := HarnessOf(c.agent, c.model, c.org); got != c.want {
			t.Errorf("HarnessOf(%q,%q,%q) = %q, want %q", c.agent, c.model, c.org, got, c.want)
		}
	}
}

func TestEveryRouteIsReadOnly(t *testing.T) {
	f := newFixture(t)
	fillOverview(f)
	before, err := os.ReadFile(f.db)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"/api/v1/meta", "/api/v1/overview", "/api/v1/overview?project=www&harness=codex", "/api/x", "/", "/goals"} {
		f.get(p)
	}
	for _, pg := range Pages() {
		f.get(pg.API)
		f.get(pg.Path)
	}
	after, err := os.ReadFile(f.db)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Error("the database file changed after reading every route")
	}

	c, err := data.Connect(f.db)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if _, err := c.Exec(`INSERT INTO hm_config(key, value) VALUES('x','y')`); err == nil {
		t.Error("a write through the read-only connection succeeded")
	}
	if _, err := c.Exec(`CREATE TABLE zz(a)`); err == nil {
		t.Error("a schema change through the read-only connection succeeded")
	}
}

func TestRoutingAndFallback(t *testing.T) {
	f := newFixture(t)
	for _, m := range []string{http.MethodPost, http.MethodPut, http.MethodDelete, http.MethodPatch} {
		for _, p := range []string{"/api/v1/overview", "/api/v1/meta"} {
			rec := f.do(m, p)
			if rec.Code != http.StatusMethodNotAllowed || rec.Header().Get("Allow") != "GET" {
				t.Errorf("%s %s: %d allow %q", m, p, rec.Code, rec.Header().Get("Allow"))
			}
			if e := decode[map[string]string](t, rec)["error"]; e == "" {
				t.Errorf("%s %s: no error text", m, p)
			}
		}
	}
	for _, p := range []string{"/api/x", "/api/v1/nope", "/api", "/api/v1/goals"} {
		rec := f.get(p)
		if rec.Code != http.StatusNotFound || decode[map[string]string](t, rec)["error"] == "" ||
			rec.Header().Get("Content-Type") != "application/json; charset=utf-8" || rec.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("%s: %d %q %q", p, rec.Code, rec.Header().Get("Content-Type"), rec.Body)
		}
	}
	index, err := distFS.ReadFile("dist/index.html")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(index), "<script") {
		t.Error("the placeholder has a script")
	}
	for _, p := range []string{"/", "/index.html", "/goals", "/goals/G-1", "/no/such/file.js"} {
		rec := f.get(p)
		if rec.Code != 200 || rec.Body.String() != string(index) || !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/html") {
			t.Errorf("%s: %d %q", p, rec.Code, rec.Header().Get("Content-Type"))
		}
	}
	if rec := f.do(http.MethodPost, "/goals"); rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST /goals: %d", rec.Code)
	}
}

func TestMissingDatabaseIs503AndCreatesNothing(t *testing.T) {
	home := filepath.Join(t.TempDir(), "empty")
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatal(err)
	}
	db := filepath.Join(home, "db", "factory.db")
	srv := New(Config{Home: home, DBPath: db, Now: func() time.Time { return fixedNow }})
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/overview", nil))
	if rec.Code != http.StatusServiceUnavailable || decode[map[string]string](t, rec)["error"] == "" {
		t.Errorf("overview: %d %s", rec.Code, rec.Body)
	}
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/meta", nil))
	if rec.Code != 200 {
		t.Errorf("meta without a database: %d", rec.Code)
	}
	ents, err := os.ReadDir(home)
	if err != nil || len(ents) != 0 {
		t.Errorf("home not empty: %v %v", ents, err)
	}
}

func TestAnUnreadableRowDoesNotHideTheRest(t *testing.T) {
	f := newFixture(t)
	f.project("www")
	f.goal("G-1", "www", "active", "claude")
	f.task("T-1", "G-1", "in_progress", "2026-11-30T09:00:00Z")
	f.exec(`INSERT INTO hm_runs(task, state, data, updated) VALUES('T-9','working','not json','2026-11-30T09:00:00Z')`)
	f.run(hm.Run{Task: "T-1", Goal: "G-1", Project: "www", State: hm.Working})
	o := decode[Overview](t, f.get("/api/v1/overview"))
	if len(o.Running) != 1 || o.Running[0].Task != "T-1" {
		t.Errorf("running: %+v", o.Running)
	}
}

func TestStaticHeadAndLoopback(t *testing.T) {
	f := newFixture(t)
	if rec := f.do(http.MethodHead, "/"); rec.Code != 200 || rec.Body.Len() != 0 {
		t.Errorf("HEAD /: %d, %d bytes", rec.Code, rec.Body.Len())
	}
	ts := httptest.NewServer(f.srv.Handler())
	defer ts.Close()
	if host, _, _ := net.SplitHostPort(strings.TrimPrefix(ts.URL, "http://")); host != "127.0.0.1" {
		t.Errorf("test server host %q", host)
	}
}

func TestOverviewAskThatNamesOnlyAGoalFollowsTheGoalProject(t *testing.T) {
	f := newFixture(t)
	f.project("www")
	f.project("other")
	f.goal("G-1", "www", "active", "claude")
	f.exec(`INSERT INTO hm_asks(ref, project, goal, task, question, asked_by, asked) VALUES('', '', 'G-1', '', 'scope?', 'planner', '2026-11-30T10:00:00Z')`)

	o := decode[Overview](t, f.get("/api/v1/overview?project=www"))
	if len(o.NeedsYou) != 1 || o.NeedsYou[0].Project != "www" || o.NeedsYou[0].Title != "goal G-1" {
		t.Errorf("project www: %+v", o.NeedsYou)
	}
	o = decode[Overview](t, f.get("/api/v1/overview?project=other"))
	if len(o.NeedsYou) != 0 {
		t.Errorf("project other must not see it: %+v", o.NeedsYou)
	}
}

func TestDBPathFnIsResolvedPerRequest(t *testing.T) {
	f := newFixture(t)
	path := filepath.Join(f.home, "later.db")
	srv := New(Config{Home: f.home, DBPathFn: func() string { return path }, Now: func() time.Time { return fixedNow }, Version: "test"})
	get := func() int {
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/overview", nil))
		return rec.Code
	}
	if code := get(); code != http.StatusServiceUnavailable {
		t.Fatalf("before the database exists: %d", code)
	}
	path = f.db // `hivemill init` made it after the server started
	if code := get(); code != http.StatusOK {
		t.Fatalf("after the database exists: %d", code)
	}
}

func TestOverviewStaleHeldAskDoesNotHideTheCurrentHold(t *testing.T) {
	f := newFixture(t)
	f.project("www")
	f.goal("G-1", "www", "active", "claude")
	f.task("T-1", "G-1", "in_progress", "2026-11-30T09:00:00Z")
	f.run(hm.Run{Task: "T-1", Goal: "G-1", Project: "www", State: hm.Held, Round: 2, MergeHold: "judge HOLD again"})
	f.exec(`INSERT INTO hm_asks(ref, project, goal, task, question, asked_by, asked) VALUES(?,?,?,?,?,?,?)`,
		"held:T-1:1", "www", "G-1", "T-1", "old hold", "runner", "2026-11-29T10:00:00Z")
	o := decode[Overview](t, f.get("/api/v1/overview"))
	if len(o.NeedsYou) != 2 || o.NeedsYou[1].Kind != "hold" || o.NeedsYou[1].Reason != "judge HOLD again" {
		t.Errorf("needs_you: %+v", o.NeedsYou)
	}
}

func TestOverviewOpenTasksCountOnlyActiveGoals(t *testing.T) {
	f := newFixture(t)
	f.project("www")
	f.goal("G-1", "www", "active", "claude")
	f.goal("G-2", "www", "cancelled", "claude")
	f.task("T-1", "G-1", "todo", "2026-11-30T09:00:00Z")
	f.task("T-2", "G-2", "todo", "2026-11-30T09:00:00Z")
	o := decode[Overview](t, f.get("/api/v1/overview"))
	if o.Counts.Open != 1 || len(o.Projects) != 1 || o.Projects[0].OpenTasks != 1 {
		t.Errorf("counts %+v projects %+v", o.Counts, o.Projects)
	}
}
