package webui

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"factory/go/internal/hm"
	"factory/go/internal/web/data"
)

// utc formats a time as the RFC 3339 UTC string every time field of the API uses.
func utc(t time.Time) string { return t.UTC().Format(time.RFC3339) }

// parseTime reads a stored timestamp (RFC 3339, with an offset or Z); ok is false for anything else.
func parseTime(s string) (time.Time, bool) {
	t, err := time.Parse(time.RFC3339, strings.TrimSpace(s))
	return t, err == nil
}

// normTime turns a stored timestamp into the API form, "" when it is empty or not a time.
func normTime(s string) string {
	if t, ok := parseTime(s); ok {
		return utc(t)
	}
	return ""
}

// cfg reads one hm_config key; a missing row (or table) is the runner's built-in default.
func cfg(c *data.Conn, key string) string {
	var v string
	if err := c.QueryRow(`SELECT value FROM hm_config WHERE key=?`, key).Scan(&v); err != nil {
		return hm.Defaults[key]
	}
	return v
}

// SessionLine is one session of a run as the overview shows it.
type SessionLine struct {
	Role    string `json:"role"`
	Model   string `json:"model"`
	Effort  string `json:"effort"`
	Harness string `json:"harness"`
	Started string `json:"started"`
}

// NeedsYou is one thing that waits for the owner: an open ask, or a run the runner holds for the owner.
type NeedsYou struct {
	Kind     string `json:"kind"` // ask | hold
	ID       string `json:"id"`   // the ask id, or the task id of the held run
	Project  string `json:"project"`
	Goal     string `json:"goal"`
	Task     string `json:"task"`
	Title    string `json:"title"`
	Question string `json:"question"` // an ask
	Asked    string `json:"asked"`    // an ask
	State    string `json:"state"`    // a hold: the run state
	Reason   string `json:"reason"`   // a hold: why the runner holds it
	PRURL    string `json:"pr_url"`
	Since    string `json:"since"` // a hold
}

// RunningRun is one active run.
type RunningRun struct {
	Task     string        `json:"task"`
	Title    string        `json:"title"`
	Project  string        `json:"project"`
	Goal     string        `json:"goal"`
	State    string        `json:"state"`
	Round    int           `json:"round"`
	Started  string        `json:"started"`
	Updated  string        `json:"updated"`
	PRURL    string        `json:"pr_url"`
	Sessions []SessionLine `json:"sessions"`
}

// GoalLine is one active goal.
type GoalLine struct {
	ID       string         `json:"id"`
	Title    string         `json:"title"`
	Project  string         `json:"project"`
	Priority int            `json:"priority"`
	Tasks    map[string]int `json:"tasks"` // task count by status
}

// ProjectLine is one project.
type ProjectLine struct {
	ID         string `json:"id"`
	GHRepo     string `json:"gh_repo"`
	BaseBranch string `json:"base_branch"`
	OpenTasks  int    `json:"open_tasks"`
	Dispatches bool   `json:"dispatches"` // the runner picks ready tasks from it (config projects)
}

// RecentRun is one finished run.
type RecentRun struct {
	Task    string `json:"task"`
	Title   string `json:"title"`
	Project string `json:"project"`
	Goal    string `json:"goal"`
	State   string `json:"state"`
	Outcome string `json:"outcome"`
	Time    string `json:"time"`
	PRURL   string `json:"pr_url"`
}

// Counts are the numbers on top of the overview.
type Counts struct {
	Running  int `json:"running"`
	NeedsYou int `json:"needs_you"`
	Open     int `json:"open_tasks"`
	Done7d   int `json:"done_7d"`
}

// Filter echoes the query of an overview.
type Filter struct {
	Project string `json:"project"`
	Harness string `json:"harness"`
}

// Overview is the answer of /api/v1/overview.
type Overview struct {
	Now      string        `json:"now"`
	Filter   Filter        `json:"filter"`
	NeedsYou []NeedsYou    `json:"needs_you"`
	Running  []RunningRun  `json:"running"`
	Goals    []GoalLine    `json:"goals"`
	Projects []ProjectLine `json:"projects"`
	Recent   []RecentRun   `json:"recent"`
	Counts   Counts        `json:"counts"`
}

type taskRow struct {
	ID, Title, Status, Goal, Project, Updated string
}

type goalRow struct {
	ID, Title, Project, Status, Org string
	Priority                        int
}

type runRow struct {
	run     *hm.Run
	updated string
}

