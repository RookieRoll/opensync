package scheduler

import (
	"errors"
	"strconv"
	"strings"
	"time"

	"opensync/internal/repository"
)

// CronFields are the columns a cron job may set (jobClient.doByTime).
var CronFields = []string{"year", "month", "day", "week", "day_of_week", "hour", "minute", "second",
	"start_date", "end_date"}

// ErrIntervalLost and ErrCronLost are the frozen keys raised when a trigger
// cannot be expressed.
var (
	ErrIntervalLost = errors.New("interval_lost")
	ErrCronLost     = errors.New("cron_lost")
)

// Trigger is a computed next-run time. A zero Next means "never" (paused).
type Trigger struct {
	Kind string
	// Interval is the interval trigger period.
	Interval time.Duration
	// Cron is the raw cron field set.
	Cron map[string]string
	// Next is the next scheduled instant (zero when paused).
	Next time.Time
	// Paused reports whether the trigger was registered without a next run.
	Paused bool
}

// IntervalFromJob reads the interval in minutes. The frozen implementation
// accepts a non-empty string and hands it to APScheduler, which multiplies plain
// numbers by one minute; anything else is rejected here.
func IntervalFromJob(job *repository.Job) (time.Duration, error) {
	if job.Interval == nil {
		return 0, ErrIntervalLost
	}
	minutes := *job.Interval
	if minutes <= 0 {
		return 0, ErrIntervalLost
	}
	return time.Duration(minutes) * time.Minute, nil
}

// CronFromJob collects the non-empty cron fields.
func CronFromJob(job *repository.Job) map[string]string {
	fields := map[string]*string{
		"year": job.Year, "month": job.Month, "day": job.Day, "week": job.Week,
		"day_of_week": job.DayOfWeek, "hour": job.Hour, "minute": job.Minute,
		"second": job.Second, "start_date": job.StartDate, "end_date": job.EndDate,
	}
	cron := map[string]string{}
	for key, value := range fields {
		if value != nil && strings.TrimSpace(*value) != "" {
			cron[key] = strings.TrimSpace(*value)
		}
	}
	return cron
}

// Plan computes the trigger of a job the way jobClient.doByTime registers it.
// A disabled job is registered paused (`next_run_time=None`), which is what keeps
// a pause made before the first fire from being overridden by the schedule.
func Plan(job *repository.Job, clock Clock) (Trigger, error) {
	trigger := Trigger{}
	switch job.IsCron {
	case 0:
		interval, err := IntervalFromJob(job)
		if err != nil {
			return trigger, err
		}
		trigger.Kind = "interval"
		trigger.Interval = interval
		if job.Enable == 1 {
			trigger.Next = clock.Now().Add(interval)
		} else {
			trigger.Paused = true
		}
		return trigger, nil
	case 1:
		cron := CronFromJob(job)
		if len(cron) == 0 {
			return trigger, ErrCronLost
		}
		trigger.Kind = "cron"
		trigger.Cron = cron
		next, ok := nextCronTime(cron, clock.Now())
		if !ok {
			// A cron expression this build cannot evaluate yet must not look scheduled.
			return trigger, ErrCronLost
		}
		if job.Enable == 1 {
			trigger.Next = next
		} else {
			trigger.Paused = true
		}
		return trigger, nil
	}
	// isCron == 2 is manual-only: no trigger at all.
	trigger.Kind = "manual"
	return trigger, nil
}

// nextCronTime evaluates the supported cron subset: an explicit second, minute
// and hour (the frozen UI writes them), optionally restricted to a date range.
// Anything the frozen APScheduler expression would accept must keep working, so
// an unsupported field set is reported instead of approximated.
func nextCronTime(cron map[string]string, from time.Time) (time.Time, bool) {
	for _, field := range []string{"year", "month", "day", "week", "day_of_week"} {
		if strings.TrimSpace(cron[field]) != "" {
			return time.Time{}, false
		}
	}
	second, okSeconds := cronInt(cron, "second")
	minute, okMinutes := cronInt(cron, "minute")
	hour, okHours := cronInt(cron, "hour")
	if !okSeconds || !okMinutes || !okHours || second < 0 || second > 59 || minute < 0 || minute > 59 || hour < 0 || hour > 23 {
		return time.Time{}, false
	}
	candidate := time.Date(from.Year(), from.Month(), from.Day(), hour, minute, second, 0, from.Location())
	if !candidate.After(from) {
		candidate = candidate.Add(24 * time.Hour)
	}
	if start, ok := cronTime(cron, "start_date", from.Location()); ok && candidate.Before(start) {
		candidate = start
	}
	if end, ok := cronTime(cron, "end_date", from.Location()); ok && candidate.After(end) {
		return time.Time{}, false
	}
	return candidate, true
}

func cronInt(cron map[string]string, key string) (int, bool) {
	raw, ok := cron[key]
	if !ok {
		return 0, false
	}
	parsed, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil {
		return 0, false
	}
	return parsed, true
}

// cronTime reads an APScheduler date field ("YYYY-MM-DD HH:MM:SS").
func cronTime(cron map[string]string, key string, location *time.Location) (time.Time, bool) {
	raw, ok := cron[key]
	if !ok {
		return time.Time{}, false
	}
	for _, layout := range []string{"2006-01-02 15:04:05", "2006-01-02"} {
		if parsed, err := time.ParseInLocation(layout, strings.TrimSpace(raw), location); err == nil {
			return parsed, true
		}
	}
	return time.Time{}, false
}
