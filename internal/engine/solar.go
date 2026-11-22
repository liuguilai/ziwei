package engine

import (
	"fmt"
	"math"
	"time"
)

// Solar math is a direct port of the frozen true-solar-time.ts / dst-cn.ts formulas.
// Go owns this step so historical time zones do not depend on goja's Date or Intl.
// The chart bundle must not be asked to apply solar time or DST again.

var chinaDSTTable = [][5]int{
	{1935, 5, 1, 9, 30}, {1936, 5, 1, 9, 30}, {1937, 5, 1, 9, 30}, {1938, 5, 1, 9, 30},
	{1939, 5, 1, 9, 30}, {1940, 5, 1, 9, 30}, {1941, 5, 1, 9, 30}, {1942, 5, 1, 9, 30},
	{1943, 5, 1, 9, 30}, {1944, 5, 1, 9, 30}, {1945, 5, 1, 9, 30}, {1946, 5, 1, 9, 30},
	{1947, 5, 1, 9, 30}, {1948, 5, 1, 9, 30}, {1949, 5, 1, 9, 30}, {1950, 5, 1, 9, 30},
	{1951, 5, 1, 9, 30}, {1952, 3, 1, 10, 31}, {1953, 4, 1, 10, 31}, {1954, 4, 1, 10, 31},
	{1955, 5, 1, 9, 30}, {1956, 5, 1, 9, 30}, {1957, 4, 1, 9, 30}, {1958, 4, 1, 9, 30},
	{1959, 4, 1, 9, 30}, {1960, 6, 1, 9, 30}, {1961, 6, 1, 9, 30}, {1974, 4, 1, 10, 31},
	{1975, 4, 1, 10, 31}, {1979, 7, 1, 9, 30}, {1986, 5, 4, 9, 14}, {1987, 4, 12, 9, 13},
	{1988, 4, 10, 9, 11}, {1989, 4, 16, 9, 17}, {1990, 4, 15, 9, 16}, {1991, 4, 14, 9, 15},
}

// Mainland zones where the mainstream China DST table is meaningful.
var chinaMainstreamZones = map[string]bool{
	"Asia/Shanghai":  true,
	"Asia/Chongqing": true,
	"Asia/Harbin":    true,
	"Asia/Urumqi":    false,
}

func isChinaDST(year, month, day int) bool {
	for _, row := range chinaDSTTable {
		y, m1, d1, m2, d2 := row[0], row[1], row[2], row[3], row[4]
		if year != y {
			continue
		}
		if month > m1 && month < m2 {
			return true
		}
		if month == m1 {
			if day >= d1 {
				return true
			}
		} else if month == m2 {
			if day <= d2 {
				return true
			}
		}
	}
	return false
}

func isLeapYear(year int) bool {
	return year%4 == 0 && (year%100 != 0 || year%400 == 0)
}

func isValidGregorian(year, month, day int) bool {
	if year < 1800 || year > 2200 || month < 1 || month > 12 || day < 1 || day > 31 {
		return false
	}
	t := time.Date(year, time.Month(month), day, 0, 0, 0, 0, time.UTC)
	return t.Year() == year && int(t.Month()) == month && t.Day() == day
}

func dayOfYear(year, month, day int) int {
	utc := time.Date(year, time.Month(month), day, 0, 0, 0, 0, time.UTC)
	start := time.Date(year, time.January, 0, 0, 0, 0, 0, time.UTC)
	return int(utc.Sub(start).Hours() / 24)
}

func shiftGregorian(year, month, day, offset int) (int, int, int) {
	t := time.Date(year, time.Month(month), day, 0, 0, 0, 0, time.UTC).AddDate(0, 0, offset)
	return t.Year(), int(t.Month()), t.Day()
}

func jsRound(x float64) float64 { return math.Floor(x + 0.5) }

func jsMod(value, base float64) float64 {
	r := math.Mod(value, base)
	if r < 0 {
		r += base
	}
	return r
}