type askRow struct {
	id, ref, project, goal, task, question, asked string
}

const (
	recentLimit = 20
	doneWindow  = 7 * 24 * time.Hour
)

func (s *Server) overview(c *data.Conn, r *http.Request) (any, error) {
	q := r.URL.Query()
	return BuildOverview(c, s.cfg.Now(), Filter{Project: q.Get("project"), Harness: q.Get("harness")})
}

// BuildOverview reads the overview from c as of now. It never calls the clock itself and never writes.
//
// The filters: project keeps what belongs to that project; harness keeps the runs (and asks, tasks) that have a
// session of that harness, and the goals whose org or whose tasks' sessions are of it.
func BuildOverview(c *data.Conn, now time.Time, f Filter) (*Overview, error) {
	goals, err := loadGoals(c)
	if err != nil {
		return nil, err
	}
	tasks, err := loadTasks(c, goals)
	if err != nil {
		return nil, err
	}
	sessions, err := loadSessions(c)
	if err != nil {
		return nil, err
	}
	runs, err := loadRuns(c)
	if err != nil {
		return nil, err
	}
	asks, err := loadAsks(c)
	if err != nil {
		return nil, err
	}
	projects, err := loadProjects(c)
	if err != nil {
		return nil, err
	}
	dispatch := map[string]bool{}
	for _, p := range strings.Split(cfg(c, "projects"), ",") {
		if p = strings.TrimSpace(p); p != "" {
			dispatch[p] = true
		}
	}

	// A task's harness is its sessions' harnesses; a goal's is its tasks' sessions', or its legacy org when none of
	// them has run yet. A task without sessions (todo, ready, blocked) takes its goal's.
	taskHarness := map[string]map[string]bool{}
	for task, ss := range sessions {
		set := map[string]bool{}
		for _, x := range ss {
			set[x.Harness] = true
		}
		taskHarness[task] = set
	}
	goalHarness := map[string]map[string]bool{}
	for id := range goals {
		goalHarness[id] = map[string]bool{}
	}
	for id, t := range tasks {
		if g := goalHarness[t.Goal]; g != nil {
			for h := range taskHarness[id] {
				g[h] = true
			}
		}
	}
	for id, g := range goals {
		if len(goalHarness[id]) == 0 {
			goalHarness[id][HarnessOf("", "", g.Org)] = true
		}
	}
	projectOK := func(p string) bool { return f.Project == "" || p == f.Project }
	harnessTask := func(id string) bool {
		if f.Harness == "" {
			return true
		}
		if set := taskHarness[id]; len(set) > 0 {
			return set[f.Harness]
		}
		t, ok := tasks[id]
		return ok && goalHarness[t.Goal][f.Harness]
	}
	// An ask names a task, else a goal; one that names neither (a planner question) has no harness and stays.
	harnessAsk := func(a askRow) bool {
		switch {
		case f.Harness == "":
			return true
		case a.task != "":
			return harnessTask(a.task)
		case a.goal != "":
			return goalHarness[a.goal][f.Harness]
		}
		return true
	}
	runProject := func(run *hm.Run) string {
		if run.Project != "" {
			return run.Project
		}
		return tasks[run.Task].Project
	}
	runGoal := func(run *hm.Run) string {
		if run.Goal != "" {
			return run.Goal
		}
		return tasks[run.Task].Goal
	}

	o := &Overview{Now: utc(now), Filter: f, NeedsYou: []NeedsYou{}, Running: []RunningRun{}, Goals: []GoalLine{},
		Projects: []ProjectLine{}, Recent: []RecentRun{}}

	// The runner files an ask for every held run; that ask carries the hold, so the run is not listed a second time.
	heldAsk := map[string]bool{}
	for _, a := range asks {
		project := a.project
		if project == "" {
			project = tasks[a.task].Project
		}
		if project == "" {
			project = goals[a.goal].Project
		}
		title := tasks[a.task].Title
		if title == "" {
			title = goals[a.goal].Title
		}
		if !projectOK(project) || !harnessAsk(a) {
			continue
		}
		if strings.HasPrefix(a.ref, "held:") {
			heldAsk[a.ref] = true
		}
		o.NeedsYou = append(o.NeedsYou, NeedsYou{Kind: "ask", ID: a.id, Project: project, Goal: a.goal, Task: a.task,
			Title: title, Question: a.question, Asked: normTime(a.asked)})
	}

	var recent []runRow
	recentAt := map[string]time.Time{}
	for _, row := range runs {
		run := row.run
		if run.Eval || !projectOK(runProject(run)) || !harnessTask(run.Task) {
			continue
		}
		switch {
		case hm.Active(run.State):
			rr := RunningRun{Task: run.Task, Title: tasks[run.Task].Title, Project: runProject(run), Goal: runGoal(run),
				State: run.State, Round: run.Round, Started: normTime(run.Dispatched), Updated: normTime(row.updated),
				PRURL: run.PRURL, Sessions: sessions[run.Task]}
			if rr.Sessions == nil {
				rr.Sessions = []SessionLine{}
			}
			o.Running = append(o.Running, rr)
		case heldForOwner(run):
			if heldAsk[fmt.Sprintf("held:%s:%d", run.Task, run.Round)] { // the ref the runner files (hm heldRef)
				continue
			}
			reason := firstText(run.MergeHold, run.FailReason, run.Outcome)
			since := firstText(normTime(run.Ended), normTime(row.updated))
			o.NeedsYou = append(o.NeedsYou, NeedsYou{Kind: "hold", ID: run.Task, Project: runProject(run), Goal: runGoal(run),
				Task: run.Task, Title: tasks[run.Task].Title, State: run.State, Reason: reason, PRURL: run.PRURL, Since: since})
		case finished(run.State):
			recentAt[run.Task] = firstTime(run.Ended, run.Merged, row.updated)
			recent = append(recent, row)
		}
	}
	sort.SliceStable(o.Running, func(i, j int) bool { return o.Running[i].Started < o.Running[j].Started })
	sort.SliceStable(recent, func(i, j int) bool {
		a, b := recentAt[recent[i].run.Task], recentAt[recent[j].run.Task]
		if !a.Equal(b) {
			return a.After(b)
		}
		return recent[i].run.Task > recent[j].run.Task
	})
	if len(recent) > recentLimit {
		recent = recent[:recentLimit]
	}
	for _, row := range recent {
		run := row.run
		t := ""
		if at := recentAt[run.Task]; !at.IsZero() {
			t = utc(at)
		}
		o.Recent = append(o.Recent, RecentRun{Task: run.Task, Title: tasks[run.Task].Title, Project: runProject(run),
			Goal: runGoal(run), State: run.State, Outcome: firstText(run.Outcome, run.State), Time: t, PRURL: run.PRURL})
	}

	// goals: the active ones, with their task counts by status
	ids := make([]string, 0, len(goals))
	for id, g := range goals {
		if g.Status == "active" && projectOK(g.Project) && (f.Harness == "" || goalHarness[id][f.Harness]) {
			ids = append(ids, id)
		}
	}
	sort.Slice(ids, func(i, j int) bool {
		a, b := goals[ids[i]], goals[ids[j]]
		if a.Priority != b.Priority {
			return a.Priority < b.Priority
		}
		return a.ID < b.ID
	})
	byGoal := map[string]int{}
	for _, id := range ids {
		g := goals[id]
		byGoal[id] = len(o.Goals)
		o.Goals = append(o.Goals, GoalLine{ID: g.ID, Title: g.Title, Project: g.Project, Priority: g.Priority, Tasks: map[string]int{}})
	}
	openByProject := map[string]int{}
	for _, t := range tasks {
		if i, ok := byGoal[t.Goal]; ok && harnessTask(t.ID) {
			o.Goals[i].Tasks[t.Status]++
		}
		if !projectOK(t.Project) || !harnessTask(t.ID) {
			continue
		}
		switch t.Status {
		case "done":
			if at, ok := parseTime(t.Updated); ok && !at.Before(now.Add(-doneWindow)) && !at.After(now) {
				o.Counts.Done7d++
			}
		case "cancelled":
		default:
			// Open work is the work of active goals: a done, cancelled or proposed goal's tasks are not pickable.
			if goals[t.Goal].Status != "active" {
				continue
			}
			o.Counts.Open++
			openByProject[t.Project]++
		}
	}
	// A project has no harness of its own: under a harness filter it stays only when something of it survived.
	survived := map[string]bool{}
	if f.Harness != "" {
		for _, g := range o.Goals {
			survived[g.Project] = true
		}
		for _, r := range o.Running {
			survived[r.Project] = true
		}
		for _, n := range o.NeedsYou {
			survived[n.Project] = true
		}
		for _, r := range o.Recent {
			survived[r.Project] = true
		}
		for p := range openByProject {
			survived[p] = true
		}
	}
	for _, p := range projects {
		if !projectOK(p.ID) || (f.Harness != "" && !survived[p.ID]) {
			continue
		}
		p.OpenTasks, p.Dispatches = openByProject[p.ID], dispatch[p.ID]
		o.Projects = append(o.Projects, p)
	}
	o.Counts.Running, o.Counts.NeedsYou = len(o.Running), len(o.NeedsYou)
	return o, nil
}

