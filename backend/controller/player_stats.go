package controller

import (
	"errors"
	"fmt"
	"l4d2-manager-next/db"
	"l4d2-manager-next/logic"
	"l4d2-manager-next/model"
	"log"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

const (
	playerStatsIntervalMinutes = 10
	playerStatsRetentionDays   = 30
	playerStatsRetention       = playerStatsRetentionDays * 24 * time.Hour
)

var playerStatsCollectMutex sync.Mutex

type PlayerStatsTrendResult struct {
	BucketTime     int64    `json:"timestamp" gorm:"column:bucket_time"`
	AvgPlayers     *float64 `json:"avg_players" gorm:"column:avg_players"`
	PeakPlayers    *int     `json:"peak_players" gorm:"column:peak_players"`
	UniquePlayers  int64    `json:"unique_players" gorm:"column:unique_players"`
	OfflineSamples int64    `json:"offline_samples" gorm:"column:offline_samples"`
	SampleCount    int64    `json:"sample_count" gorm:"column:sample_count"`
}

func StartPlayerStatsCollector() {
	cleanupPlayerStats()

	if logic.IsPlayerStatsEnabled() {
		collectPlayerStats()
	}

	collectTicker := time.NewTicker(playerStatsIntervalMinutes * time.Minute)
	cleanupTicker := time.NewTicker(24 * time.Hour)
	defer collectTicker.Stop()
	defer cleanupTicker.Stop()

	for {
		select {
		case <-collectTicker.C:
			if logic.IsPlayerStatsEnabled() {
				collectPlayerStats()
			}
		case <-cleanupTicker.C:
			cleanupPlayerStats()
		}
	}
}

func collectPlayerStats() {
	if db.PlayerStatsDB == nil {
		return
	}

	playerStatsCollectMutex.Lock()
	defer playerStatsCollectMutex.Unlock()

	now := time.Now().Unix()
	snapshot := model.PlayerStatSnapshot{Timestamp: now}

	conn, err := getRconConnection()
	if err != nil {
		snapshot.ErrorMessage = err.Error()
		savePlayerStatsSnapshot(snapshot, nil)
		return
	}
	defer conn.Close()

	res, err := conn.Execute("status")
	if err != nil {
		snapshot.ErrorMessage = fmt.Sprintf("RCON命令执行失败: %v", err)
		savePlayerStatsSnapshot(snapshot, nil)
		return
	}

	difficultyRes, err := conn.Execute("z_difficulty")
	if err != nil {
		difficultyRes = "Unknown"
	}

	gameModeRes, err := conn.Execute("sm_cvar mp_gamemode")
	if err != nil {
		gameModeRes = "Unknown"
	}

	status := logic.ParseStatus(res)
	status.Difficulty = logic.ParseDifficulty(difficultyRes)
	status.GameMode = logic.ParseGameMode(gameModeRes)

	playerCount := status.PlayerCount
	if playerCount == 0 && len(status.Users) > 0 {
		playerCount = len(status.Users)
	}

	snapshot.ServerOnline = true
	snapshot.CollectOK = true
	snapshot.PlayerCount = playerCount
	snapshot.MaxPlayers = status.MaxPlayers
	snapshot.Map = status.Map
	snapshot.Hostname = status.Hostname
	snapshot.Difficulty = status.Difficulty
	snapshot.GameMode = status.GameMode

	players := make([]model.PlayerStatPlayer, 0, len(status.Users))
	for _, user := range status.Users {
		players = append(players, model.PlayerStatPlayer{
			Timestamp: now,
			SteamID:   user.SteamId,
			Name:      user.Name,
			IP:        user.Ip,
			Location:  user.Location,
			Status:    user.Status,
			Delay:     user.Delay,
			Loss:      user.Loss,
			Duration:  user.Duration,
			LinkRate:  user.LinkRate,
		})
	}

	savePlayerStatsSnapshot(snapshot, players)
}

func savePlayerStatsSnapshot(snapshot model.PlayerStatSnapshot, players []model.PlayerStatPlayer) {
	err := db.PlayerStatsDB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(&snapshot).Error; err != nil {
			return err
		}
		if len(players) == 0 {
			return nil
		}
		for i := range players {
			players[i].SnapshotID = snapshot.ID
		}
		return tx.Create(&players).Error
	})
	if err != nil {
		log.Printf("Failed to save player stats snapshot: %v", err)
	}
}

