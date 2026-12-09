package sist2

import (
	"testing"
	"time"
)

func TestScheduleNextRunWeeklyDailyAndCron(t *testing.T) {
	// Wednesday 2026-12-09 10:00 local
	base := time.Date(2026, 12, 9, 10, 0, 0, 0, time.Local)

	// Weekly Sunday 03:30 -> 2026-12-13 03:30
	weekly := ScheduleConfig{Enabled: true, Mode: "weekly", Weekday: 0, Time: "03:30"}
	next, err := weekly.NextRun(base)
	if err != nil {
		t.Fatal(err)
	}
	if next.Weekday() != time.Sunday || next.Hour() != 3 || next.Minute() != 30 || next.Day() != 13 {
		t.Fatalf("unexpected weekly next run: %v", next)
	}

	// Daily 03:30 -> next day 2026-12-10 03:30
	daily := ScheduleConfig{Enabled: true, Mode: "daily", Time: "03:30"}
	next, err = daily.NextRun(base)
	if err != nil {
		t.Fatal(err)
	}
	if next.Day() != 10 || next.Hour() != 3 || next.Minute() != 30 {
		t.Fatalf("unexpected daily next run: %v", next)
	}

	// Cron: every 15 minutes -> 10:15
	cronCfg := ScheduleConfig{Enabled: true, Mode: "cron", Cron: "*/15 * * * *"}
	next, err = cronCfg.NextRun(base)
	if err != nil {
		t.Fatal(err)
	}
	if next.Hour() != 10 || next.Minute() != 15 {
		t.Fatalf("unexpected cron next run: %v", next)
	}

	// Cron: Sunday via 7 -> 2026-12-13 04:00
	cronSun := ScheduleConfig{Enabled: true, Mode: "cron", Cron: "0 4 * * 7"}
	next, err = cronSun.NextRun(base)
	if err != nil || next.Weekday() != time.Sunday || next.Hour() != 4 {
		t.Fatalf("cron dow=7 failed: next=%v err=%v", next, err)
	}

	// Invalid cron must fail validation
	if err := (ScheduleConfig{Mode: "cron", Cron: "bad expr"}).Validate(); err == nil {
		t.Fatal("expected invalid cron error")
	}
}
