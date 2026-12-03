package cron

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	robcron "github.com/robfig/cron/v3"
)

var fieldNames = []string{"year", "month", "day", "week", "day_of_week", "hour", "minute", "second", "start_date", "end_date"}
var defaults = []string{"*", "1", "1", "*", "*", "0", "0", "0"}
var weekdays = []string{"mon", "tue", "wed", "thu", "fri", "sat", "sun"}
var ErrMissing = missingError{}

type missingError struct{}

func (missingError) Error() string     { return "cron_lost" }
func (missingError) LocaleKey() string { return "cron_lost" }

type fieldError struct {
	field, expression string
}

func (e fieldError) Error() string {
	return fmt.Sprintf("invalid cron field %s: %q", e.field, e.expression)
}
func (fieldError) LocaleKey() string { return "cron_invalid" }

type monthDay struct {
	position, weekday int
}

// parseNumbers handles year and ISO week, which standard Cron does not expose.
func parseNumbers(name, raw string, minimum, maximum int) ([]int, error) {
	var result []int
	for _, expression := range strings.Split(raw, ",") {
		span, increment, stepped := strings.Cut(strings.TrimSpace(expression), "/")
		first, last, step := minimum, maximum, 1
		var err error
		if span != "*" {
			start, end, ranged := strings.Cut(span, "-")
			first, err = strconv.Atoi(start)
			if err != nil {
				return nil, fieldError{name, raw}
			}
			switch {
			case ranged:
				last, err = strconv.Atoi(end)
			case !stepped:
				last = first
			}
		}
		if stepped {
			step, err = strconv.Atoi(increment)
		}
		if err != nil || first < minimum || last > maximum || last < first || step <= 0 || step > maximum-minimum {
			return nil, fieldError{name, raw}
		}
		for value := first; value <= last; value += step {
			result = append(result, value)
		}
	}
	slices.Sort(result)
	return slices.Compact(result), nil
}

// parseDays separates APScheduler's ordinal weekdays from numeric month days.
func parseDays(raw string) (uint64, []monthDay, bool, error) {
	var numeric []string
	var ordinal []monthDay
	lastDay := false
	for _, expression := range strings.Split(strings.ToLower(raw), ",") {
		expression = strings.TrimSpace(expression)
		words := strings.Fields(expression)
		switch {
		case expression == "last":
			lastDay = true
		case len(words) == 2:
			position := slices.Index([]string{"1st", "2nd", "3rd", "4th", "5th", "last"}, words[0])
			weekday := slices.Index(weekdays, words[1])
			if position < 0 || weekday < 0 {
				return 0, nil, false, fieldError{"day", raw}
			}
			ordinal = append(ordinal, monthDay{position, weekday})
		default:
			numeric = append(numeric, expression)
		}
	}
	if len(numeric) == 0 {
		return 0, ordinal, lastDay, nil
	}
	parsed, err := robcron.NewParser(robcron.Dom).Parse(strings.Join(numeric, ","))
	if err != nil {
		return 0, nil, false, fieldError{"day", raw}
	}
	return parsed.(*robcron.SpecSchedule).Dom, ordinal, lastDay, nil
}

// FromValues extracts the persisted Cron fields from a normalized job map.
func FromValues(values map[string]any) map[string]string {
	result := make(map[string]string)
	for _, name := range fieldNames {
		if value := values[name]; value != nil {
			if text := strings.TrimSpace(fmt.Sprint(value)); text != "" {
				result[name] = text
			}
		}
	}
	return result
}