func cleanupPlayerStats() {
	if db.PlayerStatsDB == nil {
		return
	}

	expiration := time.Now().Add(-playerStatsRetentionDays * 24 * time.Hour).Unix()

	var snapshotIDs []uint
	if err := db.PlayerStatsDB.Model(&model.PlayerStatSnapshot{}).
		Where("timestamp < ?", expiration).
		Pluck("id", &snapshotIDs).Error; err != nil {
		log.Printf("Failed to find expired player stats snapshots: %v", err)
		return
	}

	if len(snapshotIDs) > 0 {
		if err := db.PlayerStatsDB.Where("snapshot_id IN ?", snapshotIDs).Delete(&model.PlayerStatPlayer{}).Error; err != nil {
			log.Printf("Failed to cleanup expired player stats players: %v", err)
		}
	}
	if err := db.PlayerStatsDB.Where("timestamp < ?", expiration).Delete(&model.PlayerStatSnapshot{}).Error; err != nil {
		log.Printf("Failed to cleanup expired player stats snapshots: %v", err)
	}
	if err := db.PlayerStatsDB.Where("timestamp < ?", expiration).Delete(&model.PlayerStatPlayer{}).Error; err != nil {
		log.Printf("Failed to cleanup expired orphan player stats players: %v", err)
	}
}

func requirePlayerStatsAdmin(c *gin.Context) bool {
	role, _ := c.Get("role")
	if role != "admin" {
		FailWithError(c, http.StatusForbidden, "需要管理员权限")
		return false
	}
	return true
}

func GetPlayerStatsConfig(c *gin.Context) {
	var lastSnapshot *model.PlayerStatSnapshot
	if db.PlayerStatsDB != nil {
		var snapshot model.PlayerStatSnapshot
		err := db.PlayerStatsDB.Order("timestamp DESC").First(&snapshot).Error
		if err == nil {
			lastSnapshot = &snapshot
		} else if !errors.Is(err, gorm.ErrRecordNotFound) {
			FailWithError(c, http.StatusInternalServerError, "查询最近采集状态失败: %v", err)
			return
		}
	}

	now := time.Now()
	c.JSON(http.StatusOK, gin.H{
		"list_min_date":    now.Add(-playerStatsRetention).Format(time.DateOnly),
		"list_max_date":    now.Format(time.DateOnly),
		"enabled":          logic.IsPlayerStatsEnabled(),
		"interval_minutes": playerStatsIntervalMinutes,
		"retention_days":   playerStatsRetentionDays,
		"last_snapshot":    lastSnapshot,
	})
}

