package handles

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/OpenListTeam/OpenList/v4/internal/db"
	"github.com/OpenListTeam/OpenList/v4/internal/model"
	"github.com/gin-gonic/gin"
	log "github.com/sirupsen/logrus"
	"gorm.io/gorm"
)

// ==================== 播放会话 / 用户状态 ====================

type embyPlaybackBody struct {
	ItemId        string `json:"ItemId"`
	ItemID        string `json:"ItemID"`
	PositionTicks int64  `json:"PositionTicks"`
	PlayMethod    string `json:"PlayMethod"`
	EventName     string `json:"EventName"`
	MediaSourceId string `json:"MediaSourceId"`
}

func (b embyPlaybackBody) itemID() string {
	if b.ItemId != "" {
		return b.ItemId
	}
	return b.ItemID
}

func embySessionPlaying(c *gin.Context, user *model.User, action string) {
	var body embyPlaybackBody
	_ = c.ShouldBindJSON(&body)
	if action == "ping" {
		c.Status(204)
		return
	}
	id := body.itemID()
	if id == "" {
		id = c.Query("ItemId")
	}
	if id == "" {
		c.Status(204)
		return
	}
	stopped := action == "stopped" || action == "stop"
	lib := loadEmbyLibrary(user)
	target, ok := lib.playTarget(id)
	if !ok {
		c.Status(204)
		return
	}
	position := body.PositionTicks
	if position == 0 {
		if v, err := strconv.ParseInt(c.DefaultQuery("PositionTicks", "0"), 10, 64); err == nil {
			position = v
		}
	}
	played := false
	if stopped && target.Duration > 0 {
		ratio := float64(position) / float64(embyTicks(target.Duration))
		played = ratio >= 0.9
	}
	if err := applyProgress(user, target, position, played); err != nil {
		embyUserDataError(c, err)
		return
	}
	c.Status(204)
}

func embySaveProgress(c *gin.Context, user *model.User, id string, start bool) {
	var body embyPlaybackBody
	_ = c.ShouldBindJSON(&body)
	lib := loadEmbyLibrary(user)
	target, ok := lib.playTarget(id)
	if !ok {
		c.Status(204)
		return
	}
	position := body.PositionTicks
	if position == 0 {
		position, _ = strconv.ParseInt(c.DefaultQuery("PositionTicks", "0"), 10, 64)
	}
	played := false
	stopped := c.Request.Method == "DELETE"
	if stopped && target.Duration > 0 {
		played = float64(position)/float64(embyTicks(target.Duration)) >= 0.9
	}
	if err := applyProgress(user, target, position, played); err != nil {
		embyUserDataError(c, err)
		return
	}
	c.Status(204)
}

func embyUserDataError(c *gin.Context, err error) {
	log.Errorf("Emby 用户数据持久化失败: %v", err)
	c.Status(http.StatusInternalServerError)
}

func loadEmbyUserData(user *model.User, target *embyPlayTarget) (*model.MediaUserData, error) {
	d, err := db.GetMediaUserData(user.ID, target.ItemID, target.EpisodeNo)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return &model.MediaUserData{UserID: user.ID, ItemID: target.ItemID, EpisodeIndex: target.EpisodeNo}, nil
	}
	return d, err
}

func saveEmbyUserData(user *model.User, d *model.MediaUserData) error {
	if err := db.SaveMediaUserData(d); err != nil {
		return err
	}
	refreshEmbySnapshotUserData(user, d)
	return nil
}

func applyProgress(user *model.User, target *embyPlayTarget, position int64, played bool) error {
	if user == nil || target == nil {
		return nil
	}
	d, err := loadEmbyUserData(user, target)
	if err != nil {
		return err
	}
	d.PositionTicks = position
	if played {
		d.Played = true
		d.PositionTicks = 0
		d.PlayCount++
	}
	now := time.Now()
	d.LastPlayedAt = &now
	return saveEmbyUserData(user, d)
}

