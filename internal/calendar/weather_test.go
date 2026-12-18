package calendar

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestWeatherConfiguredCityCacheAndFallback(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path == "/v1/search" {
			if r.URL.Query().Get("name") != "杭州" {
				t.Error("city lost")
			}
			w.Write([]byte(`{"results":[{"latitude":30.2,"longitude":120.1}]}`))
			return
		}
		if r.URL.Query().Get("current") != "temperature_2m,weather_code" {
			t.Error("missing current fields")
		}
		w.Write([]byte(`{"current":{"temperature_2m":12.5,"weather_code":61}}`))
	}))
	defer server.Close()
	now := time.Date(2026, 12, 13, 20, 0, 0, 0, Beijing)
	weather := &Weather{Client: server.Client(), BaseURL: server.URL, GeoBaseURL: server.URL}
	if got := weather.Context(t.Context(), "", now); calls.Load() != 0 || got != "" {
		t.Fatal(got, calls.Load())
	}
	for range 3 {
		if got := weather.Context(t.Context(), "杭州", now); !strings.Contains(got, "12.5°C，雨") {
			t.Fatal(got)
		}
	}
	if calls.Load() != 2 {
		t.Fatal("cache miss", calls.Load())
	}
	weather.Context(t.Context(), "杭州", now.Add(91*time.Minute))
	if calls.Load() != 4 {
		t.Fatal("cache did not expire")
	}
	server.Close()
	if got := weather.Context(t.Context(), "上海", now); got != "" {
		t.Fatal("failure did not fall back", got)
	}
}

func TestNotableWeather(t *testing.T) {
	if notableWeather(3, 22) || notableWeather(0, 24) || !notableWeather(95, 21) || !notableWeather(0, 36) || !notableWeather(71, 0) {
		t.Fatal("weather hook")
	}
}
