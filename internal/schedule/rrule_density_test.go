package schedule

import (
	"errors"
	"testing"
	"time"
)

func TestBuildRecurrenceRejectsSubHourlyRules(t *testing.T) {
	start := time.Date(2026, 12, 7, 18, 30, 0, 0, time.UTC)
	for _, rule := range []string{
		"FREQ=SECONDLY",
		"FREQ=MINUTELY",
		"FREQ=MINUTELY;INTERVAL=30",
		"FREQ=HOURLY;BYMINUTE=0,30",
		"FREQ=DAILY;BYHOUR=9;BYMINUTE=0;BYSECOND=0,1,2,3,4,5,6,7,8,9,10,11,12,13,14,15,16,17,18,19,20,21,22,23,24",
		"FREQ=YEARLY;BYMONTH=12;BYHOUR=0,1,2,3,4,5,6,7,8,9,10,11,12,13,14,15,16,17,18,19,20,21,22,23;BYMINUTE=0,1",
	} {
		if _, err := BuildRecurrence(rule, start, time.UTC, nil, nil); !errors.Is(err, ErrInvalidRule) || !errors.Is(err, ErrRuleTooDense) {
			t.Errorf("%s: err = %v, want ErrInvalidRule and ErrRuleTooDense", rule, err)
		}
	}
	for _, rule := range []string{
		"FREQ=HOURLY",
		"FREQ=MINUTELY;INTERVAL=60",
		"FREQ=DAILY;BYHOUR=9,17;BYMINUTE=0,30",
		"FREQ=WEEKLY;BYDAY=MO;BYHOUR=9;BYMINUTE=0",
		"FREQ=MONTHLY;BYMONTHDAY=1;BYHOUR=10",
	} {
		if _, err := BuildRecurrence(rule, start, time.UTC, nil, nil); err != nil {
			t.Errorf("%s: %v", rule, err)
		}
	}
}

func TestBuildRecurrenceOtherErrorsAreNotTooDense(t *testing.T) {
	start := time.Date(2026, 12, 7, 18, 30, 0, 0, time.UTC)
	_, err := BuildRecurrence("FREQ=NEVER", start, time.UTC, nil, nil)
	if !errors.Is(err, ErrInvalidRule) || errors.Is(err, ErrRuleTooDense) {
		t.Fatalf("err = %v, want ErrInvalidRule only", err)
	}
}
