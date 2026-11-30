package main

import (
	"math"
	"math/rand"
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

// assertInsideDays checks the invariants every plan keeps: each entry fits
// in its day as an HH:MM span, and the entries add up to total.
func assertInsideDays(t *testing.T, entries []WorklogEntry, total int) {
	t.Helper()
	sum := 0
	for _, e := range entries {
		start, err := time.Parse("15:04", e.StartTime)
		require.NoError(t, err)
		assert.Positive(t, e.Minutes)
		assert.LessOrEqual(t, start.Hour()*60+start.Minute()+e.Minutes, maxEntryMinutes, "%+v ends after 23:59", e)
		sum += e.Minutes
	}
	assert.Equal(t, total, sum)
}

func TestPlanWorklogsBooksEachSessionOnADayOverTwentyFourHours(t *testing.T) {
	loc := time.UTC
	var intervals []Interval
	for i := 0; i < 3; i++ {
		intervals = append(intervals, Interval{Start: at(t, loc, "2026-11-29 00:00"), End: at(t, loc, "2026-11-29 12:00")})
	}
	entries := PlanWorklogs(intervals, loc, Rounding{})

	assert.Equal(t, []WorklogEntry{
		{Date: "2026-11-29", StartTime: "00:00", Minutes: 720},
		{Date: "2026-11-29", StartTime: "00:00", Minutes: 720},
		{Date: "2026-11-29", StartTime: "00:00", Minutes: 720},
	}, entries)
}

func TestPlanWorklogsKeepsSessionStartTimesOnLongDays(t *testing.T) {
	loc := time.UTC
	entries := PlanWorklogs([]Interval{
		{Start: at(t, loc, "2026-11-29 14:00"), End: at(t, loc, "2026-11-29 23:00")},
		{Start: at(t, loc, "2026-11-29 02:00"), End: at(t, loc, "2026-11-29 12:00")},
		{Start: at(t, loc, "2026-11-29 06:30"), End: at(t, loc, "2026-11-29 16:30")},
	}, loc, Rounding{})

	assert.Equal(t, []WorklogEntry{
		{Date: "2026-11-29", StartTime: "02:00", Minutes: 600},
		{Date: "2026-11-29", StartTime: "06:30", Minutes: 600},
		{Date: "2026-11-29", StartTime: "14:00", Minutes: 540},
	}, entries)
}

func TestPlanWorklogsPutsRoundingOnTheLastSessionOfALongDay(t *testing.T) {
	loc := time.UTC
	entries := PlanWorklogs([]Interval{
		{Start: at(t, loc, "2026-11-29 00:00"), End: at(t, loc, "2026-11-29 13:00")},
		{Start: at(t, loc, "2026-11-29 10:00"), End: at(t, loc, "2026-11-29 21:10")},
	}, loc, Rounding{Enabled: true, IncrementMinutes: 30, Mode: RoundUp})

	// 780 + 670 = 1450 minutes, rounded up to 1470: the 20 extra go on the last session.
	assert.Equal(t, []WorklogEntry{
		{Date: "2026-11-29", StartTime: "00:00", Minutes: 780},
		{Date: "2026-11-29", StartTime: "10:00", Minutes: 690},
	}, entries)
}

func TestPlanWorklogsMixesNormalAndLongDays(t *testing.T) {
	loc := time.UTC
	entries := PlanWorklogs([]Interval{
		{Start: at(t, loc, "2026-11-28 20:00"), End: at(t, loc, "2026-11-29 14:00")},
		{Start: at(t, loc, "2026-11-28 22:00"), End: at(t, loc, "2026-11-29 15:00")},
	}, loc, Rounding{})

	// Day one has 4h + 2h, which fits in one entry moved earlier to end by
	// 23:59; day two has 14h + 15h.
	assert.Equal(t, []WorklogEntry{
		{Date: "2026-11-28", StartTime: "17:59", Minutes: 360},
		{Date: "2026-11-29", StartTime: "00:00", Minutes: 840},
		{Date: "2026-11-29", StartTime: "00:00", Minutes: 900},
	}, entries)
}

func TestPlanWorklogsKeepsWholeDaySessionsInsideTheDay(t *testing.T) {
	loc := time.UTC
	whole := Interval{Start: at(t, loc, "2026-11-29 00:00"), End: at(t, loc, "2026-11-30 00:00")}

	assertInsideDays(t, PlanWorklogs([]Interval{whole}, loc, Rounding{}), 24*60)
	assertInsideDays(t, PlanWorklogs([]Interval{whole, whole}, loc, Rounding{}), 48*60)
	late := Interval{Start: at(t, loc, "2026-11-29 23:00"), End: at(t, loc, "2026-11-29 23:59")}
	assertInsideDays(t, PlanWorklogs([]Interval{whole, late}, loc, Rounding{Enabled: true, IncrementMinutes: 60, Mode: RoundUp}), 25*60)
}

func TestPlanWorklogsIgnoresEmptyAndInvertedIntervals(t *testing.T) {
	loc := time.UTC
	assert.Empty(t, PlanWorklogs(nil, loc, Rounding{Enabled: true, IncrementMinutes: 30, Mode: RoundUp}))
	assert.Empty(t, PlanWorklogs([]Interval{
		{Start: at(t, loc, "2026-11-29 10:00"), End: at(t, loc, "2026-11-29 09:00")},
	}, loc, Rounding{}))
}

// TestPlanWorklogsInvariants checks random plans, including days around DST
// changes: entries fit in their day, add up to the rounded total, and do not
// depend on the order of the intervals.
func TestPlanWorklogsInvariants(t *testing.T) {
	rnd := rand.New(rand.NewSource(1))
	zones := []string{"UTC", "Europe/Zurich", "America/New_York", "Australia/Lord_Howe", "Asia/Kathmandu"}
	for iter := 0; iter < 2000; iter++ {
		loc, err := time.LoadLocation(zones[rnd.Intn(len(zones))])
		require.NoError(t, err)
		base := []time.Time{
			time.Date(2026, 3, 29, 0, 0, 0, 0, loc),
			time.Date(2026, 4, 5, 0, 0, 0, 0, loc),
			time.Date(2026, 10, 25, 0, 0, 0, 0, loc),
			time.Date(2026, 11, 1, 0, 0, 0, 0, loc),
		}[rnd.Intn(4)]
		var intervals []Interval
		for i := 0; i < 1+rnd.Intn(8); i++ {
			start := base.Add(time.Duration(rnd.Int63n(int64(36 * time.Hour))))
			intervals = append(intervals, Interval{Start: start, End: start.Add(time.Duration(rnd.Int63n(int64(30 * time.Hour))))})
		}
		r := Rounding{Enabled: rnd.Intn(2) == 0, IncrementMinutes: []int{15, 30, 60}[rnd.Intn(3)], Mode: []RoundingMode{RoundUp, RoundNearest}[rnd.Intn(2)]}

		raw := 0
		for _, d := range bucketByDay(intervals, loc) {
			raw += int(math.Round(d.seconds / 60))
		}
		entries := PlanWorklogs(intervals, loc, r)
		assertInsideDays(t, entries, r.Apply(raw))
		rnd.Shuffle(len(intervals), func(i, j int) { intervals[i], intervals[j] = intervals[j], intervals[i] })
		require.Equal(t, entries, PlanWorklogs(intervals, loc, r), "%v in %v", intervals, loc)
	}
}
