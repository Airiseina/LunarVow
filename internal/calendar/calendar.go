// Package calendar implements Gregorian and Chinese lunar dates without runtime dependencies.
package calendar

import (
	"errors"
	"time"
)

var Beijing = time.FixedZone("Beijing", 8*60*60)

type Festival struct {
	ID, Name      string
	AllowMidnight bool
}

func monthDays(year, month int, leap bool) int {
	v := lunarInfo[year-1900]
	if leap {
		if int(v&15) != month {
			return 0
		}
		if v&0x10000 != 0 {
			return 30
		}
		return 29
	}
	if v&(0x10000>>month) != 0 {
		return 30
	}
	return 29
}
func yearDays(year int) int {
	n := 0
	for m := 1; m <= 12; m++ {
		n += monthDays(year, m, false)
	}
	if m := int(lunarInfo[year-1900] & 15); m > 0 {
		n += monthDays(year, m, true)
	}
	return n
}
func LunarToSolar(year, month, day int, leap bool) (time.Time, error) {
	if year < 1900 || year > 2100 || month < 1 || month > 12 || day < 1 {
		return time.Time{}, errors.New("lunar date outside 1900–2100")
	}
	days := monthDays(year, month, leap)
	if days == 0 || day > days {
		return time.Time{}, errors.New("invalid lunar day or leap month")
	}
	offset := day - 1
	for y := 1900; y < year; y++ {
		offset += yearDays(y)
	}
	lm := int(lunarInfo[year-1900] & 15)
	for m := 1; m < month; m++ {
		offset += monthDays(year, m, false)
		if m == lm {
			offset += monthDays(year, m, true)
		}
	}
	if leap {
		offset += monthDays(year, month, false)
	}
	return time.Date(1900, 1, 31, 0, 0, 0, 0, Beijing).AddDate(0, 0, offset), nil
}
func sameDay(a, b time.Time) bool {
	return a.In(Beijing).Format("2006-01-02") == b.In(Beijing).Format("2006-01-02")
}
func Festivals(date time.Time) []Festival {
	date = date.In(Beijing)
	out := []Festival{}
	for _, v := range []struct {
		m time.Month
		d int
		f Festival
	}{{1, 1, Festival{"new_year", "元旦", true}}, {10, 1, Festival{"national", "国庆", false}}, {12, 25, Festival{"christmas", "圣诞", false}}} {
		if date.Month() == v.m && date.Day() == v.d {
			out = append(out, v.f)
		}
	}
	for y := date.Year() - 1; y <= date.Year(); y++ {
		if y < 1900 || y > 2100 {
			continue
		}
		for _, v := range []struct {
			m, d int
			f    Festival
		}{{1, 1, Festival{"spring", "春节", false}}, {1, 15, Festival{"lantern", "元宵", false}}, {5, 5, Festival{"dragon", "端午", false}}, {7, 7, Festival{"qixi", "七夕", false}}, {8, 15, Festival{"mid_autumn", "中秋", false}}} {
			solar, e := LunarToSolar(y, v.m, v.d, false)
			if e == nil && sameDay(date, solar) {
				out = append(out, v.f)
			}
		}
		// Eve is the day preceding next lunar year, including years with only 29 days in month twelve.
		spring, e := LunarToSolar(y, 1, 1, false)
		if e == nil && sameDay(date, spring.AddDate(0, 0, -1)) {
			out = append(out, Festival{"eve", "除夕", true})
		}
	}
	return out
}