func equationOfTimeMinutes(year, month, day, clockHour, clockMinute int) float64 {
	if !isValidGregorian(year, month, day) {
		return 0
	}
	days := 365.0
	if isLeapYear(year) {
		days = 366
	}
	frac := float64(clockHour) + float64(clockMinute)/60
	gamma := (2 * math.Pi / days) * (float64(dayOfYear(year, month, day)-1) + (frac-12)/24)
	return 229.18 * (0.000075 +
		0.001868*math.Cos(gamma) -
		0.032077*math.Sin(gamma) -
		0.014615*math.Cos(2*gamma) -
		0.040849*math.Sin(2*gamma))
}

// SolarResult mirrors true-solar-time.ts.
type SolarResult struct {
	DateValid                  bool
	Corrected                  bool
	LongitudeCorrectionMinutes float64
	EquationOfTimeMinutes      float64
	TotalCorrectionMinutes     float64
	RawMinutes                 float64
	NormalizedMinutes          float64
	DayOffset                  int
	Hour                       int
	Minute                     int
	Second                     int
	Branch                     int
}

func calculateTrueSolarTime(year, month, day, clockHour, clockMinute int, longitude *float64, utcOffsetMinutes int) SolarResult {
	dateValid := isValidGregorian(year, month, day)
	corrected := longitude != nil && !math.IsNaN(*longitude) && !math.IsInf(*longitude, 0)
	// Callers always pass an explicit standard offset. UTC is 0, which selects the 0° meridian.
	// The JavaScript helper instead treats "undefined" as 120°. Do not also pass a DST offset.
	meridian := float64(utcOffsetMinutes) / 4
	var longitudeCorrection float64
	if corrected {
		longitudeCorrection = (*longitude - meridian) * 4
	}
	var eot float64
	if corrected && dateValid {
		eot = equationOfTimeMinutes(year, month, day, clockHour, clockMinute)
	}
	total := longitudeCorrection + eot
	raw := float64(clockHour*60+clockMinute) + total
	roundedTotalSeconds := jsRound(raw * 60)
	dayOffset := int(math.Floor(roundedTotalSeconds / 86400))
	secondOfDay := jsMod(roundedTotalSeconds, 86400)
	hour := int(math.Floor(secondOfDay / 3600))
	minute := int(math.Floor(math.Mod(secondOfDay, 3600) / 60))
	second := int(math.Mod(secondOfDay, 60))
	normalized := secondOfDay / 60
	return SolarResult{
		DateValid:                  dateValid,
		Corrected:                  corrected,
		LongitudeCorrectionMinutes: longitudeCorrection,
		EquationOfTimeMinutes:      eot,
		TotalCorrectionMinutes:     total,
		RawMinutes:                 raw,
		NormalizedMinutes:          normalized,
		DayOffset:                  dayOffset,
		Hour:                       hour,
		Minute:                     minute,
		Second:                     second,
		Branch:                     branchFromSolarMinutes(normalized),
	}
}

func branchFromSolarMinutes(normalized float64) int {
	if normalized >= 1380 || normalized < 60 {
		return 0
	}
	return int(math.Floor((normalized-60)/120)) + 1
}

func resolveZiweiDayOffset(solar SolarResult, lateZishi string) int {
	if lateZishi == "" {
		lateZishi = "next-day"
	}
	nextDay := lateZishi == "next-day"
	isLate := solar.Branch == 0 && solar.NormalizedMinutes >= 1380
	if solar.DayOffset < 0 && isLate {
		if nextDay {
			return solar.DayOffset + 1
		}
		return solar.DayOffset
	}
	if solar.DayOffset != 0 {
		return solar.DayOffset
	}
	if isLate {
		if nextDay {
			return 1
		}
		return 0
	}
	return 0
}

// AllowedZones is the historical-zone whitelist for P0. It is not a claim of full global coverage.
var AllowedZones = []string{
	"Asia/Shanghai", "Asia/Taipei", "Asia/Hong_Kong", "Asia/Macau",
	"Asia/Singapore", "Asia/Tokyo", "Asia/Seoul",
	"America/New_York", "America/Toronto", "America/Chicago", "America/Denver",
	"America/Los_Angeles", "America/Vancouver",
	"Australia/Sydney", "Australia/Melbourne",
	"Europe/London", "Europe/Paris",
	"Pacific/Auckland",
}