func embySetPlayed(c *gin.Context, user *model.User, id string, played bool) {
	lib := loadEmbyLibrary(user)
	id = lib.origID(id)
	target, ok := lib.playTarget(id)
	if !ok {
		// 剧集/季整体标记
		if strings.HasPrefix(id, "sr-") || strings.HasPrefix(id, "sn-") {
			embyMarkContainerPlayed(c, user, lib, id, played)
			return
		}
		embyNotFound(c)
		return
	}
	d, err := loadEmbyUserData(user, target)
	if err != nil {
		embyUserDataError(c, err)
		return
	}
	d.Played = played
	if played {
		d.PositionTicks = 0
		d.PlayCount++
	} else {
		d.PlayCount = 0
	}
	now := time.Now()
	d.LastPlayedAt = &now
	if err := saveEmbyUserData(user, d); err != nil {
		embyUserDataError(c, err)
		return
	}
	c.JSON(200, gin.H{
		"PlaybackPositionTicks": d.PositionTicks,
		"PlayCount":             d.PlayCount,
		"Played":                d.Played,
		"IsFavorite":            d.IsFavorite,
	})
}

func embyMarkContainerPlayed(c *gin.Context, user *model.User, lib *embyLibrary, id string, played bool) {
	var targets []*embyPlayTarget
	if strings.HasPrefix(id, "sr-") {
		key := strings.TrimPrefix(id, "sr-")
		for _, ep := range lib.episodesOf(key, 0) {
			if t, ok := lib.playTarget(ep.ID); ok {
				targets = append(targets, t)
			}
		}
	} else {
		rest := strings.TrimPrefix(id, "sn-")
		idx := strings.LastIndex(rest, "-")
		if idx > 0 {
			key := rest[:idx]
			season, _ := strconv.Atoi(rest[idx+1:])
			for _, ep := range lib.episodesOf(key, season) {
				if t, ok := lib.playTarget(ep.ID); ok {
					targets = append(targets, t)
				}
			}
		}
	}
	for _, t := range targets {
		d, err := loadEmbyUserData(user, t)
		if err != nil {
			embyUserDataError(c, err)
			return
		}
		d.Played = played
		d.PositionTicks = 0
		if !played {
			d.PlayCount = 0
		}
		if err := saveEmbyUserData(user, d); err != nil {
			embyUserDataError(c, err)
			return
		}
	}
	c.Status(204)
}

func embySetFavorite(c *gin.Context, user *model.User, id string, fav bool) {
	lib := loadEmbyLibrary(user)
	target, ok := lib.playTarget(id)
	if !ok {
		embyNotFound(c)
		return
	}
	d, err := loadEmbyUserData(user, target)
	if err != nil {
		embyUserDataError(c, err)
		return
	}
	d.IsFavorite = fav
	if err := saveEmbyUserData(user, d); err != nil {
		embyUserDataError(c, err)
		return
	}
	c.JSON(200, gin.H{
		"PlaybackPositionTicks": d.PositionTicks,
		"PlayCount":             d.PlayCount,
		"Played":                d.Played,
		"IsFavorite":            d.IsFavorite,
	})
}

// embyUpdateUserData 部分更新用户状态
func embyUpdateUserData(c *gin.Context, user *model.User, id string) {
	lib := loadEmbyLibrary(user)
	target, ok := lib.playTarget(id)
	if !ok {
		embyNotFound(c)
		return
	}
	var body map[string]any
	_ = c.ShouldBindJSON(&body)
	d, err := loadEmbyUserData(user, target)
	if err != nil {
		embyUserDataError(c, err)
		return
	}
	if v, ok := body["Played"].(bool); ok {
		d.Played = v
		if v {
			d.PositionTicks = 0
		}
	}
	if v, ok := body["IsFavorite"].(bool); ok {
		d.IsFavorite = v
	}
	if v, ok := body["PlaybackPositionTicks"].(float64); ok {
		d.PositionTicks = int64(v)
	}
	if v, ok := body["PlayCount"].(float64); ok {
		d.PlayCount = int(v)
	}
	if err := saveEmbyUserData(user, d); err != nil {
		embyUserDataError(c, err)
		return
	}
	c.JSON(200, gin.H{
		"PlaybackPositionTicks": d.PositionTicks,
		"PlayCount":             d.PlayCount,
		"Played":                d.Played,
		"IsFavorite":            d.IsFavorite,
	})
}
