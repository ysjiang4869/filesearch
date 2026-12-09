package sist2

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// ScheduleConfig configures built-in periodic incremental indexing for sist2.
type ScheduleConfig struct {
	Enabled bool   `json:"enabled"`
	Mode    string `json:"mode"`    // "weekly" | "daily" | "cron"
	Weekday int    `json:"weekday"` // 0=Sunday .. 6=Saturday (for mode="weekly")
	Time    string `json:"time"`    // "HH:MM" (for mode="weekly" / "daily")
	Cron    string `json:"cron"`    // 5-field cron: "min hour dom month dow" (for mode="cron")
}

// DefaultSchedule returns a safe off-peak weekly schedule (disabled by default).
func DefaultSchedule() ScheduleConfig {
	return ScheduleConfig{
		Enabled: false,
		Mode:    "weekly",
		Weekday: 0, // Sunday
		Time:    "03:30",
		Cron:    "30 3 * * 0",
	}
}

// EffectiveCron converts ScheduleConfig into a canonical 5-field cron expression.
func (s ScheduleConfig) EffectiveCron() (string, error) {
	mode := strings.TrimSpace(strings.ToLower(s.Mode))
	if mode == "" {
		mode = "weekly"
	}
	switch mode {
	case "daily", "weekly":
		h, m, err := parseHHMM(s.Time)
		if err != nil {
			return "", err
		}
		if mode == "daily" {
			return fmt.Sprintf("%d %d * * *", m, h), nil
		}
		if s.Weekday < 0 || s.Weekday > 6 {
			return "", fmt.Errorf("无效星期值 %d（应为 0-6）", s.Weekday)
		}
		return fmt.Sprintf("%d %d * * %d", m, h, s.Weekday), nil
	case "cron":
		expr := strings.TrimSpace(s.Cron)
		if expr == "" {
			return "", fmt.Errorf("Cron 表达式不能为空")
		}
		if _, err := parseCron(expr); err != nil {
			return "", err
		}
		return expr, nil
	default:
		return "", fmt.Errorf("不支持的定时模式: %s", s.Mode)
	}
}

// Validate checks ScheduleConfig syntax regardless of whether Enabled is true.
func (s ScheduleConfig) Validate() error {
	expr, err := s.EffectiveCron()
	if err != nil {
		return err
	}
	_, err = parseCron(expr)
	return err
}

// NextRun computes the next local trigger time strictly after `after`.
func (s ScheduleConfig) NextRun(after time.Time) (time.Time, error) {
	exprStr, err := s.EffectiveCron()
	if err != nil {
		return time.Time{}, err
	}
	c, err := parseCron(exprStr)
	if err != nil {
		return time.Time{}, err
	}
	return c.next(after)
}

func parseHHMM(raw string) (int, int, error) {
	parts := strings.Split(strings.TrimSpace(raw), ":")
	if len(parts) != 2 {
		return 0, 0, fmt.Errorf("时间格式应为 HH:MM（如 03:30）")
	}
	h, err1 := strconv.Atoi(strings.TrimSpace(parts[0]))
	m, err2 := strconv.Atoi(strings.TrimSpace(parts[1]))
	if err1 != nil || err2 != nil || h < 0 || h > 23 || m < 0 || m > 59 {
		return 0, 0, fmt.Errorf("无效时间 %q（小时 0-23，分钟 0-59）", raw)
	}
	return h, m, nil
}

type cronExpr struct {
	minutes  [60]bool
	hours    [24]bool
	doms     [32]bool // 1..31
	months   [13]bool // 1..12
	dows     [7]bool  // 0..6 (0=Sun)
	domWild  bool
	dowWild  bool
}

