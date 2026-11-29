package controller

import (
	"encoding/json"
	"fmt"
	"l4d2-manager-next/db"
	"l4d2-manager-next/logic"
	"l4d2-manager-next/middlewares"
	"l4d2-manager-next/model"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
)

func setupPlayerStatsTestDB(t *testing.T) {
	t.Helper()

	oldDB := db.PlayerStatsDB
	testDB, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "player_stats.db")), &gorm.Config{})
	if err != nil {
		t.Fatalf("open test db: %v", err)
	}
	if err := testDB.AutoMigrate(&model.PlayerStatSnapshot{}, &model.PlayerStatPlayer{}); err != nil {
		t.Fatalf("migrate test db: %v", err)
	}
	sqlDB, err := testDB.DB()
	if err != nil {
		t.Fatalf("get sql db: %v", err)
	}

	db.PlayerStatsDB = testDB
	t.Cleanup(func() {
		sqlDB.Close()
		db.PlayerStatsDB = oldDB
	})
}

func TestCleanupPlayerStatsDeletesExpiredRows(t *testing.T) {
	setupPlayerStatsTestDB(t)

	oldTimestamp := time.Now().Add(-31 * 24 * time.Hour).Unix()
	newTimestamp := time.Now().Unix()
	oldSnapshot := model.PlayerStatSnapshot{Timestamp: oldTimestamp, ServerOnline: true, CollectOK: true}
	newSnapshot := model.PlayerStatSnapshot{Timestamp: newTimestamp, ServerOnline: true, CollectOK: true}

	if err := db.PlayerStatsDB.Create(&oldSnapshot).Error; err != nil {
		t.Fatalf("create old snapshot: %v", err)
	}
	if err := db.PlayerStatsDB.Create(&newSnapshot).Error; err != nil {
		t.Fatalf("create new snapshot: %v", err)
	}
	if err := db.PlayerStatsDB.Create(&[]model.PlayerStatPlayer{
		{SnapshotID: oldSnapshot.ID, Timestamp: oldTimestamp, SteamID: "STEAM_1:0:1"},
		{SnapshotID: newSnapshot.ID, Timestamp: newTimestamp, SteamID: "STEAM_1:0:2"},
	}).Error; err != nil {
		t.Fatalf("create players: %v", err)
	}

	cleanupPlayerStats()

	var oldSnapshotCount int64
	db.PlayerStatsDB.Model(&model.PlayerStatSnapshot{}).Where("id = ?", oldSnapshot.ID).Count(&oldSnapshotCount)
	if oldSnapshotCount != 0 {
		t.Fatalf("old snapshot count = %d, want 0", oldSnapshotCount)
	}

	var oldPlayerCount int64
	db.PlayerStatsDB.Model(&model.PlayerStatPlayer{}).Where("snapshot_id = ?", oldSnapshot.ID).Count(&oldPlayerCount)
	if oldPlayerCount != 0 {
		t.Fatalf("old player count = %d, want 0", oldPlayerCount)
	}

	var newSnapshotCount int64
	db.PlayerStatsDB.Model(&model.PlayerStatSnapshot{}).Where("id = ?", newSnapshot.ID).Count(&newSnapshotCount)
	if newSnapshotCount != 1 {
		t.Fatalf("new snapshot count = %d, want 1", newSnapshotCount)
	}
}