func zoneAllowed(name string) bool {
	for _, z := range AllowedZones {
		if z == name {
			return true
		}
	}
	return false
}

func standardOffsetMinutes(loc *time.Location, year int) int {
	jan := time.Date(year, 1, 15, 12, 0, 0, 0, loc)
	jul := time.Date(year, 7, 15, 12, 0, 0, 0, loc)
	if jan.IsDST() && !jul.IsDST() {
		_, off := jul.Zone()
		return off / 60
	}
	if !jan.IsDST() {
		_, off := jan.Zone()
		return off / 60
	}
	_, off := jul.Zone()
	return off / 60
}

type civilKind string

const (
	civilOK        civilKind = "ok"
	civilGap       civilKind = "gap"
	civilAmbiguous civilKind = "ambiguous"
)

func classifyCivil(loc *time.Location, year, month, day, hour, minute int) (time.Time, civilKind, time.Time, time.Time) {
	t := time.Date(year, time.Month(month), day, hour, minute, 0, 0, loc)
	if t.Year() != year || int(t.Month()) != month || t.Day() != day || t.Hour() != hour || t.Minute() != minute {
		return t, civilGap, time.Time{}, time.Time{}
	}
	utc := t.UTC()
	var other time.Time
	found := false
	for _, delta := range []time.Duration{-3 * time.Hour, -2 * time.Hour, -time.Hour, time.Hour, 2 * time.Hour, 3 * time.Hour} {
		cand := utc.Add(delta).In(loc)
		if cand.Equal(t) {
			continue
		}
		if cand.Year() == year && int(cand.Month()) == month && cand.Day() == day && cand.Hour() == hour && cand.Minute() == minute {
			other = cand
			found = true
			break
		}
	}
	if !found {
		return t, civilOK, t, t
	}
	if other.Before(t) {
		return t, civilAmbiguous, other, t
	}
	return t, civilAmbiguous, t, other
}

func subtractHour(year, month, day, hour, minute int) (int, int, int, int, int) {
	t := time.Date(year, time.Month(month), day, hour, minute, 0, 0, time.UTC).Add(-time.Hour)
	return t.Year(), int(t.Month()), t.Day(), t.Hour(), t.Minute()
}

// NormalizeInput is the raw birth form. HourIndex is 0–11 and is never a wall-clock hour.
type NormalizeInput struct {
	Calendar    string   `json:"calendar"`
	Year        int      `json:"year"`
	Month       int      `json:"month"`
	Day         int      `json:"day"`
	IsLeapMonth bool     `json:"is_leap_month"`
	TimeMode    string   `json:"time_mode"` // clock, branch, unknown
	ClockHour   int      `json:"clock_hour"`
	ClockMinute int      `json:"clock_minute"`
	HourIndex   int      `json:"hour_index"`
	Timezone    string   `json:"timezone"`
	Longitude   *float64 `json:"longitude"`
	Gender      string   `json:"gender"`
	LateZishi   string   `json:"late_zishi"`
	LeapMonth   string   `json:"leap_month"`
	DSTChoice   string   `json:"dst_choice"`  // wall (default) or standard
	FoldChoice  string   `json:"fold_choice"` // earlier or later when the civil time is ambiguous
	LunarYear   int      `json:"lunar_year"`
	LunarMonth  int      `json:"lunar_month"`
	LunarDay    int      `json:"lunar_day"`
}