func parseCron(expr string) (*cronExpr, error) {
	fields := strings.Fields(expr)
	if len(fields) != 5 {
		return nil, fmt.Errorf("Cron 表达式必须为 5 段（分 时 日 月 周），当前 %d 段", len(fields))
	}
	c := &cronExpr{
		domWild: fields[2] == "*",
		dowWild: fields[4] == "*",
	}
	if err := fillCronField(fields[0], 0, 59, c.minutes[:], false); err != nil {
		return nil, fmt.Errorf("分钟字段无效: %w", err)
	}
	if err := fillCronField(fields[1], 0, 23, c.hours[:], false); err != nil {
		return nil, fmt.Errorf("小时字段无效: %w", err)
	}
	if err := fillCronField(fields[2], 1, 31, c.doms[:], false); err != nil {
		return nil, fmt.Errorf("日期字段无效: %w", err)
	}
	if err := fillCronField(fields[3], 1, 12, c.months[:], false); err != nil {
		return nil, fmt.Errorf("月份字段无效: %w", err)
	}
	if err := fillCronField(fields[4], 0, 7, c.dows[:], true); err != nil {
		return nil, fmt.Errorf("星期字段无效: %w", err)
	}
	return c, nil
}

func fillCronField(spec string, minV, maxV int, dst []bool, mapSevenToZero bool) error {
	for _, part := range strings.Split(spec, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			return fmt.Errorf("空子项")
		}
		step := 1
		rangePart := part
		if idx := strings.IndexByte(part, '/'); idx >= 0 {
			rangePart = part[:idx]
			s, err := strconv.Atoi(part[idx+1:])
			if err != nil || s <= 0 {
				return fmt.Errorf("无效步长 %q", part)
			}
			step = s
		}
		var start, end int
		if rangePart == "*" {
			start, end = minV, maxV
			if mapSevenToZero && end == 7 {
				end = 6
			}
		} else if dash := strings.IndexByte(rangePart, '-'); dash >= 0 {
			a, err1 := strconv.Atoi(rangePart[:dash])
			b, err2 := strconv.Atoi(rangePart[dash+1:])
			if err1 != nil || err2 != nil || a < minV || b > maxV || a > b {
				return fmt.Errorf("无效范围 %q", part)
			}
			start, end = a, b
		} else {
			v, err := strconv.Atoi(rangePart)
			if err != nil || v < minV || v > maxV {
				return fmt.Errorf("无效数值 %q", part)
			}
			start, end = v, v
		}
		for v := start; v <= end; v += step {
			idx := v
			if mapSevenToZero && idx == 7 {
				idx = 0
			}
			if idx >= 0 && idx < len(dst) {
				dst[idx] = true
			}
		}
	}
	return nil
}

func (c *cronExpr) matchesDay(t time.Time) bool {
	domMatch := c.doms[t.Day()]
	dowMatch := c.dows[int(t.Weekday())]
	if c.domWild && c.dowWild {
		return true
	}
	if c.domWild {
		return dowMatch
	}
	if c.dowWild {
		return domMatch
	}
	// Standard cron OR semantics when both DOM and DOW are restricted.
	return domMatch || dowMatch
}

func (c *cronExpr) next(after time.Time) (time.Time, error) {
	t := after.In(time.Local).Truncate(time.Minute).Add(time.Minute)
	limit := t.AddDate(4, 0, 0)
	for t.Before(limit) {
		if !c.months[int(t.Month())] {
			t = time.Date(t.Year(), t.Month()+1, 1, 0, 0, 0, 0, t.Location())
			continue
		}
		if !c.matchesDay(t) {
			t = time.Date(t.Year(), t.Month(), t.Day()+1, 0, 0, 0, 0, t.Location())
			continue
		}
		if !c.hours[t.Hour()] {
			t = time.Date(t.Year(), t.Month(), t.Day(), t.Hour()+1, 0, 0, 0, t.Location())
			continue
		}
		if !c.minutes[t.Minute()] {
			t = t.Add(time.Minute)
			continue
		}
		return t, nil
	}
	return time.Time{}, fmt.Errorf("未找到有效触发时间")
}