func TestGetPlayerStatsHourlyAggregatesOfflineAndUniquePlayers(t *testing.T) {
	setupPlayerStatsTestDB(t)
	gin.SetMode(gin.TestMode)

	bucket := time.Now().Add(-time.Hour).Truncate(time.Hour).Unix()
	snapshots := []model.PlayerStatSnapshot{
		{Timestamp: bucket + 60, ServerOnline: true, CollectOK: true, PlayerCount: 2},
		{Timestamp: bucket + 600, ServerOnline: true, CollectOK: true, PlayerCount: 4},
		{Timestamp: bucket + 1200, ServerOnline: false, CollectOK: false, ErrorMessage: "offline"},
	}
	if err := db.PlayerStatsDB.Create(&snapshots).Error; err != nil {
		t.Fatalf("create snapshots: %v", err)
	}
	players := []model.PlayerStatPlayer{
		{SnapshotID: snapshots[0].ID, Timestamp: bucket + 60, SteamID: "STEAM_1:0:1"},
		{SnapshotID: snapshots[1].ID, Timestamp: bucket + 600, SteamID: "STEAM_1:0:1"},
		{SnapshotID: snapshots[1].ID, Timestamp: bucket + 600, SteamID: "STEAM_1:0:2"},
	}
	if err := db.PlayerStatsDB.Create(&players).Error; err != nil {
		t.Fatalf("create players: %v", err)
	}

	form := url.Values{}
	form.Set("start", strconv.FormatInt(bucket, 10))
	form.Set("end", strconv.FormatInt(bucket+3599, 10))
	req := httptest.NewRequest(http.MethodPost, "/player-stats/hourly", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = req
	c.Set("role", "admin")

	GetPlayerStatsHourly(c)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
	}

	var results []struct {
		Timestamp      int64    `json:"timestamp"`
		AvgPlayers     *float64 `json:"avg_players"`
		PeakPlayers    *int     `json:"peak_players"`
		UniquePlayers  int64    `json:"unique_players"`
		OfflineSamples int64    `json:"offline_samples"`
		SampleCount    int64    `json:"sample_count"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &results); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if len(results) != 1 {
		t.Fatalf("len(results) = %d, want 1", len(results))
	}
	got := results[0]
	if got.AvgPlayers == nil || math.Abs(*got.AvgPlayers-3) > 0.001 {
		t.Fatalf("avg_players = %v, want 3", got.AvgPlayers)
	}
	if got.PeakPlayers == nil || *got.PeakPlayers != 4 {
		t.Fatalf("peak_players = %v, want 4", got.PeakPlayers)
	}
	if got.UniquePlayers != 2 {
		t.Fatalf("unique_players = %d, want 2", got.UniquePlayers)
	}
	if got.OfflineSamples != 1 {
		t.Fatalf("offline_samples = %d, want 1", got.OfflineSamples)
	}
	if got.SampleCount != 3 {
		t.Fatalf("sample_count = %d, want 3", got.SampleCount)
	}
}

func TestSearchPlayerStatsPlayersOrdersByEstimatedMinutes(t *testing.T) {
	setupPlayerStatsTestDB(t)
	gin.SetMode(gin.TestMode)

	start := time.Now().Add(-time.Hour).Unix()
	players := []model.PlayerStatPlayer{
		{Timestamp: start + 10, SteamID: "STEAM_1:0:1", Name: "Long Player"},
		{Timestamp: start + 20, SteamID: "STEAM_1:0:1", Name: "Long Player"},
		{Timestamp: start + 50, SteamID: "STEAM_1:0:2", Name: "Recent Player"},
	}
	if err := db.PlayerStatsDB.Create(&players).Error; err != nil {
		t.Fatalf("create players: %v", err)
	}

	form := url.Values{}
	form.Set("start", strconv.FormatInt(start, 10))
	req := httptest.NewRequest(http.MethodPost, "/player-stats/players/search", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = req
	c.Set("role", "admin")

	SearchPlayerStatsPlayers(c)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
	}

	var results []struct {
		SteamID          string `json:"steam_id"`
		EstimatedMinutes int64  `json:"estimated_minutes"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &results); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if len(results) != 2 {
		t.Fatalf("len(results) = %d, want 2", len(results))
	}
	if results[0].SteamID != "STEAM_1:0:1" {
		t.Fatalf("first steam_id = %s, want STEAM_1:0:1", results[0].SteamID)
	}
	if results[0].EstimatedMinutes != 2*playerStatsIntervalMinutes {
		t.Fatalf("estimated_minutes = %d, want %d", results[0].EstimatedMinutes, 2*playerStatsIntervalMinutes)
	}
}

