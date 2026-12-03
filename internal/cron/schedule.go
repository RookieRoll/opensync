// Package cron adapts legacy APScheduler fields to robfig/cron.
package cron

import (
	"slices"
	"strings"
	"time"

	robcron "github.com/robfig/cron/v3"
)

type Schedule struct {
	base           robcron.SpecSchedule
	years, weeks   []int
	days, weekdays uint64
	ordinal        []monthDay
	lastDay        bool
	start, end     time.Time
	hasEnd         bool
}

// Compile preserves the legacy field defaults while delegating standard Cron
// parsing and trigger calculation to robfig/cron.
func Compile(values map[string]string, location *time.Location) (*Schedule, error) {
	if len(values) == 0 {
		return nil, ErrMissing
	}
	expressions := make([]string, len(defaults))
	lastSet := len(defaults)
	for index, name := range fieldNames[:len(defaults)] {
		if values[name] != "" {
			lastSet = index
		}
	}
	for index, name := range fieldNames[:len(defaults)] {
		expressions[index] = values[name]
		if expressions[index] == "" {
			expressions[index] = "*"
			if index > lastSet {
				expressions[index] = defaults[index]
			}
		}
		for _, part := range strings.Split(expressions[index], ",") {
			if strings.TrimSpace(part) == "" {
				return nil, fieldError{name, expressions[index]}
			}
		}
	}
	s := &Schedule{hasEnd: values["end_date"] != ""}
	var err error
	s.years, err = parseNumbers("year", expressions[0], 1970, 9999)
	if err != nil {
		return nil, err
	}
	s.weeks, err = parseNumbers("week", expressions[3], 1, 53)
	if err != nil {
		return nil, err
	}
	s.days, s.ordinal, s.lastDay, err = parseDays(expressions[2])
	if err != nil {
		return nil, err
	}

	// APScheduler numbers Monday as zero. Parse weekday names and numbers on
	// that same scale, then apply them when constructing each month's day mask.
	weekdayText := strings.ToLower(expressions[4])
	for index, name := range weekdays {
		weekdayText = strings.ReplaceAll(weekdayText, name, string(rune('0'+index)))
	}
	weekday, err := robcron.NewParser(robcron.Dow).Parse(strings.ReplaceAll(weekdayText, " ", ""))
	if err != nil {
		return nil, fieldError{"day_of_week", expressions[4]}
	}
	s.weekdays = weekday.(*robcron.SpecSchedule).Dow

	parser := robcron.NewParser(robcron.Second | robcron.Minute | robcron.Hour | robcron.Dom | robcron.Month | robcron.Dow)
	parsed, err := parser.Parse(strings.Join([]string{
		strings.ReplaceAll(expressions[7], " ", ""), strings.ReplaceAll(expressions[6], " ", ""), strings.ReplaceAll(expressions[5], " ", ""), "*", strings.ReplaceAll(expressions[1], " ", ""), "*",
	}, " "))
	if err != nil {
		return nil, fieldError{"schedule", err.Error()}
	}
	s.base = *parsed.(*robcron.SpecSchedule)
	s.base.Location = location
	s.start, err = parseDate("start_date", values["start_date"], location)
	if err != nil {
		return nil, err
	}
	s.end, err = parseDate("end_date", values["end_date"], location)
	if err != nil {
		return nil, err
	}
	return s, nil
}

func parseDate(name, raw string, location *time.Location) (time.Time, error) {
	if raw == "" {
		return time.Time{}, nil
	}
	text := strings.Replace(raw, "T", " ", 1)
	for _, layout := range []string{"2006-1-2 15:4:5Z07:00", "2006-1-2 15:4:5", "2006-1-2"} {
		if parsed, err := time.ParseInLocation(layout, text, location); err == nil {
			return parsed, nil
		}
	}
	return time.Time{}, fieldError{name, raw}
}

// Next returns the first matching instant at or after from, or zero if exhausted.
func (s *Schedule) Next(from time.Time) time.Time {
	if s.start.After(from) {
		from = s.start
	}
	from = from.In(s.base.Location)
	for _, year := range s.years {
		if year < from.Year() {
			continue
		}
		if s.hasEnd && year > s.end.In(s.base.Location).Year() {
			break
		}
		for month := time.January; month <= time.December; month++ {
			if year == from.Year() && month < from.Month() || s.base.Month&(1<<uint(month)) == 0 {
				continue
			}
			schedule := s.base
			schedule.Month = 1 << uint(month)
			schedule.Dom = s.monthDays(year, month)
			if schedule.Dom == 0 {
				continue
			}
			boundary := time.Date(year, month, 1, 0, 0, 0, 0, s.base.Location)
			if from.After(boundary) {
				boundary = from
			}
			if s.hasEnd && boundary.After(s.end) {
				return time.Time{}
			}
			next := schedule.Next(boundary.Add(-time.Nanosecond))
			if !next.IsZero() && next.Year() == year && next.Month() == month && (!s.hasEnd || !next.After(s.end)) {
				return next
			}
		}
	}
	return time.Time{}
}

func (s *Schedule) monthDays(year int, month time.Month) uint64 {
	last := time.Date(year, month+1, 0, 0, 0, 0, 0, time.UTC).Day()
	var mask uint64
	for day := 1; day <= last; day++ {
		date := time.Date(year, month, day, 0, 0, 0, 0, time.UTC)
		_, week := date.ISOWeek()
		weekday := (int(date.Weekday()) + 6) % 7
		if !slices.Contains(s.weeks, week) || s.weekdays&(1<<uint(weekday)) == 0 {
			continue
		}
		matches := s.days&(1<<uint(day)) != 0 || s.lastDay && day == last
		for _, ordinal := range s.ordinal {
			if ordinal.weekday == weekday && (ordinal.position == 5 && day+7 > last || ordinal.position == (day-1)/7) {
				matches = true
			}
		}
		if matches {
			mask |= 1 << uint(day)
		}
	}
	return mask
}
