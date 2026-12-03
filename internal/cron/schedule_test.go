package cron

import (
	"testing"
	"time"
	_ "time/tzdata"
)

// The nonzero expected instants were generated with the legacy APScheduler 3.11.0.
func TestCronTriggerReference(t *testing.T) {
	now := instant(t, "2025-01-06T10:07:11Z")
	tests := []struct {
		name   string
		fields map[string]string
		want   string
	}{
		{"wildcard step", map[string]string{"minute": "*/15"}, "2025-01-06T10:15:00Z"},
		{"lists and multiple forms of step", map[string]string{"hour": "9-17/2", "minute": "1,8,20-50/10", "second": "5/20"}, "2025-01-06T11:01:05Z"},
		{"month and weekday names", map[string]string{"month": "FEB-APR,Oct", "day_of_week": "MON-FRI", "hour": "9", "minute": "15"}, "2025-02-03T09:15:00Z"},
		{"omitted lesser fields", map[string]string{"month": "mar"}, "2025-03-01T00:00:00Z"},
		{"leap day", map[string]string{"month": "feb", "day": "29"}, "2028-02-29T00:00:00Z"},
		{"calendar year and ISO week", map[string]string{"year": "2025", "week": "1", "day_of_week": "0"}, "2025-12-29T00:00:00Z"},
		{"ISO week and weekday", map[string]string{"week": "3", "day_of_week": "wed"}, "2025-01-15T00:00:00Z"},
		{"calendar constraints intersect", map[string]string{"month": "jan", "day": "8,9,10", "day_of_week": "fri", "hour": "9"}, "2025-01-10T09:00:00Z"},
		{"ordinal weekday", map[string]string{"day": "3rd fri"}, "2025-01-17T00:00:00Z"},
		{"last weekday", map[string]string{"day": "last mon"}, "2025-01-27T00:00:00Z"},
		{"last day", map[string]string{"day": "last", "month": "feb"}, "2025-02-28T00:00:00Z"},
		{"absent fifth weekday", map[string]string{"day": "5th mon"}, "2025-03-31T00:00:00Z"},
		{"fractional start date", map[string]string{"minute": "*/15", "start_date": "2025-1-6 10:30:0.1"}, "2025-01-06T10:45:00Z"},
		{"inclusive end with offset", map[string]string{"minute": "30", "end_date": "2025-01-06T11:30:00+01:00"}, "2025-01-06T10:30:00Z"},
		{"expired", map[string]string{"year": "2024"}, ""},
		{"ancient end", map[string]string{"end_date": "0001-01-01"}, ""},
		{"only boundary", map[string]string{"start_date": "2025-01-06 10:07:11.25"}, "2025-01-06T10:07:12Z"},
		{"impossible calendar", map[string]string{"year": "2025-2027", "month": "feb", "day": "30"}, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			schedule, err := Compile(tc.fields, time.UTC)
			if err != nil {
				t.Fatal(err)
			}
			want := time.Time{}
			if tc.want != "" {
				want = instant(t, tc.want)
			}
			if got := schedule.Next(now); !got.Equal(want) {
				t.Fatalf("next = %v, want %v", got, want)
			}
		})
	}
}

func TestRejectInvalidCron(t *testing.T) {
	for _, fields := range []map[string]string{
		{"minute": "*/0"}, {"hour": "24"}, {"hour": "13-9"}, {"minute": "1,2,"},
		{"month": "13"}, {"second": "5-9/0"}, {"day": "6th mon"}, {"day_of_week": "7"},
		{"month": "january"}, {"start_date": "2025-02-29"}, {"end_date": "2025-01-01 25:00:00"},
	} {
		_, err := Compile(fields, time.UTC)
		if _, ok := err.(fieldError); !ok {
			t.Errorf("Compile(%v) = %v, want field error", fields, err)
		}
	}
}

func TestLocalClockChanges(t *testing.T) {
	location, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	spring, err := Compile(map[string]string{"hour": "2", "minute": "30"}, location)
	if err != nil {
		t.Fatal(err)
	}
	if got := spring.Next(instant(t, "2025-03-09T00:00:00-05:00")); !got.Equal(instant(t, "2025-03-10T02:30:00-04:00")) {
		t.Errorf("nonexistent wall time: next = %v", got)
	}
	fall, err := Compile(map[string]string{"hour": "1", "minute": "30"}, location)
	if err != nil {
		t.Fatal(err)
	}
	first := instant(t, "2025-11-02T01:30:00-04:00")
	second := instant(t, "2025-11-02T01:30:00-05:00")
	if got := fall.Next(first); !got.Equal(first) {
		t.Errorf("first fold = %v", got)
	}
	if got := fall.Next(first.Add(time.Nanosecond)); !got.Equal(second) {
		t.Errorf("second fold = %v", got)
	}
	if got := fall.Next(second.Add(time.Nanosecond)); !got.Equal(instant(t, "2025-11-03T01:30:00-05:00")) {
		t.Errorf("after fold = %v", got)
	}
}

func TestFutureTimeZoneRule(t *testing.T) {
	location, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	schedule, err := Compile(map[string]string{"month": "jul", "day": "1", "hour": "12"}, location)
	if err != nil {
		t.Fatal(err)
	}
	from := instant(t, "2040-12-31T12:00:00Z")
	want := instant(t, "2041-07-01T12:00:00-04:00")
	if got := schedule.Next(from); !got.Equal(want) {
		t.Fatalf("next = %v, want %v", got, want)
	}
}

func instant(t *testing.T, value string) time.Time {
	t.Helper()
	moment, err := time.Parse(time.RFC3339, value)
	if err != nil {
		t.Fatal(err)
	}
	return moment
}