func TestSearchPlayerStatsPlayersReturnsGlobalRankForKeywordMatches(t *testing.T) {
	setupPlayerStatsTestDB(t)
	gin.SetMode(gin.TestMode)

	start := time.Now().Add(-time.Hour).Unix()
	players := []model.PlayerStatPlayer{
		{Timestamp: start + 10, SteamID: "STEAM_1:0:1", Name: "Top Player"},
		{Timestamp: start + 20, SteamID: "STEAM_1:0:1", Name: "Top Player"},
		{Timestamp: start + 30, SteamID: "STEAM_1:0:1", Name: "Top Player"},
		{Timestamp: start + 40, SteamID: "STEAM_1:0:2", Name: "Needle Player"},
		{Timestamp: start + 50, SteamID: "STEAM_1:0:2", Name: "Needle Player"},
		{Timestamp: start + 60, SteamID: "STEAM_1:0:3", Name: "Low Player"},
	}
	if err := db.PlayerStatsDB.Create(&players).Error; err != nil {
		t.Fatalf("create players: %v", err)
	}

	form := url.Values{}
	form.Set("keyword", "Needle")
	form.Set("start", strconv.FormatInt(start, 10))
	req := httptest.NewRequest(http.MethodPost, "/player-stats/players/search", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = req
	c.Set("role", "admin")

	SearchPlayerStatsPlayers(c)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
	}

	var results []struct {
		SteamID string `json:"steam_id"`
		Rank    int    `json:"rank"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &results); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if len(results) != 1 {
		t.Fatalf("len(results) = %d, want 1", len(results))
	}
	if results[0].SteamID != "STEAM_1:0:2" {
		t.Fatalf("steam_id = %s, want STEAM_1:0:2", results[0].SteamID)
	}
	if results[0].Rank != 2 {
		t.Fatalf("rank = %d, want 2", results[0].Rank)
	}
}

func TestPlayerListRangeUsesLocalCalendar(t *testing.T) {
	for _, test := range []struct {
		zone, day, startUTC string
		hours               int
	}{
		{"America/New_York", "2026-03-08", "2026-03-08T05:00:00Z", 23},
		{"America/New_York", "2026-11-01", "2026-11-01T04:00:00Z", 25},
		{"America/Santiago", "2026-09-06", "2026-09-06T04:00:00Z", 23},
		{"America/Havana", "2026-11-01", "2026-11-01T04:00:00Z", 25},
	} {
		t.Run(test.zone+"/"+test.day, func(t *testing.T) {
			loc, err := time.LoadLocation(test.zone)
			if err != nil {
				t.Fatal(err)
			}
			old := time.Local
			time.Local = loc
			t.Cleanup(func() { time.Local = old })
			startUTC, err := time.Parse(time.RFC3339, test.startUTC)
			if err != nil {
				t.Fatal(err)
			}
			now := startUTC.Add(60 * time.Hour).In(loc)
			check := func(form url.Values, wantStart, wantEnd int64) {
				t.Helper()
				c, _ := gin.CreateTestContext(httptest.NewRecorder())
				c.Request = httptest.NewRequest(http.MethodPost, "/player-stats/players/search", strings.NewReader(form.Encode()))
				c.Request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
				start, end, err := playerListRange(c, now)
				if err != nil || start != wantStart || end != wantEnd {
					t.Fatalf("%v range = [%v, %v), %v; want [%v, %v)", form, time.Unix(start, 0).UTC(), time.Unix(end, 0).UTC(), err, time.Unix(wantStart, 0).UTC(), time.Unix(wantEnd, 0).UTC())
				}
			}
			check(url.Values{"start_date": {test.day}, "end_date": {test.day}}, startUTC.Unix(), startUTC.Add(time.Duration(test.hours)*time.Hour).Unix())
			cutoff := now.Add(-30 * 24 * time.Hour)
			check(nil, cutoff.Unix(), now.Unix()+1)
			check(url.Values{"start_date": {cutoff.Format(time.DateOnly)}, "end_date": {now.Format(time.DateOnly)}}, cutoff.Unix(), now.Unix()+1)
		})
	}
}

func TestPlayerStatsListSearchHTTP(t *testing.T) {
	setupPlayerStatsTestDB(t)
	store := setupAuthControllerStore(t)
	guest, err := store.Create(logic.CreateAuthCodeRequest{})
	if err != nil {
		t.Fatal(err)
	}
	router := gin.New()
	group := router.Group("/player-stats", middlewares.Auth())
	group.POST("/config", GetPlayerStatsConfig)
	group.POST("/players/search", SearchPlayerStatsPlayers)
	post := func(path, credential string, form url.Values, status int, out any) {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/player-stats/"+path, strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Authorization", "Bearer "+credential)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		if w.Code != status {
			t.Fatalf("%s %v: status %d, want %d: %s", path, form, w.Code, status, w.Body.String())
		}
		if out != nil {
			if err := json.Unmarshal(w.Body.Bytes(), out); err != nil {
				t.Fatalf("%s: %v", path, err)
			}
		}
	}
	now := time.Now()
	cutoff := now.Add(-30 * 24 * time.Hour)
	var cfg struct {
		Min string `json:"list_min_date"`
		Max string `json:"list_max_date"`
	}
	admin := logic.AdministratorPassword()
	post("config", admin, nil, 200, &cfg)
	if cfg.Min != cutoff.Format(time.DateOnly) || cfg.Max != now.Format(time.DateOnly) {
		t.Fatalf("list dates = %q to %q; clock %v", cfg.Min, cfg.Max, now)
	}

	const path = "players/search"
	post(path, guest.Code, url.Values{"page": {"1"}}, 403, nil)
	for _, form := range []url.Values{
		{"start_date": {cfg.Min}}, {"end_date": {cfg.Max}},
		{"start_date": {""}, "end_date": {""}}, {"start_date": {" " + cfg.Min}, "end_date": {cfg.Max}},
		{"start_date": {"2026-02-30"}, "end_date": {cfg.Max}}, {"start_date": {cfg.Max}, "end_date": {cfg.Min}},
		{"start_date": {cutoff.AddDate(0, 0, -1).Format(time.DateOnly)}, "end_date": {cfg.Max}},
		{"start_date": {cfg.Min}, "end_date": {now.AddDate(0, 0, 1).Format(time.DateOnly)}},
		{"page": {"0"}}, {"page": {"x"}}, {"page": {"1"}, "page_size": {"0"}}, {"page": {"1"}, "page_size": {"51"}},
	} {
		post(path, admin, form, 400, nil)
	}

	// Samples at the two midnights distinguish the first and last selected days.
	day := now.AddDate(0, 0, -3)
	first := time.Date(day.Year(), day.Month(), day.Day(), 0, 0, 0, 0, time.Local)
	next := first.AddDate(0, 0, 1)
	start, last := first.Unix(), next.Unix()-1
	players := []model.PlayerStatPlayer{
		{Timestamp: start - 1, SteamID: "leader", Name: "match outside"},
		{Timestamp: start, SteamID: "leader"}, {Timestamp: start + 1, SteamID: "leader"},
		{Timestamp: start + 2, SteamID: "leader"}, {Timestamp: start + 3, SteamID: "leader"},
		{Timestamp: start, SteamID: "renamed", Name: "old MATCH alias"},
		{Timestamp: last, SteamID: "renamed", Name: "same-second older name"},
		{Timestamp: last, SteamID: "renamed", Name: "current", IP: "192.0.2.1", Location: "latest"},
		{Timestamp: next.Unix(), SteamID: "renamed", Name: "next day"},
		{Timestamp: next.Unix(), SteamID: "next-day-only", Name: "match"},
		{Timestamp: cutoff.Add(-time.Hour).Unix(), SteamID: "expired"},
		{Timestamp: now.Add(time.Hour).Unix(), SteamID: "future"},
	}
	for i := 0; i < 205; i++ {
		players = append(players, model.PlayerStatPlayer{Timestamp: start, SteamID: fmt.Sprintf("bulk%03d", i), Name: "match"})
	}
	if err := db.PlayerStatsDB.CreateInBatches(&players, 50).Error; err != nil {
		t.Fatal(err)
	}

	type item struct {
		SteamID       string `json:"steam_id"`
		Name          string `json:"name"`
		IP            string `json:"ip"`
		Location      string `json:"location"`
		Rank          int    `json:"rank"`
		LastSeen      int64  `json:"last_seen"`
		LastSeenLocal string `json:"last_seen_local"`
		Minutes       int    `json:"estimated_minutes"`
	}
	search := func(form url.Values, total, size int) []item {
		t.Helper()
		var result struct {
			Items []item `json:"items"`
			Total int    `json:"total"`
		}
		post(path, admin, form, 200, &result)
		if result.Items == nil || result.Total != total || len(result.Items) != size {
			t.Fatalf("%v: total=%d, item count=%d, null=%t; want %d and %d", form, result.Total, len(result.Items), result.Items == nil, total, size)
		}
		return result.Items
	}
	date := first.Format(time.DateOnly)
	form := url.Values{"start_date": {date}, "end_date": {date}, "page": {"1"}, "keyword": {"match"}}
	page := search(form, 206, 10)
	if got := page[0]; got.SteamID != "renamed" || got.Rank != 2 || got.Minutes != 30 || got.LastSeen != last || got.Name != "current" || got.IP != "192.0.2.1" || got.Location != "latest" {
		t.Fatalf("range-specific rank, duration or last sample: %+v", got)
	}
	if want := time.Unix(last, 0).In(time.Local).Format(time.DateTime); page[0].LastSeenLocal != want {
		t.Fatalf("last_seen_local = %q, want %q", page[0].LastSeenLocal, want)
	}
	form.Set("page", "21")
	tail := search(form, 206, 6)
	if tail[0].SteamID != "bulk199" || tail[0].Rank != 202 || tail[5].SteamID != "bulk204" || tail[5].Rank != 207 {
		t.Fatalf("last page = %+v", tail)
	}
	form.Set("page", "22")
	search(form, 206, 0)
	form.Set("page", "1")
	form.Set("keyword", "no such player")
	search(form, 0, 0)
	form.Set("keyword", "next-day-only")
	search(form, 0, 0)
	form.Set("end_date", next.Format(time.DateOnly))
	search(form, 1, 1)
	search(url.Values{"page": {"1"}, "page_size": {"50"}}, 208, 50)
	search(url.Values{"start_date": {cfg.Min}, "end_date": {cfg.Max}, "page": {"1"}}, 208, 10)
	var legacy []map[string]json.RawMessage
	post(path, admin, url.Values{"start": {strconv.FormatInt(start, 10)}, "keyword": {"renamed"}}, 200, &legacy)
	if len(legacy) != 1 || legacy[0]["last_seen_local"] != nil {
		t.Fatalf("legacy search response changed: %v", legacy)
	}
}
