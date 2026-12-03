package scheduler

import (
	"errors"
	"time"

	"opensync/internal/cron"
	"opensync/internal/repository"
)

// ErrIntervalLost and ErrCronLost are the frozen keys raised when a trigger
// cannot be expressed.
var (
	ErrIntervalLost = errors.New("interval_lost")
	ErrCronLost     = cron.ErrMissing
)

// Trigger is a computed next-run time. A zero Next means "never" (paused).
type Trigger struct {
	Kind string
	// Interval is the interval trigger period.
	Interval time.Duration
	cron     *cron.Schedule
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
		now := clock.Now()
		schedule, err := cron.Compile(cron.FromValues(job.JobMap()), now.Location())
		if err != nil {
			return trigger, err
		}
		trigger.Kind = "cron"
		trigger.cron = schedule
		if job.Enable == 1 {
			trigger.Next = schedule.Next(now)
		} else {
			trigger.Paused = true
		}
		return trigger, nil
	}
	// isCron == 2 is manual-only: no trigger at all.
	trigger.Kind = "manual"
	return trigger, nil
}
