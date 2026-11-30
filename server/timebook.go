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
	pieces        []piece
}

// piece is the part of one interval that falls on one day.
type piece struct {
	start   int // minute of day
	seconds float64
}

// PlanWorklogs converts agent work intervals into per-day worklog entries.
// Overlapping intervals are added up, intervals are split at local midnight,
// rounding applies to the task total, and the rounding difference is applied
// to the last day so the entries sum to the rounded total. A day normally
// gets one entry; a day with more parallel time than fits in 23:59 gets one
// entry per session instead.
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
		switch {
		case minutes[i] <= 0:
		case minutes[i] <= maxEntryMinutes:
			entries = append(entries, dayEntry(d.date, d.earliestStart, minutes[i]))
		default:
			entries = append(entries, sessionEntries(d, minutes[i])...)
		}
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
			seconds := pieceEnd.Sub(start).Seconds()
			bucket.seconds += seconds
			bucket.pieces = append(bucket.pieces, piece{start: minuteOfDay, seconds: seconds})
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
	for _, d := range days {
		sort.SliceStable(d.pieces, func(i, j int) bool {
			a, b := d.pieces[i], d.pieces[j]
			if a.start != b.start {
				return a.start < b.start
			}
			return a.seconds < b.seconds
		})
	}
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

// sessionEntries books a day with more time than one worklog can hold: each
// session piece gets its own worklog at its own start time. The rounding
// difference goes on the last piece; time a piece cannot hold inside the
// day moves to earlier pieces, then to extra entries.
func sessionEntries(d *dayBucket, minutes int) []WorklogEntry {
	pieceMinutes := make([]int, len(d.pieces))
	sum := 0
	for i, p := range d.pieces {
		pieceMinutes[i] = int(math.Round(p.seconds / 60))
		sum += pieceMinutes[i]
	}
	distributeDelta(pieceMinutes, minutes-sum)

	overflow := 0
	for i := range pieceMinutes {
		if pieceMinutes[i] > maxEntryMinutes {
			overflow += pieceMinutes[i] - maxEntryMinutes
			pieceMinutes[i] = maxEntryMinutes
		}
	}
	for i := len(pieceMinutes) - 1; i >= 0 && overflow > 0; i-- {
		add := min(overflow, maxEntryMinutes-pieceMinutes[i])
		pieceMinutes[i] += add
		overflow -= add
	}

	var entries []WorklogEntry
	for i, p := range d.pieces {
		if pieceMinutes[i] > 0 {
			entries = append(entries, dayEntry(d.date, p.start, pieceMinutes[i]))
		}
	}
	for overflow > 0 {
		chunk := min(overflow, maxEntryMinutes)
		entries = append(entries, dayEntry(d.date, 0, chunk))
		overflow -= chunk
	}
	return entries
}

// dayEntry is one worklog starting at start, moved earlier if needed so it
// ends by 23:59.
func dayEntry(date string, start, minutes int) WorklogEntry {
	start = min(start, maxEntryMinutes-minutes)
	return WorklogEntry{Date: date, StartTime: fmt.Sprintf("%02d:%02d", start/60, start%60), Minutes: minutes}
}
