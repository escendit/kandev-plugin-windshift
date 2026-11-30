package main

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func at(t *testing.T, loc *time.Location, value string) time.Time {
	t.Helper()
	parsed, err := time.ParseInLocation("2006-01-02 15:04", value, loc)
	require.NoError(t, err)
	return parsed
}

func TestRoundMinutes(t *testing.T) {
	up := Rounding{Enabled: true, IncrementMinutes: 30, Mode: RoundUp}
	nearest := Rounding{Enabled: true, IncrementMinutes: 30, Mode: RoundNearest}
	off := Rounding{}

	assert.Equal(t, 0, up.Apply(0), "no time stays zero")
	assert.Equal(t, 30, up.Apply(1), "anything below one increment becomes one increment")
	assert.Equal(t, 30, up.Apply(30))
	assert.Equal(t, 60, up.Apply(31))
	assert.Equal(t, 30, nearest.Apply(44))
	assert.Equal(t, 60, nearest.Apply(45))
	assert.Equal(t, 30, nearest.Apply(5), "nearest still books at least one increment")
	assert.Equal(t, 47, off.Apply(47))
}

func TestPlanWorklogsSingleDayRoundsTaskTotalUp(t *testing.T) {
	loc := time.UTC
	entries := PlanWorklogs([]Interval{
		{Start: at(t, loc, "2026-11-29 08:00"), End: at(t, loc, "2026-11-29 08:50")},
	}, loc, Rounding{Enabled: true, IncrementMinutes: 30, Mode: RoundUp})

	assert.Equal(t, []WorklogEntry{{Date: "2026-11-29", StartTime: "08:00", Minutes: 60}}, entries)
}

func TestPlanWorklogsAddsOverlappingIntervals(t *testing.T) {
	loc := time.UTC
	entries := PlanWorklogs([]Interval{
		{Start: at(t, loc, "2026-11-29 08:00"), End: at(t, loc, "2026-11-29 09:00")},
		{Start: at(t, loc, "2026-11-29 08:30"), End: at(t, loc, "2026-11-29 09:30")},
	}, loc, Rounding{})

	assert.Equal(t, []WorklogEntry{{Date: "2026-11-29", StartTime: "08:00", Minutes: 120}}, entries)
}

func TestPlanWorklogsSplitsAtLocalMidnightAndPutsRoundingOnLastDay(t *testing.T) {
	loc, err := time.LoadLocation("Europe/Zurich")
	require.NoError(t, err)
	entries := PlanWorklogs([]Interval{
		{Start: at(t, loc, "2026-11-28 23:20"), End: at(t, loc, "2026-11-29 00:35")},
	}, loc, Rounding{Enabled: true, IncrementMinutes: 30, Mode: RoundUp})

	// 40 + 35 = 75 exact minutes, rounded up to 90: the 15 extra land on the last day.
	// The first entry would end at 24:00, which an HH:MM end cannot express, so it starts a minute earlier.
	assert.Equal(t, []WorklogEntry{
		{Date: "2026-11-28", StartTime: "23:19", Minutes: 40},
		{Date: "2026-11-29", StartTime: "00:00", Minutes: 50},
	}, entries)
}

func TestPlanWorklogsNearestRoundingCanShrinkAcrossDays(t *testing.T) {
	loc := time.UTC
	entries := PlanWorklogs([]Interval{
		{Start: at(t, loc, "2026-11-28 10:00"), End: at(t, loc, "2026-11-28 10:40")},
		{Start: at(t, loc, "2026-11-29 10:00"), End: at(t, loc, "2026-11-29 10:10")},
	}, loc, Rounding{Enabled: true, IncrementMinutes: 30, Mode: RoundNearest})

	// 50 exact minutes rounds to 60: last day grows by 10.
	assert.Equal(t, []WorklogEntry{
		{Date: "2026-11-28", StartTime: "10:00", Minutes: 40},
		{Date: "2026-11-29", StartTime: "10:00", Minutes: 20},
	}, entries)

	shrink := PlanWorklogs([]Interval{
		{Start: at(t, loc, "2026-11-28 10:00"), End: at(t, loc, "2026-11-28 10:35")},
		{Start: at(t, loc, "2026-11-29 10:00"), End: at(t, loc, "2026-11-29 10:05")},
	}, loc, Rounding{Enabled: true, IncrementMinutes: 30, Mode: RoundNearest})
	// 40 exact rounds down to 30: the last day (5) is removed and the first day gives up 5.
	assert.Equal(t, []WorklogEntry{{Date: "2026-11-28", StartTime: "10:00", Minutes: 30}}, shrink)
}

func TestPlanWorklogsKeepsEntriesInsideTheDay(t *testing.T) {
	loc := time.UTC
	entries := PlanWorklogs([]Interval{
		{Start: at(t, loc, "2026-11-29 23:00"), End: at(t, loc, "2026-11-29 23:50")},
		{Start: at(t, loc, "2026-11-29 23:10"), End: at(t, loc, "2026-11-29 23:59")},
	}, loc, Rounding{})

	// 50 + 49 = 99 minutes cannot start at 23:00, so the entry is moved earlier.
	assert.Equal(t, []WorklogEntry{{Date: "2026-11-29", StartTime: "22:20", Minutes: 99}}, entries)
}

func TestPlanWorklogsSplitsMoreThanADayOfParallelWork(t *testing.T) {
	loc := time.UTC
	var intervals []Interval
	for i := 0; i < 3; i++ {
		intervals = append(intervals, Interval{Start: at(t, loc, "2026-11-29 00:00"), End: at(t, loc, "2026-11-29 12:00")})
	}
	entries := PlanWorklogs(intervals, loc, Rounding{})

	total := 0
	for _, e := range entries {
		assert.Equal(t, "2026-11-29", e.Date)
		assert.LessOrEqual(t, e.Minutes, maxEntryMinutes)
		total += e.Minutes
	}
	assert.Equal(t, 36*60, total)
}

func TestPlanWorklogsIgnoresEmptyAndInvertedIntervals(t *testing.T) {
	loc := time.UTC
	assert.Empty(t, PlanWorklogs(nil, loc, Rounding{Enabled: true, IncrementMinutes: 30, Mode: RoundUp}))
	assert.Empty(t, PlanWorklogs([]Interval{
		{Start: at(t, loc, "2026-11-29 10:00"), End: at(t, loc, "2026-11-29 09:00")},
	}, loc, Rounding{}))
}
