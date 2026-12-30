package backup

import (
	"testing"
	"time"

	"backuppilot/internal/store"
)

func mk(n int, step time.Duration, now time.Time) []*store.Artifact {
	var out []*store.Artifact
	for i := 0; i < n; i++ {
		out = append(out, &store.Artifact{ID: int64(i + 1), CreatedAt: now.Add(-time.Duration(i) * step)})
	}
	return out
}

func count(m map[int64]bool) int { return len(m) }

func TestKeepLast(t *testing.T) {
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	items := mk(10, 12*time.Hour, now)
	k := SelectKeep(items, store.Retention{KeepLast: 3}, now)
	if count(k) != 3 || !k[1] || !k[2] || !k[3] {
		t.Fatalf("keep_last 3: got %v", k)
	}
}

func TestZeroPolicyKeepsAll(t *testing.T) {
	now := time.Now()
	items := mk(5, time.Hour, now)
	if count(SelectKeep(items, store.Retention{}, now)) != 5 {
		t.Fatal("zero policy must keep everything")
	}
}

func TestNewestAlwaysKept(t *testing.T) {
	now := time.Now()
	items := mk(5, 30*24*time.Hour, now.Add(-400*24*time.Hour)) // all very old
	k := SelectKeep(items, store.Retention{KeepDays: 7}, now)
	if !k[1] || count(k) != 1 {
		t.Fatalf("newest backup must survive even if older than keep_days: %v", k)
	}
}

func TestGFS(t *testing.T) {
	now := time.Date(2026, 12, 30, 23, 0, 0, 0, time.UTC)
	items := mk(24*90, time.Hour, now) // hourly for 90 days
	k := SelectKeep(items, store.Retention{KeepDaily: 7, KeepWeekly: 4, KeepMonthly: 3}, now)
	// 7 dailies, weekly/monthly overlap partially with dailies; must be bounded and >= 7
	if c := count(k); c < 7 || c > 14 {
		t.Fatalf("unexpected GFS keep count %d", c)
	}
}

func TestApproxMaxAge(t *testing.T) {
	if d := ApproxMaxAgeDays(store.Retention{KeepLast: 14}, 12); d != 7 {
		t.Fatalf("14 twice-daily backups ≈ 7 days, got %d", d)
	}
	if d := ApproxMaxAgeDays(store.Retention{KeepMonthly: 6}, 24); d != 180 {
		t.Fatalf("got %d", d)
	}
}
