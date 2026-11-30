package webui

import (
	"path/filepath"

	"factory/go/internal/hm"
	"factory/go/internal/web/data"
)

// Page is one page of the UI: its route, the API endpoint it reads, and whether the frontend has built it yet.
type Page struct {
	Path  string `json:"path"`
	Title string `json:"title"`
	API   string `json:"api"`
	Built bool   `json:"built"`
}

// Pages lists the nine pages of the UI. Only the overview is built in this task.
func Pages() []Page {
	return []Page{
		{"/", "Overview", "/api/v1/overview", true},
		{"/goals", "Goals", "/api/v1/goals", false},
		{"/tasks", "Tasks", "/api/v1/tasks", false},
		{"/agents", "Agents", "/api/v1/agents", false},
		{"/throughput", "Throughput", "/api/v1/throughput", false},
		{"/quality", "Quality", "/api/v1/quality", false},
		{"/tokens", "Tokens", "/api/v1/tokens", false},
		{"/resources", "Resources", "/api/v1/resources", false},
		{"/changelog", "Changelog", "/api/v1/changelog", false},
	}
}

// Meta is the answer of /api/v1/meta.
type Meta struct {
	Version   string   `json:"version"`
	Machine   string   `json:"machine"`
	HomeName  string   `json:"home_name"`
	Now       string   `json:"now"`
	Harnesses []string `json:"harnesses"`
	Pages     []Page   `json:"pages"`
}

// meta needs no table: the machine name is hm_config machine_name when the database can be read, else the host name.
func (s *Server) meta() Meta {
	machine := ""
	if c, err := data.Connect(s.cfg.DBPath); err == nil {
		machine = cfg(c, "machine_name")
		c.Close()
	}
	return Meta{
		Version:   s.cfg.Version,
		Machine:   hm.MachineName(machine),
		HomeName:  filepath.Base(filepath.Clean(s.cfg.Home)),
		Now:       utc(s.cfg.Now()),
		Harnesses: s.cfg.Harnesses,
		Pages:     Pages(),
	}
}
