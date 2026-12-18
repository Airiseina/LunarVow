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

// Context returns only measured weather that can carry a conversation on its own.
func (w *Weather) Context(ctx context.Context, city string, now time.Time) string {
	city = strings.TrimSpace(city)
	if city == "" || w == nil {
		return ""
	}
	w.mu.Lock()
	cached, ok := w.cache[city]
	w.mu.Unlock()
	if ok && now.Sub(cached.at) < 90*time.Minute {
		return cached.line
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
		return ""
	}
	p := location.Results[0]
	if p.Latitude == nil || p.Longitude == nil {
		return ""
	}
	var weather struct {
		Current struct {
			Temperature *float64 `json:"temperature_2m"`
			Code        *int     `json:"weather_code"`
		}
	}
	raw := fmt.Sprintf("%s/v1/forecast?latitude=%g&longitude=%g&current=temperature_2m,weather_code", base, *p.Latitude, *p.Longitude)
	if w.get(call, raw, &weather) != nil || weather.Current.Temperature == nil || weather.Current.Code == nil {
		return ""
	}
	line := fmt.Sprintf("管理员配置的公开城市 %s：%.1f°C，%s（Open-Meteo，%s）", city, *weather.Current.Temperature, weatherDescription(*weather.Current.Code), now.In(Beijing).Format("15:04"))
	if !notableWeather(*weather.Current.Code, *weather.Current.Temperature) {
		line = ""
	}
	w.mu.Lock()
	if w.cache == nil {
		w.cache = map[string]weatherEntry{}
	}
	w.cache[city] = weatherEntry{line, now}
	w.mu.Unlock()
	return line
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

func notableWeather(code int, temp float64) bool {
	return temp <= -5 || temp >= 35 || code >= 51 && code <= 99 && weatherDescription(code) != "天气状况未知"
}
