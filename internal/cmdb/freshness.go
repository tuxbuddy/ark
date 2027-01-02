package cmdb

import (
	"time"

	"gorm.io/gorm"
)

const (
	freshnessManual = "manual"
	freshnessFresh  = "fresh"
	freshnessStale  = "stale"
)

// Collection recency never changes an asset's lifecycle status or implies readiness.
func collectionCutoff(maxAge time.Duration) time.Time {
	if maxAge <= 0 {
		maxAge = 10 * time.Minute
	}
	return time.Now().UTC().Add(-maxAge).Truncate(time.Millisecond)
}

func (c CI) freshnessAt(cutoff time.Time) string {
	if !c.Discovered {
		return freshnessManual
	}
	if c.LastSeen == nil || c.LastSeen.Round(time.Millisecond).Before(cutoff) {
		return freshnessStale
	}
	return freshnessFresh
}

// Keep the filter on the already scoped query, before both counting and pagination.
func filterFreshness(q *gorm.DB, state string, cutoff time.Time) (*gorm.DB, error) {
	switch state {
	case "":
		return q, nil
	case freshnessManual:
		return q.Where("(ci.discovered = ? OR ci.discovered IS NULL)", false), nil
	case freshnessFresh, freshnessStale:
		q = q.Where("ci.discovered = ?", true)
	default:
		return nil, Bad("未知采集时效")
	}
	seen, bound := "ci.last_seen", "?"
	if q.Dialector.Name() == "sqlite" {
		// Old SQLite rows may carry different time zone offsets.
		seen, bound = "julianday(ci.last_seen)", "julianday(?)"
	}
	if state == freshnessStale {
		return q.Where("("+seen+" IS NULL OR "+seen+" < "+bound+")", cutoff), nil
	}
	return q.Where(seen+" >= "+bound, cutoff), nil
}
