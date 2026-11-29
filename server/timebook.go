package main

import (
	"fmt"
	"math"
	"sort"
	"time"
)

// RoundingMode selects how a task's booked total is rounded.
type RoundingMode string

const (
	RoundUp      RoundingMode = "up"
	RoundNearest RoundingMode = "nearest"
)

// maxEntryMinutes keeps a worklog inside one calendar day: Windshift's
// end_time is an HH:MM clock, so the latest representable end is 23:59.
const maxEntryMinutes = 23*60 + 59

// Rounding applies to the total time booked for one task.
type Rounding struct {
	Enabled          bool
	IncrementMinutes int
	Mode             RoundingMode
}

// Apply rounds a task total. Any positive total books at least one increment.
func (r Rounding) Apply(minutes int) int {
	if minutes <= 0 {
		return 0
	}
	if !r.Enabled || r.IncrementMinutes <= 0 {
		return minutes
	}
	inc := float64(r.IncrementMinutes)
	units := float64(minutes) / inc
	var rounded float64
	if r.Mode == RoundNearest {
		rounded = math.Floor(units + 0.5)
	} else {
		rounded = math.Ceil(units)
	}
	if rounded < 1 {
		rounded = 1
	}
	return int(rounded) * r.IncrementMinutes
}

// Interval is one span of agent work.
type Interval struct{ Start, End time.Time }

// WorklogEntry is one Windshift worklog: a local date, a local HH:MM start,
// and a duration that never crosses midnight.
type WorklogEntry struct {
	Date      string
	StartTime string
	Minutes   int
}

type dayBucket struct {
	date          string
	seconds       float64
	earliestStart int // minute of day
}

// PlanWorklogs converts agent work intervals into per-day worklog entries.
// Overlapping intervals are added up, intervals are split at local midnight,
// rounding applies to the task total, and the rounding difference is applied
// to the last day so the entries sum to the rounded total.
func PlanWorklogs(intervals []Interval, loc *time.Location, r Rounding) []WorklogEntry {
	days := bucketByDay(intervals, loc)
	if len(days) == 0 {
		return nil
	}
	minutes := make([]int, len(days))
	total := 0
	for i, d := range days {
		minutes[i] = int(math.Round(d.seconds / 60))
		total += minutes[i]
	}
	distributeDelta(minutes, r.Apply(total)-total)

	var entries []WorklogEntry
	for i, d := range days {
		entries = append(entries, dayEntries(d, minutes[i])...)
	}
	return entries
}

func bucketByDay(intervals []Interval, loc *time.Location) []*dayBucket {
	byDate := map[string]*dayBucket{}
	for _, iv := range intervals {
		start, end := iv.Start.In(loc), iv.End.In(loc)
		for start.Before(end) {
			y, m, d := start.Date()
			nextMidnight := time.Date(y, m, d+1, 0, 0, 0, 0, loc)
			pieceEnd := end
			if nextMidnight.Before(pieceEnd) {
				pieceEnd = nextMidnight
			}
			date := start.Format("2006-01-02")
			minuteOfDay := start.Hour()*60 + start.Minute()
			bucket, ok := byDate[date]
			if !ok {
				bucket = &dayBucket{date: date, earliestStart: minuteOfDay}
				byDate[date] = bucket
			}
			bucket.seconds += pieceEnd.Sub(start).Seconds()
			if minuteOfDay < bucket.earliestStart {
				bucket.earliestStart = minuteOfDay
			}
			start = pieceEnd
		}
	}
	days := make([]*dayBucket, 0, len(byDate))
	for _, b := range byDate {
		days = append(days, b)
	}
	sort.Slice(days, func(i, j int) bool { return days[i].date < days[j].date })
	return days
}

// distributeDelta adds delta to the last day. A negative delta larger than
// the last day carries backwards so no day goes below zero.
func distributeDelta(minutes []int, delta int) {
	for i := len(minutes) - 1; i >= 0 && delta != 0; i-- {
		next := minutes[i] + delta
		if next >= 0 {
			minutes[i] = next
			return
		}
		delta = next
		minutes[i] = 0
	}
}

func dayEntries(d *dayBucket, minutes int) []WorklogEntry {
	var entries []WorklogEntry
	for minutes > 0 {
		chunk := minutes
		if chunk > maxEntryMinutes {
			chunk = maxEntryMinutes
		}
		start := d.earliestStart
		if start > maxEntryMinutes-chunk {
			start = maxEntryMinutes - chunk
		}
		entries = append(entries, WorklogEntry{
			Date:      d.date,
			StartTime: fmt.Sprintf("%02d:%02d", start/60, start%60),
			Minutes:   chunk,
		})
		minutes -= chunk
	}
	return entries
}
