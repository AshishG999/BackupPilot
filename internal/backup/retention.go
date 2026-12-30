package backup

import (
	"fmt"
	"time"

	"backuppilot/internal/store"
)

// SelectKeep returns the set of artifact IDs to keep. items must be sorted
// newest first. The newest item is ALWAYS kept, whatever the policy, so a
// misconfigured policy can never delete the last good backup. A zero policy
// keeps everything.
func SelectKeep(items []*store.Artifact, r store.Retention, now time.Time) map[int64]bool {
	keep := map[int64]bool{}
	if len(items) == 0 {
		return keep
	}
	if r.IsZero() {
		for _, a := range items {
			keep[a.ID] = true
		}
		return keep
	}
	keep[items[0].ID] = true
	for i, a := range items {
		if i < r.KeepLast {
			keep[a.ID] = true
		}
		if r.KeepDays > 0 && now.Sub(a.CreatedAt) <= time.Duration(r.KeepDays)*24*time.Hour {
			keep[a.ID] = true
		}
	}
	bucket := func(n int, key func(time.Time) string) {
		if n <= 0 {
			return
		}
		seen := map[string]bool{}
		for _, a := range items { // newest first => newest backup of each period
			k := key(a.CreatedAt.UTC())
			if seen[k] {
				continue
			}
			seen[k] = true
			keep[a.ID] = true
			if len(seen) >= n {
				return
			}
		}
	}
	bucket(r.KeepDaily, func(t time.Time) string { return t.Format("2006-01-02") })
	bucket(r.KeepWeekly, func(t time.Time) string { y, w := t.ISOWeek(); return fmt.Sprintf("%d-W%02d", y, w) })
	bucket(r.KeepMonthly, func(t time.Time) string { return t.Format("2006-01") })
	bucket(r.KeepYearly, func(t time.Time) string { return t.Format("2006") })
	return keep
}

// ApproxMaxAgeDays estimates how long a backup can live under a policy,
// given the schedule interval. Used for storage-class early-deletion warnings.
func ApproxMaxAgeDays(r store.Retention, intervalHours float64) int {
	if r.IsZero() {
		return 1 << 30
	}
	d := float64(r.KeepDays)
	if v := float64(r.KeepLast) * intervalHours / 24; v > d {
		d = v
	}
	for _, x := range []float64{float64(r.KeepDaily), float64(r.KeepWeekly) * 7, float64(r.KeepMonthly) * 30, float64(r.KeepYearly) * 365} {
		if x > d {
			d = x
		}
	}
	return int(d)
}
