package calendar

import (
	"testing"
	"time"
)

func TestLunarDates(t *testing.T) {
	for _, v := range []struct {
		y, m, d int
		leap    bool
		want    string
	}{{2025, 1, 1, false, "2025-01-29"}, {2026, 1, 1, false, "2026-02-17"}, {2027, 1, 1, false, "2027-02-06"}, {2026, 8, 15, false, "2026-09-25"}, {2026, 5, 5, false, "2026-06-19"}, {2023, 2, 1, true, "2023-03-22"}, {1900, 1, 1, false, "1900-01-31"}, {2100, 1, 1, false, "2100-02-09"}} {
		got, e := LunarToSolar(v.y, v.m, v.d, v.leap)
		if e != nil || got.Format("2006-01-02") != v.want {
			t.Fatalf("%+v: %v %v", v, got, e)
		}
	}
}
func TestEveAndLeapValidation(t *testing.T) {
	for _, date := range []string{"2025-01-28", "2026-02-16", "2027-02-05"} {
		d, _ := time.ParseInLocation("2006-01-02", date, Beijing)
		found := false
		for _, f := range Festivals(d) {
			found = found || f.ID == "eve"
		}
		if !found {
			t.Fatal(date)
		}
	}
	for _, v := range [][4]int{{2026, 1, 1, 1}, {2026, 12, 30, 0}, {1899, 1, 1, 0}, {2101, 1, 1, 0}} {
		if _, e := LunarToSolar(v[0], v[1], v[2], v[3] == 1); e == nil {
			t.Fatal(v)
		}
	}
}
