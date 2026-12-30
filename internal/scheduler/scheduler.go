// Package scheduler maps backup plans to cron entries.
package scheduler

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/robfig/cron/v3"

	"backuppilot/internal/store"
)

var parser = cron.NewParser(cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow | cron.Descriptor)

// Presets map to default cron expressions (the UI may adjust the time of day).
var Presets = map[string]string{
	"hourly":      "0 * * * *",
	"twice_daily": "0 0,12 * * *",
	"daily":       "0 2 * * *",
	"weekly":      "0 2 * * 0",
	"monthly":     "0 2 1 * *",
	"yearly":      "0 2 1 1 *",
}

func Validate(expr string) (cron.Schedule, error) {
	expr = strings.TrimSpace(expr)
	if expr == "" {
		return nil, fmt.Errorf("cron expression is required")
	}
	s, err := parser.Parse(expr)
	if err != nil {
		return nil, fmt.Errorf("invalid cron expression %q: %v", expr, err)
	}
	return s, nil
}

// IntervalHours approximates the time between two runs.
func IntervalHours(expr string) float64 {
	s, err := Validate(expr)
	if err != nil {
		return 24
	}
	a := s.Next(time.Now())
	b := s.Next(a)
	return b.Sub(a).Hours()
}

type Scheduler struct {
	c       *cron.Cron
	mu      sync.Mutex
	entries map[int64]cron.EntryID
	trigger func(planID int64)
}

func New(loc *time.Location, trigger func(planID int64)) *Scheduler {
	return &Scheduler{
		c:       cron.New(cron.WithParser(parser), cron.WithLocation(loc)),
		entries: map[int64]cron.EntryID{},
		trigger: trigger,
	}
}

func (s *Scheduler) Start()                { s.c.Start() }
func (s *Scheduler) Stop() context.Context { return s.c.Stop() }

// Sync replaces all entries with the given plans.
func (s *Scheduler) Sync(plans []*store.Plan) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, e := range s.entries {
		s.c.Remove(e)
		delete(s.entries, id)
	}
	for _, p := range plans {
		s.addLocked(p)
	}
}

func (s *Scheduler) Upsert(p *store.Plan) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if e, ok := s.entries[p.ID]; ok {
		s.c.Remove(e)
		delete(s.entries, p.ID)
	}
	s.addLocked(p)
}

func (s *Scheduler) Remove(planID int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if e, ok := s.entries[planID]; ok {
		s.c.Remove(e)
		delete(s.entries, planID)
	}
}

func (s *Scheduler) addLocked(p *store.Plan) {
	if !p.Enabled {
		return
	}
	sched, err := Validate(p.CronExpr)
	if err != nil {
		slog.Error("skip plan with invalid schedule", "plan", p.Name, "err", err)
		return
	}
	id := p.ID
	s.entries[id] = s.c.Schedule(sched, cron.FuncJob(func() { s.trigger(id) }))
}

func (s *Scheduler) Next(planID int64) *time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.entries[planID]
	if !ok {
		return nil
	}
	n := s.c.Entry(e).Next
	if n.IsZero() { // scheduler not started yet / just added
		n = s.c.Entry(e).Schedule.Next(time.Now())
	}
	n = n.UTC()
	return &n
}
