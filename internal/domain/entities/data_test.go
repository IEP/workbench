package entities

import (
	"testing"
	"time"

	"github.com/guregu/null/v6"
)

func TestRefreshScheduleDue(t *testing.T) {
	now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	ago := func(d time.Duration) null.Time { return null.TimeFrom(now.Add(-d)) }
	tests := []struct {
		name            string
		giveEvery       null.Int
		giveAttemptAt   null.Time
		giveRefreshedAt null.Time
		want            bool
	}{
		{name: "not scheduled", want: false},
		{name: "never refreshed", giveEvery: null.IntFrom(15), want: true},
		{name: "within the interval", giveEvery: null.IntFrom(15), giveAttemptAt: ago(14 * time.Minute), want: false},
		{name: "interval passed", giveEvery: null.IntFrom(15), giveAttemptAt: ago(15 * time.Minute), want: true},
		{
			// A failed attempt counts: no retry every sweep.
			name:      "attempted just now",
			giveEvery: null.IntFrom(15), giveAttemptAt: ago(time.Minute), giveRefreshedAt: ago(24 * time.Hour),
			want: false,
		},
		{
			// Never attempted by the schedule: the last refresh by hand counts.
			name:      "refreshed by hand",
			giveEvery: null.IntFrom(60), giveRefreshedAt: ago(30 * time.Minute),
			want: false,
		},
		{
			name:      "refreshed by hand long ago",
			giveEvery: null.IntFrom(60), giveRefreshedAt: ago(61 * time.Minute),
			want: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := RefreshSchedule{EveryMinutes: tt.giveEvery, AttemptAt: tt.giveAttemptAt}
			if got := s.Due(tt.giveRefreshedAt, now); got != tt.want {
				t.Fatalf("Due = %v, want %v", got, tt.want)
			}
		})
	}
}