// Trace is stored with the chart so a later reader can see each adjustment was applied once.
type Trace struct {
	Timezone              string   `json:"timezone"`
	IANAOffsetMinutes     int      `json:"iana_offset_minutes"`
	StandardOffsetMinutes int      `json:"standard_offset_minutes"`
	IANADST               bool     `json:"iana_dst"`
	ChinaMainstreamDST    bool     `json:"china_mainstream_dst"`
	DSTDisagreement       bool     `json:"dst_disagreement"`
	DSTChoice             string   `json:"dst_choice"`
	DSTSubtractedOnce     bool     `json:"dst_subtracted_once"`
	Fold                  string   `json:"fold"`
	ClockYear             int      `json:"clock_year"`
	ClockMonth            int      `json:"clock_month"`
	ClockDay              int      `json:"clock_day"`
	ClockHour             int      `json:"clock_hour"`
	ClockMinute           int      `json:"clock_minute"`
	SolarCorrected        bool     `json:"solar_corrected"`
	SolarBranch           int      `json:"solar_branch"`
	ZiweiDayOffset        int      `json:"ziwei_day_offset"`
	LateZishi             string   `json:"late_zishi"`
	LeapMonth             string   `json:"leap_month"`
	TimeMode              string   `json:"time_mode"`
	Notice                string   `json:"notice,omitempty"`
	Longitude             *float64 `json:"longitude,omitempty"`
}

type NormalizeResult struct {
	Year      int
	Month     int
	Day       int
	Hour      int
	Gender    string
	LeapMonth string
	Trace     Trace
	Unknown   bool
}

