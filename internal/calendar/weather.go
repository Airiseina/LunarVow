package calendar

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

type weatherEntry struct {
	line string
	at   time.Time
}

// Weather caches only explicitly configured public city names, never inferred locations.
type Weather struct {
	Client              *http.Client
	GeoBaseURL, BaseURL string
	mu                  sync.Mutex
	cache               map[string]weatherEntry
}

func LifeRhythm(now time.Time) string {
	n := now.In(Beijing)
	period := "深夜，适合慢下来"
	switch h := n.Hour(); {
	case h >= 6 && h < 11:
		period = "上午，慢慢清醒"
	case h >= 11 && h < 14:
		period = "午间，松弛一下"
	case h >= 14 && h < 18:
		period = "下午，容易想摸鱼"
	case h >= 18 && h < 23:
		period = "晚间，可以松口气"
	}
	names := []string{"小寒", "大寒", "立春", "雨水", "惊蛰", "春分", "清明", "谷雨", "立夏", "小满", "芒种", "夏至", "小暑", "大暑", "立秋", "处暑", "白露", "秋分", "寒露", "霜降", "立冬", "小雪", "大雪", "冬至"}
	offsets := []int{0, 21208, 42467, 63836, 85337, 107014, 128867, 150921, 173149, 195551, 218072, 240693, 263343, 285989, 308563, 331033, 353350, 375494, 397447, 419210, 440795, 462224, 483532, 504758}
	term := "冬至"
	for y := n.Year() - 1; y <= n.Year(); y++ {
		for i, v := range offsets {
			at := time.Date(1900, 1, 6, 2, 5, 0, 0, time.UTC).Add(time.Duration(float64(y-1900)*31556925974.7) * time.Millisecond).Add(time.Duration(v) * time.Minute)
			if !at.After(n) {
				term = names[i]
			}
		}
	}
	return "北京时间段：" + period + "；节气约在" + term + "。这是季节与时段背景，不代表当地实测天气。"
}

func (w *Weather) Context(ctx context.Context, city string, now time.Time) string {
	fallback := LifeRhythm(now)
	city = strings.TrimSpace(city)
	if city == "" || w == nil {
		return fallback
	}
	w.mu.Lock()
	cached, ok := w.cache[city]
	w.mu.Unlock()
	if ok && now.Sub(cached.at) < 90*time.Minute {
		return fallback + "\n" + cached.line
	}
	call, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	geo, base := w.GeoBaseURL, w.BaseURL
	if geo == "" {
		geo = "https://geocoding-api.open-meteo.com"
	}
	if base == "" {
		base = "https://api.open-meteo.com"
	}
	var location struct {
		Results []struct{ Latitude, Longitude *float64 }
	}
	if w.get(call, geo+"/v1/search?count=1&language=zh&name="+url.QueryEscape(city), &location) != nil || len(location.Results) == 0 {
		return fallback
	}
	p := location.Results[0]
	if p.Latitude == nil || p.Longitude == nil {
		return fallback
	}
	var weather struct {
		Current struct {
			Temperature *float64 `json:"temperature_2m"`
			Code        *int     `json:"weather_code"`
		}
	}
	raw := fmt.Sprintf("%s/v1/forecast?latitude=%g&longitude=%g&current=temperature_2m,weather_code", base, *p.Latitude, *p.Longitude)
	if w.get(call, raw, &weather) != nil || weather.Current.Temperature == nil || weather.Current.Code == nil {
		return fallback
	}
	line := fmt.Sprintf("管理员配置的公开城市 %s：%.1f°C，%s（Open-Meteo，%s）", city, *weather.Current.Temperature, weatherDescription(*weather.Current.Code), now.In(Beijing).Format("15:04"))
	w.mu.Lock()
	if w.cache == nil {
		w.cache = map[string]weatherEntry{}
	}
	w.cache[city] = weatherEntry{line, now}
	w.mu.Unlock()
	return fallback + "\n" + line
}
func (w *Weather) get(ctx context.Context, raw string, out any) error {
	req, e := http.NewRequestWithContext(ctx, http.MethodGet, raw, nil)
	if e != nil {
		return e
	}
	client := w.Client
	if client == nil {
		client = http.DefaultClient
	}
	r, e := client.Do(req)
	if e != nil {
		return e
	}
	defer r.Body.Close()
	if r.StatusCode != 200 {
		return fmt.Errorf("weather HTTP %d", r.StatusCode)
	}
	return json.NewDecoder(io.LimitReader(r.Body, 128<<10)).Decode(out)
}
func weatherDescription(code int) string {
	switch {
	case code == 0:
		return "晴"
	case code >= 1 && code <= 3:
		return "多云或阴"
	case code == 45 || code == 48:
		return "雾"
	case code >= 51 && code <= 67:
		return "雨"
	case code >= 71 && code <= 77:
		return "雪"
	case code >= 80 && code <= 82:
		return "阵雨"
	case code == 85 || code == 86:
		return "阵雪"
	case code >= 95 && code <= 99:
		return "雷雨"
	default:
		return "天气状况未知"
	}
}
