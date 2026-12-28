package core

import (
	"context"
	"encoding/json"
	"path/filepath"
	"time"
)

// SummaryURL is changed in tests.
var SummaryURL = "https://modhangar.com/api/live/summary"

const risingDays = 7

type rising struct {
	Day string   `json:"day"`
	IDs []string `json:"ids"`
}

// LoadRising is the last list brought by FetchRising, unless it is no longer this week's.
func LoadRising(dir string, now time.Time) []string {
	var r rising
	if readJSON(filepath.Join(dir, "rising.json"), &r) != nil || r.Day <= now.AddDate(0, 0, -risingDays).Format("2006-01-02") {
		return nil
	}
	return r.IDs
}

// FetchRising brings the mods whose downloads grow most this week, the first the one that grows most.
// The website works it out once a day, so it is asked once a day, however often the program looks for new versions.
func FetchRising(dir string, now time.Time) error {
	file, today := filepath.Join(dir, "rising.json"), now.Format("2006-01-02")
	var had rising
	if readJSON(file, &had) == nil && had.Day == today {
		return nil
	}
	b, err := get(context.Background(), SummaryURL, 4<<20)
	if err != nil {
		return err
	}
	var s struct {
		Up []string `json:"up"`
	}
	if err := json.Unmarshal(b, &s); err != nil {
		return err
	}
	return writeJSON(file, rising{today, s.Up})
}
