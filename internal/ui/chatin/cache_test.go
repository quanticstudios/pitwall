package chatin

import (
	"testing"
	"time"

	"github.com/quanticstudios/pitwall/internal/session"
)

func TestCacheLeft(t *testing.T) {
	now := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		exp  time.Time
		want string
	}{
		{time.Time{}, ""},
		{now.Add(2*time.Minute + time.Second), "cache 3m"},
		{now.Add(5 * time.Minute), "cache 5m"},
		{now.Add(20 * time.Second), "cache 1m"},
		{now.Add(59 * time.Minute), "cache 59m"},
		{now, "cache expired"},
		{now.Add(-time.Hour), "cache expired"},
	} {
		if got := CacheLeft(tc.exp, now); got != tc.want {
			t.Errorf("CacheLeft(%v) = %q, want %q", tc.exp.Sub(now), got, tc.want)
		}
	}
}

func TestCacheLine(t *testing.T) {
	ctx := func(n int64) *int64 { return &n }
	opus := "claude-opus-5-5"
	snap := func(n int64, model *string) *session.Snapshot {
		s := &session.Snapshot{Usage: &session.Usage{ContextTokens: ctx(n)}}
		if model != nil {
			s.UsageReports = []session.UsageReport{{Models: []session.ModelUsage{{Model: model}}}}
		}
		return s
	}
	for _, tc := range []struct {
		name string
		s    *session.Snapshot
		hour bool
		want string
	}{
		{"small context", snap(RecapAt-1, &opus), false, ""},
		// 400k at Opus 5.5's $5/M five-minute write price.
		{"five minutes", snap(400_000, &opus), false, "Cache expired: the next message re-reads 400k tokens, about $2.00"},
		// The one-hour write price is $8/M.
		{"one hour", snap(400_000, &opus), true, "Cache expired: the next message re-reads 400k tokens, about $3.20"},
		{"no price", snap(400_000, nil), false, "Cache expired: the next message re-reads 400k tokens"},
		{"no usage", &session.Snapshot{}, false, ""},
	} {
		if got := CacheLine(tc.s, tc.hour); got != tc.want {
			t.Errorf("%s: CacheLine = %q, want %q", tc.name, got, tc.want)
		}
	}
}