func finished(state string) bool {
	switch state {
	case hm.Merged, hm.Failed, hm.Reverted, hm.Cancelled:
		return true
	}
	return false
}

// heldForOwner is the runner's rule for a run that waits on the owner: held, or a merge the runner may not do itself.
func heldForOwner(run *hm.Run) bool {
	return run.State == hm.Held ||
		(run.State == hm.Failed && strings.HasPrefix(run.FailReason, "merge blocked: ") && hm.OwnerMerges(run.FailReason))
}

func firstText(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

func firstTime(vals ...string) time.Time {
	for _, v := range vals {
		if t, ok := parseTime(v); ok {
			return t
		}
	}
	return time.Time{}
}

func loadGoals(c *data.Conn) (map[string]goalRow, error) {
	rows, err := c.Query(`SELECT id, title, COALESCE(project_id,''), status, COALESCE(org,''), priority FROM goals`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]goalRow{}
	for rows.Next() {
		var g goalRow
		if err := rows.Scan(&g.ID, &g.Title, &g.Project, &g.Status, &g.Org, &g.Priority); err != nil {
			return nil, err
		}
		out[g.ID] = g
	}
	return out, rows.Err()
}

func loadTasks(c *data.Conn, goals map[string]goalRow) (map[string]taskRow, error) {
	rows, err := c.Query(`SELECT id, title, status, goal_id, updated FROM tasks`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]taskRow{}
	for rows.Next() {
		var t taskRow
		if err := rows.Scan(&t.ID, &t.Title, &t.Status, &t.Goal, &t.Updated); err != nil {
			return nil, err
		}
		t.Project = goals[t.Goal].Project
		out[t.ID] = t
	}
	return out, rows.Err()
}

func loadSessions(c *data.Conn) (map[string][]SessionLine, error) {
	rows, err := c.Query(`SELECT task, role, COALESCE(agent,''), COALESCE(model,''), COALESCE(effort,''), started FROM hm_sessions ORDER BY started, sid`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]SessionLine{}
	for rows.Next() {
		var task, agent string
		var s SessionLine
		if err := rows.Scan(&task, &s.Role, &agent, &s.Model, &s.Effort, &s.Started); err != nil {
			return nil, err
		}
		s.Harness = HarnessOf(agent, s.Model, "")
		s.Started = normTime(s.Started)
		out[task] = append(out[task], s)
	}
	return out, rows.Err()
}

// loadRuns decodes the JSON of every hm_runs row. A row that does not decode is skipped: the page shows the rest.
func loadRuns(c *data.Conn) ([]runRow, error) {
	rows, err := c.Query(`SELECT task, state, data, updated FROM hm_runs ORDER BY task`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []runRow
	for rows.Next() {
		var task, state, blob, updated string
		if err := rows.Scan(&task, &state, &blob, &updated); err != nil {
			return nil, err
		}
		var run hm.Run
		if json.Unmarshal([]byte(blob), &run) != nil {
			continue
		}
		run.Task, run.State = task, state // the columns are the keys the runner updates together with the JSON
		out = append(out, runRow{&run, updated})
	}
	return out, rows.Err()
}

func loadAsks(c *data.Conn) ([]askRow, error) {
	rows, err := c.Query(`SELECT id, ref, project, goal, task, question, asked FROM hm_asks WHERE status='open' ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []askRow
	for rows.Next() {
		var id int64
		var a askRow
		if err := rows.Scan(&id, &a.ref, &a.project, &a.goal, &a.task, &a.question, &a.asked); err != nil {
			return nil, err
		}
		a.id = strconv.FormatInt(id, 10)
		out = append(out, a)
	}
	return out, rows.Err()
}

func loadProjects(c *data.Conn) ([]ProjectLine, error) {
	rows, err := c.Query(`SELECT id, COALESCE(gh_repo,''), COALESCE(base_branch,'') FROM projects ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ProjectLine
	for rows.Next() {
		var p ProjectLine
		if err := rows.Scan(&p.ID, &p.GHRepo, &p.BaseBranch); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}
