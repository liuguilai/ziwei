package engine

import (
	"context"
	"encoding/json"
	"math"
	"os"
	"testing"
	"time"
)

func TestChartGoldens(t *testing.T) {
	pool, err := NewPool(2, 8*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile("../../testdata/goldens/charts.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		ID        string         `json:"id"`
		Input     map[string]any `json:"input"`
		ChartJSON string         `json:"chartJSON"`
	}
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	if len(cases) < 6 {
		t.Fatalf("expected several goldens, got %d", len(cases))
	}
	for _, c := range cases {
		t.Run(c.ID, func(t *testing.T) {
			in := ChartInput{
				Year: intNum(c.Input["year"]), Month: intNum(c.Input["month"]), Day: intNum(c.Input["day"]),
				Hour: intNum(c.Input["hour"]), Gender: c.Input["gender"].(string), LeapMonth: c.Input["leapMonth"].(string),
			}
			got, err := pool.ComputeJSON(context.Background(), in)
			if err != nil {
				t.Fatal(err)
			}
			if got != c.ChartJSON {
				t.Fatalf("goja chart diverged from node golden (%d vs %d bytes)", len(got), len(c.ChartJSON))
			}
		})
	}
}

func TestSolarGoldens(t *testing.T) {
	raw, err := os.ReadFile("../../testdata/goldens/solar.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		ID    string `json:"id"`
		Input struct {
			Year, Month, Day, ClockHour, ClockMinute int
			Longitude                                *float64 `json:"longitude"`
			UTCOffsetMinutes                         int      `json:"utcOffsetMinutes"`
			LateZishi                                string   `json:"lateZishi"`
		} `json:"input"`
		Solar struct {
			DateValid bool    `json:"dateValid"`
			Branch    int     `json:"branch"`
			Hour      int     `json:"hour"`
			Minute    int     `json:"minute"`
			Second    int     `json:"second"`
			DayOffset int     `json:"dayOffset"`
			EOT       float64 `json:"equationOfTimeMinutes"`
		} `json:"solar"`
		ZiweiDayOffset int  `json:"ziweiDayOffset"`
		ChinaDST       bool `json:"chinaDST"`
		ChartDate      struct {
			Year, Month, Day int
		} `json:"chartDate"`
	}
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	for _, c := range cases {
		t.Run(c.ID, func(t *testing.T) {
			got := calculateTrueSolarTime(c.Input.Year, c.Input.Month, c.Input.Day, c.Input.ClockHour, c.Input.ClockMinute, c.Input.Longitude, c.Input.UTCOffsetMinutes)
			if got.DateValid != c.Solar.DateValid || got.Branch != c.Solar.Branch || got.Hour != c.Solar.Hour || got.Minute != c.Solar.Minute || got.Second != c.Solar.Second || got.DayOffset != c.Solar.DayOffset {
				t.Fatalf("solar mismatch got hour=%d:%d:%d branch=%d dayOffset=%d valid=%v", got.Hour, got.Minute, got.Second, got.Branch, got.DayOffset, got.DateValid)
			}
			if math.Abs(got.EquationOfTimeMinutes-c.Solar.EOT) > 1e-6 {
				t.Fatalf("equation of time drift %v vs %v", got.EquationOfTimeMinutes, c.Solar.EOT)
			}
			off := resolveZiweiDayOffset(got, c.Input.LateZishi)
			if off != c.ZiweiDayOffset {
				t.Fatalf("day offset %d want %d", off, c.ZiweiDayOffset)
			}
			if isChinaDST(c.Input.Year, c.Input.Month, c.Input.Day) != c.ChinaDST {
				t.Fatalf("china dst flag mismatch")
			}
		})
	}
}

func TestNormalizeEdgeTimes(t *testing.T) {
	var p *Pool
	lng := 121.5654
	res, err := p.Normalize(NormalizeInput{
		Calendar: "solar", Year: 1990, Month: 1, Day: 1, TimeMode: "clock",
		ClockHour: 23, ClockMinute: 30, Timezone: "Asia/Taipei", Longitude: &lng,
		Gender: "female", LateZishi: "next-day",
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Year != 1990 || res.Month != 1 || res.Day != 2 || res.Hour != 0 {
		t.Fatalf("late zi chart date = %d-%d-%d hour %d", res.Year, res.Month, res.Day, res.Hour)
	}
	if res.Trace.DSTSubtractedOnce {
		t.Fatal("late zi must not also subtract DST")
	}

	_, err = p.Normalize(NormalizeInput{
		Year: 2024, Month: 3, Day: 10, TimeMode: "clock", ClockHour: 2, ClockMinute: 30,
		Timezone: "America/New_York", Gender: "male",
	})
	if err == nil {
		t.Fatal("spring-forward gap should be rejected")
	}

	_, err = p.Normalize(NormalizeInput{
		Year: 2024, Month: 11, Day: 3, TimeMode: "clock", ClockHour: 1, ClockMinute: 30,
		Timezone: "America/New_York", Gender: "male",
	})
	if err == nil {
		t.Fatal("ambiguous fold should require a choice")
	}
	earlier, err := p.Normalize(NormalizeInput{
		Year: 2024, Month: 11, Day: 3, TimeMode: "clock", ClockHour: 1, ClockMinute: 30,
		Timezone: "America/New_York", Gender: "male", FoldChoice: "earlier",
	})
	if err != nil {
		t.Fatal(err)
	}
	later, err := p.Normalize(NormalizeInput{
		Year: 2024, Month: 11, Day: 3, TimeMode: "clock", ClockHour: 1, ClockMinute: 30,
		Timezone: "America/New_York", Gender: "male", FoldChoice: "later",
	})
	if err != nil {
		t.Fatal(err)
	}
	if earlier.Trace.IANAOffsetMinutes == later.Trace.IANAOffsetMinutes {
		t.Fatalf("fold choices should record different offsets, both %d", earlier.Trace.IANAOffsetMinutes)
	}
	if earlier.Trace.DSTSubtractedOnce || later.Trace.DSTSubtractedOnce {
		t.Fatal("fold selection must not subtract an extra hour")
	}

	sh, err := p.Normalize(NormalizeInput{
		Year: 1988, Month: 4, Day: 12, TimeMode: "clock", ClockHour: 12, ClockMinute: 0,
		Timezone: "Asia/Shanghai", Gender: "male",
	})
	if err != nil {
		t.Fatal(err)
	}
	if !sh.Trace.ChinaMainstreamDST || sh.Trace.IANADST || !sh.Trace.DSTDisagreement {
		t.Fatalf("1988-04-12 should disagree: mainstream=%v iana=%v", sh.Trace.ChinaMainstreamDST, sh.Trace.IANADST)
	}
	if sh.Trace.DSTSubtractedOnce || sh.Trace.StandardOffsetMinutes != 480 {
		t.Fatalf("disagreement must not auto-adjust: %+v", sh.Trace)
	}

	summer, err := p.Normalize(NormalizeInput{
		Year: 1988, Month: 4, Day: 18, TimeMode: "clock", ClockHour: 12, ClockMinute: 0,
		Timezone: "Asia/Shanghai", Gender: "male",
	})
	if err != nil {
		t.Fatal(err)
	}
	if !summer.Trace.IANADST || summer.Trace.IANAOffsetMinutes != 540 || summer.Trace.DSTSubtractedOnce {
		t.Fatalf("IANA DST should be recorded once: %+v", summer.Trace)
	}
	chosen, err := p.Normalize(NormalizeInput{
		Year: 1988, Month: 4, Day: 18, TimeMode: "clock", ClockHour: 12, ClockMinute: 0,
		Timezone: "Asia/Shanghai", Gender: "male", DSTChoice: "standard",
	})
	if err != nil {
		t.Fatal(err)
	}
	if !chosen.Trace.DSTSubtractedOnce || chosen.Trace.ClockHour != 11 {
		t.Fatalf("explicit standard choice should subtract once: %+v", chosen.Trace)
	}
}

func intNum(v any) int {
	switch n := v.(type) {
	case float64:
		return int(n)
	case int:
		return n
	default:
		return 0
	}
}