func SetPlayerStatsConfig(c *gin.Context) {
	if !requirePlayerStatsAdmin(c) {
		return
	}

	var req struct {
		Enable bool `json:"enable"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		FailWithError(c, http.StatusBadRequest, "参数错误")
		return
	}

	detail := "关闭玩家在线统计"
	if req.Enable {
		detail = "开启玩家在线统计"
	}
	defer LogOp(c, detail)()
	if err := logic.SetPlayerStatsEnable(req.Enable); err != nil {
		FailWithError(c, http.StatusInternalServerError, "保存配置失败: %v", err)
		return
	}

	if req.Enable {
		go collectPlayerStats()
	}

	c.JSON(http.StatusOK, gin.H{"status": "ok"})
}

func GetPlayerStatsHourly(c *gin.Context) {
	if !requirePlayerStatsAdmin(c) {
		return
	}
	if db.PlayerStatsDB == nil {
		FailWithError(c, http.StatusBadRequest, "玩家统计数据库未初始化")
		return
	}

	start, end, ok := parsePlayerStatsRange(c)
	if !ok {
		return
	}

	if c.PostForm("bucket") == "day" {
		results, err := queryPlayerStatsDailyTrend(start, end)
		if err != nil {
			FailWithError(c, http.StatusInternalServerError, "查询每日统计失败: %v", err)
			return
		}
		c.JSON(http.StatusOK, results)
		return
	}

	var results []PlayerStatsTrendResult
	err := db.PlayerStatsDB.Raw(`
		SELECT
			CAST(timestamp / 3600 AS INTEGER) * 3600 AS bucket_time,
			ROUND(AVG(CASE WHEN server_online = 1 AND collect_ok = 1 THEN player_count END), 2) AS avg_players,
			MAX(CASE WHEN server_online = 1 AND collect_ok = 1 THEN player_count END) AS peak_players,
			SUM(CASE WHEN server_online = 0 OR collect_ok = 0 THEN 1 ELSE 0 END) AS offline_samples,
			COUNT(*) AS sample_count
		FROM player_stat_snapshots
		WHERE timestamp >= ? AND timestamp <= ?
		GROUP BY bucket_time
		ORDER BY bucket_time ASC
	`, start, end).Scan(&results).Error
	if err != nil {
		FailWithError(c, http.StatusInternalServerError, "查询小时统计失败: %v", err)
		return
	}

	type UniqueResult struct {
		BucketTime    int64 `gorm:"column:bucket_time"`
		UniquePlayers int64 `gorm:"column:unique_players"`
	}
	var uniqueResults []UniqueResult
	err = db.PlayerStatsDB.Raw(`
		SELECT
			CAST(timestamp / 3600 AS INTEGER) * 3600 AS bucket_time,
			COUNT(DISTINCT steam_id) AS unique_players
		FROM player_stat_players
		WHERE timestamp >= ? AND timestamp <= ? AND steam_id <> ''
		GROUP BY bucket_time
	`, start, end).Scan(&uniqueResults).Error
	if err != nil {
		FailWithError(c, http.StatusInternalServerError, "查询独立玩家数失败: %v", err)
		return
	}

	uniqueByBucket := make(map[int64]int64, len(uniqueResults))
	for _, item := range uniqueResults {
		uniqueByBucket[item.BucketTime] = item.UniquePlayers
	}
	for i := range results {
		results[i].UniquePlayers = uniqueByBucket[results[i].BucketTime]
	}

	c.JSON(http.StatusOK, results)
}

type playerStatsDailyAgg struct {
	sumPlayers     int
	onlineSamples  int64
	peakPlayers    int
	hasPeak        bool
	offlineSamples int64
	sampleCount    int64
}

func queryPlayerStatsDailyTrend(start, end int64) ([]PlayerStatsTrendResult, error) {
	var snapshots []model.PlayerStatSnapshot
	if err := db.PlayerStatsDB.
		Where("timestamp >= ? AND timestamp <= ?", start, end).
		Order("timestamp ASC").
		Find(&snapshots).Error; err != nil {
		return nil, err
	}

	aggByDay := make(map[int64]*playerStatsDailyAgg)
	dayOrder := make([]int64, 0)
	for _, snapshot := range snapshots {
		bucket := localDayStart(snapshot.Timestamp)
		agg, exists := aggByDay[bucket]
		if !exists {
			agg = &playerStatsDailyAgg{}
			aggByDay[bucket] = agg
			dayOrder = append(dayOrder, bucket)
		}

		agg.sampleCount++
		if !snapshot.ServerOnline || !snapshot.CollectOK {
			agg.offlineSamples++
			continue
		}

		agg.sumPlayers += snapshot.PlayerCount
		agg.onlineSamples++
		if !agg.hasPeak || snapshot.PlayerCount > agg.peakPlayers {
			agg.peakPlayers = snapshot.PlayerCount
			agg.hasPeak = true
		}
	}

	type PlayerUnique struct {
		Timestamp int64
		SteamID   string
	}
	var players []PlayerUnique
	if err := db.PlayerStatsDB.Model(&model.PlayerStatPlayer{}).
		Select("timestamp, steam_id").
		Where("timestamp >= ? AND timestamp <= ? AND steam_id <> ''", start, end).
		Scan(&players).Error; err != nil {
		return nil, err
	}

	uniqueByDay := make(map[int64]map[string]struct{})
	for _, player := range players {
		bucket := localDayStart(player.Timestamp)
		if _, exists := uniqueByDay[bucket]; !exists {
			uniqueByDay[bucket] = make(map[string]struct{})
		}
		uniqueByDay[bucket][player.SteamID] = struct{}{}
	}

	results := make([]PlayerStatsTrendResult, 0, len(dayOrder))
	for _, bucket := range dayOrder {
		agg := aggByDay[bucket]
		result := PlayerStatsTrendResult{
			BucketTime:     bucket,
			UniquePlayers:  int64(len(uniqueByDay[bucket])),
			OfflineSamples: agg.offlineSamples,
			SampleCount:    agg.sampleCount,
		}
		if agg.onlineSamples > 0 {
			avg := toFixed(float64(agg.sumPlayers)/float64(agg.onlineSamples), 2)
			peak := agg.peakPlayers
			result.AvgPlayers = &avg
			result.PeakPlayers = &peak
		}
		results = append(results, result)
	}

	return results, nil
}

func localDayStart(timestamp int64) int64 {
	t := time.Unix(timestamp, 0).In(time.Local)
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, t.Location()).Unix()
}

type playerListItem struct {
	SteamID          string `json:"steam_id"`
	Name             string `json:"name"`
	Location         string `json:"location"`
	IP               string `json:"ip"`
	LastSeen         int64  `json:"last_seen"`
	LastSeenLocal    string `json:"last_seen_local,omitempty" gorm:"-"`
	EstimatedMinutes int64  `json:"estimated_minutes"`
	Rank             int64  `json:"rank"`
}

// date is a civil date parsed at UTC midnight. Check each local offset near
// that date to find its first instant even if the clocks skip or repeat 00:00.
func playerListDayStart(date time.Time) int64 {
	period := date.Add(-24 * time.Hour).In(time.Local)
	for {
		_, offset := period.Zone()
		midnight := date.Unix() - int64(offset)
		_, next := period.ZoneBounds()
		if next.IsZero() || midnight < next.Unix() {
			return max(period.Unix(), midnight)
		}
		period = next
	}
}

// Sample timestamps are stored as whole Unix seconds. endExclusive includes
// the current second while excluding the day after the last selected date.
func playerListRange(c *gin.Context, now time.Time) (start, endExclusive int64, err error) {
	now = now.In(time.Local)
	cutoff := now.Add(-playerStatsRetention)
	start, endExclusive = cutoff.Unix(), now.Unix()+1
	from, hasFrom := c.GetPostForm("start_date")
	to, hasTo := c.GetPostForm("end_date")
	if !hasFrom && !hasTo {
		// Older clients send a Unix timestamp instead of calendar dates.
		if previous, err := strconv.ParseInt(c.PostForm("start"), 10, 64); err == nil && previous > start {
			start = previous
		}
		return start, endExclusive, nil
	}
	if !hasFrom || !hasTo || from == "" || to == "" {
		return 0, 0, errors.New("请同时提供开始日期和结束日期")
	}
	first, err := time.Parse(time.DateOnly, from)
	if err != nil {
		return 0, 0, errors.New("开始日期格式无效，请使用 YYYY-MM-DD")
	}
	last, err := time.Parse(time.DateOnly, to)
	if err != nil {
		return 0, 0, errors.New("结束日期格式无效，请使用 YYYY-MM-DD")
	}
	if last.Before(first) {
		return 0, 0, errors.New("开始日期不能晚于结束日期")
	}
	if from < cutoff.Format(time.DateOnly) || to > now.Format(time.DateOnly) {
		return 0, 0, errors.New("日期超出玩家统计保留范围")
	}
	return max(start, playerListDayStart(first)), min(endExclusive, playerListDayStart(last.AddDate(0, 0, 1))), nil
}

func SearchPlayerStatsPlayers(c *gin.Context) {
	if !requirePlayerStatsAdmin(c) {
		return
	}
	if db.PlayerStatsDB == nil {
		FailWithError(c, http.StatusBadRequest, "玩家统计数据库未初始化")
		return
	}
	start, end, err := playerListRange(c, time.Now())
	if err != nil {
		FailWithError(c, http.StatusBadRequest, "%v", err)
		return
	}

	pageText, paginated := c.GetPostForm("page")
	sizeText, hasSize := c.GetPostForm("page_size")
	page, size := int64(1), int64(50) // Legacy array requests return up to 50 players.
	if paginated {
		page, err = strconv.ParseInt(pageText, 10, 64)
		if err != nil || page < 1 {
			FailWithError(c, http.StatusBadRequest, "页码必须是正整数")
			return
		}
		size = 10
	}
	if hasSize {
		size, err = strconv.ParseInt(sizeText, 10, 64)
		if !paginated || err != nil || size < 1 || size > 50 {
			FailWithError(c, http.StatusBadRequest, "请提供页码，每页数量应在 1 到 50 之间")
			return
		}
	}

	keyword := strings.TrimSpace(c.PostForm("keyword"))
	like := "%" + keyword + "%"
	items := make([]playerListItem, 0)
	var total int64
	err = db.PlayerStatsDB.Transaction(func(tx *gorm.DB) error {
		if paginated {
			players := tx.Model(&model.PlayerStatPlayer{}).Where("timestamp >= ? AND timestamp < ? AND steam_id <> ''", start, end)
			if keyword != "" {
				players = players.Where("(steam_id LIKE ? OR name LIKE ?)", like, like)
			}
			if err := players.Distinct("steam_id").Count(&total).Error; err != nil {
				return err
			}
			// Check the page before multiplying so even very large page numbers
			// return an empty page without overflowing the SQL offset.
			if total == 0 || page-1 > (total-1)/size {
				return nil
			}
		}
		return tx.Raw(`
			WITH totals AS (
				SELECT steam_id, COUNT(*) AS samples, MAX(timestamp) AS last_seen,
				       MAX(CASE WHEN ? = '' OR steam_id LIKE ? OR name LIKE ? THEN 1 ELSE 0 END) AS matched
				FROM player_stat_players
				WHERE timestamp >= ? AND timestamp < ? AND steam_id <> ''
				GROUP BY steam_id
			), ranked AS (
				SELECT *, ROW_NUMBER() OVER (ORDER BY samples DESC, last_seen DESC, steam_id ASC) AS rank
				FROM totals
			), page AS (
				SELECT * FROM ranked WHERE matched = 1 ORDER BY rank LIMIT ? OFFSET ?
			)
			SELECT page.steam_id, latest.name, latest.location, latest.ip, page.last_seen,
			       page.samples * ? AS estimated_minutes, page.rank
			FROM page
			JOIN player_stat_players AS latest ON latest.id = (
				SELECT MAX(id) FROM player_stat_players
				WHERE steam_id = page.steam_id AND timestamp = page.last_seen
			)
			ORDER BY page.rank
		`, keyword, like, like, start, end, size, (page-1)*size, playerStatsIntervalMinutes).Scan(&items).Error
	})
	if err != nil {
		FailWithError(c, http.StatusInternalServerError, "搜索玩家失败: %v", err)
		return
	}
	if paginated {
		for i := range items {
			items[i].LastSeenLocal = time.Unix(items[i].LastSeen, 0).In(time.Local).Format(time.DateTime)
		}
		c.JSON(http.StatusOK, gin.H{"items": items, "total": total})
		return
	}
	c.JSON(http.StatusOK, items)
}

func GetPlayerStatsPlayerDays(c *gin.Context) {
	if !requirePlayerStatsAdmin(c) {
		return
	}
	if db.PlayerStatsDB == nil {
		FailWithError(c, http.StatusBadRequest, "玩家统计数据库未初始化")
		return
	}

	steamID := strings.TrimSpace(c.PostForm("steam_id"))
	if steamID == "" {
		FailWithError(c, http.StatusBadRequest, "SteamID不能为空")
		return
	}

	start, end, ok := parsePlayerStatsRange(c)
	if !ok {
		return
	}

	var samples []model.PlayerStatPlayer
	err := db.PlayerStatsDB.
		Where("steam_id = ? AND timestamp >= ? AND timestamp <= ?", steamID, start, end).
		Order("timestamp ASC").
		Find(&samples).Error
	if err != nil {
		FailWithError(c, http.StatusInternalServerError, "查询玩家在线日期失败: %v", err)
		return
	}

	type DayResult struct {
		Date          string `json:"date"`
		OnlineMinutes int    `json:"online_minutes"`
		Samples       int    `json:"samples"`
		FirstSeen     int64  `json:"first_seen"`
		LastSeen      int64  `json:"last_seen"`
	}
	type NameAliasResult struct {
		Name             string `json:"name"`
		Samples          int    `json:"samples"`
		EstimatedMinutes int    `json:"estimated_minutes"`
		FirstSeen        int64  `json:"first_seen"`
		LastSeen         int64  `json:"last_seen"`
	}

	dayMap := make(map[string]*DayResult)
	dayOrder := make([]string, 0)
	aliasMap := make(map[string]*NameAliasResult)
	for _, sample := range samples {
		date := time.Unix(sample.Timestamp, 0).Format("2006-01-02")
		day, exists := dayMap[date]
		if !exists {
			day = &DayResult{Date: date, FirstSeen: sample.Timestamp}
			dayMap[date] = day
			dayOrder = append(dayOrder, date)
		}
		day.Samples++
		day.OnlineMinutes += playerStatsIntervalMinutes
		day.LastSeen = sample.Timestamp

		name := strings.TrimSpace(sample.Name)
		if name == "" {
			name = "Unknown"
		}
		alias, exists := aliasMap[name]
		if !exists {
			alias = &NameAliasResult{Name: name, FirstSeen: sample.Timestamp}
			aliasMap[name] = alias
		}
		alias.Samples++
		alias.EstimatedMinutes += playerStatsIntervalMinutes
		alias.LastSeen = sample.Timestamp
	}

	days := make([]DayResult, 0, len(dayOrder))
	for _, date := range dayOrder {
		days = append(days, *dayMap[date])
	}
	aliases := make([]NameAliasResult, 0, len(aliasMap))
	for _, alias := range aliasMap {
		aliases = append(aliases, *alias)
	}
	sort.Slice(aliases, func(i, j int) bool {
		return aliases[i].LastSeen > aliases[j].LastSeen
	})

	var latest model.PlayerStatPlayer
	err = db.PlayerStatsDB.Where("steam_id = ?", steamID).Order("timestamp DESC").First(&latest).Error
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		FailWithError(c, http.StatusInternalServerError, "查询玩家信息失败: %v", err)
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"steam_id": steamID,
		"player":   latest,
		"days":     days,
		"aliases":  aliases,
	})
}

func parsePlayerStatsRange(c *gin.Context) (int64, int64, bool) {
	end := time.Now().Unix()
	start := end - int64(playerStatsRetentionDays*24*3600)

	if startStr := c.PostForm("start"); startStr != "" {
		parsed, err := strconv.ParseInt(startStr, 10, 64)
		if err != nil || parsed <= 0 {
			FailWithError(c, http.StatusBadRequest, "无效的开始时间")
			return 0, 0, false
		}
		start = parsed
	}
	if endStr := c.PostForm("end"); endStr != "" {
		parsed, err := strconv.ParseInt(endStr, 10, 64)
		if err != nil || parsed <= 0 {
			FailWithError(c, http.StatusBadRequest, "无效的结束时间")
			return 0, 0, false
		}
		end = parsed
	}
	if start >= end {
		FailWithError(c, http.StatusBadRequest, "开始时间必须早于结束时间")
		return 0, 0, false
	}

	retentionStart := time.Now().Add(-playerStatsRetentionDays * 24 * time.Hour).Unix()
	if start < retentionStart {
		start = retentionStart
	}

	return start, end, true
}