func (p *Pool) Normalize(in NormalizeInput) (NormalizeResult, error) {
	if in.Gender != "male" && in.Gender != "female" {
		return NormalizeResult{}, fmt.Errorf("gender must be male or female")
	}
	if in.LateZishi == "" {
		in.LateZishi = "next-day"
	}
	switch in.LateZishi {
	case "next-day", "current-day", "all-current", "day-cur-time-next":
	default:
		return NormalizeResult{}, fmt.Errorf("unsupported late_zishi")
	}
	if in.LeapMonth == "" {
		in.LeapMonth = "split"
	}
	switch in.LeapMonth {
	case "split", "next-month", "prev-month", "origin-month":
	default:
		return NormalizeResult{}, fmt.Errorf("unsupported leap_month")
	}
	if in.Calendar == "" {
		in.Calendar = "solar"
	}
	if in.TimeMode == "" {
		in.TimeMode = "clock"
	}
	if !zoneAllowed(in.Timezone) {
		return NormalizeResult{}, fmt.Errorf("timezone is outside the P0 whitelist")
	}
	loc, err := time.LoadLocation(in.Timezone)
	if err != nil {
		return NormalizeResult{}, fmt.Errorf("load timezone: %w", err)
	}
	year, month, day := in.Year, in.Month, in.Day
	if in.Calendar == "lunar" {
		if p == nil {
			return NormalizeResult{}, fmt.Errorf("lunar conversion requires the chart runtime")
		}
		sy, sm, sd, err := p.LunarToSolar(in.LunarYear, in.LunarMonth, in.LunarDay, in.IsLeapMonth)
		if err != nil {
			return NormalizeResult{}, err
		}
		year, month, day = sy, sm, sd
	} else if in.Calendar != "solar" {
		return NormalizeResult{}, fmt.Errorf("calendar must be solar or lunar")
	}
	if !isValidGregorian(year, month, day) {
		return NormalizeResult{}, fmt.Errorf("solar date does not exist")
	}
	if in.TimeMode == "unknown" {
		return NormalizeResult{Unknown: true, Gender: in.Gender, LeapMonth: in.LeapMonth, Trace: Trace{
			Timezone: in.Timezone, TimeMode: "unknown", LateZishi: in.LateZishi, LeapMonth: in.LeapMonth,
			Notice: "出生時辰未知。可以查看十二個時辰候選，星敘不會替你填中午。候選過多、解釋不穩定時，不售個人深解。",
		}}, nil
	}
	if in.TimeMode == "branch" {
		if in.HourIndex < 0 || in.HourIndex > 11 {
			return NormalizeResult{}, fmt.Errorf("hour_index must be 0..11")
		}
		return NormalizeResult{
			Year: year, Month: month, Day: day, Hour: in.HourIndex, Gender: in.Gender, LeapMonth: in.LeapMonth,
			Trace: Trace{
				Timezone: in.Timezone, TimeMode: "branch", LateZishi: in.LateZishi, LeapMonth: in.LeapMonth,
				SolarBranch: in.HourIndex, ClockYear: year, ClockMonth: month, ClockDay: day,
				Notice: "已直接使用時辰索引，不再做真太陽時或夏令時換算。",
			},
		}, nil
	}
	if in.TimeMode != "clock" {
		return NormalizeResult{}, fmt.Errorf("time_mode must be clock, branch, or unknown")
	}
	if in.ClockHour < 0 || in.ClockHour > 23 || in.ClockMinute < 0 || in.ClockMinute > 59 {
		return NormalizeResult{}, fmt.Errorf("clock time must be 00:00–23:59")
	}
	civil, kind, earlier, later := classifyCivil(loc, year, month, day, in.ClockHour, in.ClockMinute)
	if kind == civilGap {
		return NormalizeResult{}, fmt.Errorf("this civil time does not exist in %s (DST gap)", in.Timezone)
	}
	chosen := civil
	fold := "unique"
	if kind == civilAmbiguous {
		fold = "ambiguous"
		switch in.FoldChoice {
		case "earlier":
			chosen = earlier
		case "later":
			chosen = later
		default:
			return NormalizeResult{}, fmt.Errorf("civil time is ambiguous in %s; choose fold_choice earlier or later", in.Timezone)
		}
	}
	_, offSec := chosen.Zone()
	ianaOffset := offSec / 60
	stdOff := standardOffsetMinutes(loc, year)
	ianaDST := chosen.IsDST()
	mainstream := chinaMainstreamZones[in.Timezone] && isChinaDST(year, month, day)
	disagreement := chinaMainstreamZones[in.Timezone] && mainstream != ianaDST
	clockY, clockM, clockD, clockH, clockMin := year, month, day, in.ClockHour, in.ClockMinute
	subtracted := false
	choice := in.DSTChoice
	if choice == "" {
		choice = "wall"
	}
	var notice string
	if choice == "standard" {
		clockY, clockM, clockD, clockH, clockMin = subtractHour(clockY, clockM, clockD, clockH, clockMin)
		subtracted = true
		notice = "已按你的選擇把鐘面減去 1 小時，只減一次，並用該時區的標準偏移做真太陽時。"
	} else if choice != "wall" {
		return NormalizeResult{}, fmt.Errorf("dst_choice must be wall or standard")
	} else if ianaDST || mainstream {
		notice = "這個日期落在夏令時討論範圍。星敘不會自動再減 1 小時。若出生證明上的鐘面是夏令時、而你希望按標準時排盤，請明確選擇「換成標準時」。"
		if disagreement {
			notice = "主流中國夏令時表與 IANA 時區資料在這一天不一致。星敘只記錄你選擇的時區偏移，不會把兩套夏令時疊加。若要改鐘面，請明確選擇「換成標準時」。"
		}
	}
	solar := calculateTrueSolarTime(clockY, clockM, clockD, clockH, clockMin, in.Longitude, stdOff)
	if !solar.DateValid {
		return NormalizeResult{}, fmt.Errorf("solar date does not exist after adjustment")
	}
	dayOff := resolveZiweiDayOffset(solar, in.LateZishi)
	cy, cm, cd := clockY, clockM, clockD
	if dayOff != 0 {
		cy, cm, cd = shiftGregorian(clockY, clockM, clockD, dayOff)
	}
	return NormalizeResult{
		Year: cy, Month: cm, Day: cd, Hour: solar.Branch, Gender: in.Gender, LeapMonth: in.LeapMonth,
		Trace: Trace{
			Timezone: in.Timezone, IANAOffsetMinutes: ianaOffset, StandardOffsetMinutes: stdOff,
			IANADST: ianaDST, ChinaMainstreamDST: mainstream, DSTDisagreement: disagreement,
			DSTChoice: choice, DSTSubtractedOnce: subtracted, Fold: fold,
			ClockYear: clockY, ClockMonth: clockM, ClockDay: clockD, ClockHour: clockH, ClockMinute: clockMin,
			SolarCorrected: solar.Corrected, SolarBranch: solar.Branch, ZiweiDayOffset: dayOff,
			LateZishi: in.LateZishi, LeapMonth: in.LeapMonth, TimeMode: "clock", Notice: notice,
			Longitude: in.Longitude,
		},
	}, nil
}
