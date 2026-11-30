# Web UI for a runner home (TypeScript frontend, Go JSON API)

This is the design of `hivemill ui`, the read-only web UI for a runner-only home. The legacy page ([web-ui.md](web-ui.md)) is built for the paused chain of agents and reads tables a runner home does not have. Only the Overview page is built so far; every other page below is planned.

## Why

A runner home (made by `hivemill init`) has the `hm_*` tables, `projects`, `goals`, `tasks`, `events` and `verdicts`. It has no `teams`, no legacy agent rows and no `factory serve`. The owner still needs one place to see what needs them, what runs, and what finished. `hivemill ui` gives that without running the legacy server and without opening the database for writing.

## The package and the command

- Package `go/internal/webui`: the JSON API under `/api/v1/` and the embedded frontend. It is separate from `go/internal/hm`; `hivemill obs` is unchanged.
- Command `hivemill ui [--listen HOST] [--port N]`. The default is `127.0.0.1:7470`. The home comes from `FACTORY_HOME`. `--listen` takes an IP literal or `localhost`, as for `hivemill obs`; anything else exits 2.
- Every `/api/v1/*` route answers GET only (405 otherwise) with `application/json; charset=utf-8` and `Cache-Control: no-store`. An unknown `/api/*` path is a 404 `{"error": ...}`. Every other path serves the embedded `dist/` file, or `dist/index.html` when there is none, so a page URL such as `/goals` loads the app.
- Times in answers are RFC 3339 UTC strings. The server clock is injected, so tests fix it.

## The read-only rule

The database is opened with `mode=ro` and `query_only`. Nothing in the package writes, creates or migrates it. A home without a database answers 503 `{"error": ...}` on every data route and no file is created. `/api/v1/meta` needs no database. The UI never shows prompt text, message bodies or task specs.

## The harness setting

The harnesses are `claude-code`, `codex` and `cursor`. `HIVEMILL_UI_HARNESSES` is a comma-separated list and defaults to `claude-code,codex`. An unknown name makes `hivemill ui` exit 2 and name it. One function (`HarnessOf`) derives the harness of a session from `hm_sessions.agent` and `model`, and of a legacy goal from `goals.org`. Pages take `?harness=` to filter; an unknown value gives empty lists, not an error.

## Static assets

The frontend is TypeScript built by esbuild into `go/internal/webui/dist/`. The built files are committed and embedded with `//go:embed dist`, so the binary needs no Node at runtime and a clone needs no build step. Until the frontend lands, `dist/index.html` is a placeholder with no script.

## Pages

`GET /api/v1/meta` lists these pages with `built: true|false`, so the frontend shows what exists.

| Page | Route | API endpoint | Reads | Shows | Status |
| --- | --- | --- | --- | --- | --- |
| Overview | `/` | `/api/v1/overview` | `hm_asks`, `hm_runs`, `hm_sessions`, `goals`, `tasks`, `projects`, `hm_config` | What needs the owner (open asks, held runs with the reason), running runs with their sessions, active goals, projects, the last 20 finished runs and four counts | built |
| Goals | `/goals` | `/api/v1/goals` | `goals`, `tasks`, `projects` | Every goal with its tasks by status and its progress | planned |
| Tasks | `/tasks` | `/api/v1/tasks` | `tasks`, `hm_runs`, `verdicts` | Tasks with their run state, rounds, PR and verdict | planned |
| Agents | `/agents` | `/api/v1/agents` | `hm_sessions`, `hm_runs` | Sessions by role, harness and model, and what each works on | planned |
| Throughput | `/throughput` | `/api/v1/throughput` | `hm_runs`, `events` | Merged and failed runs per day, time from dispatch to merge | planned |
| Quality | `/quality` | `/api/v1/quality` | `verdicts`, `hm_runs`, `events` | Judge verdicts, rounds per task, held and reverted runs | planned |
| Tokens | `/tokens` | `/api/v1/tokens` | `hm_sessions`, `events` | Token use and cost by harness, model and day | planned |
| Resources | `/resources` | `/api/v1/resources` | `hm_config`, `hm_sessions` | Machines and slots in use | planned |
| Changelog | `/changelog` | `/api/v1/changelog` | `events` | Recent merged tasks and events, newest first | planned |

The Overview answer is `{now, filter, needs_you, running, goals, projects, recent, counts}`. `counts` is `{running, needs_you, open_tasks, done_7d}` (`done_7d` counts done tasks by their last update in the past 7 days). Filters are `?project=` and `?harness=`.
