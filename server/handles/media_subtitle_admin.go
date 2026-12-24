package handles

import (
	"encoding/base64"
	"fmt"
	stdpath "path"
	"strconv"
	"strings"
	"time"

	"github.com/OpenListTeam/OpenList/v4/internal/db"
	"github.com/OpenListTeam/OpenList/v4/internal/model"
	"github.com/OpenListTeam/OpenList/v4/server/common"
	"github.com/gin-gonic/gin"
)

// maxSubtitleUploadBytes 字幕本体上限 8 MiB；超限时直接拒绝，避免把巨型文件写进库。
const maxSubtitleUploadBytes = 8 << 20

// subtitleStateValues 是允许持久化的探测状态枚举。
var subtitleStateValues = map[string]bool{
	"unknown": true, "embedded": true, "external": true, "none": true,
}

type mediaSubtitleUploadReq struct {
	VideoPath     string `json:"video_path"`
	FileName      string `json:"file_name"`
	Language      string `json:"language"`
	Source        string `json:"source"`
	ContentBase64 string `json:"content_base64"`
}

// UploadMediaSubtitle 管理员接口：把客户端上传的字幕写入服务端仓库。
// 仓库按视频路径归组，因此同一语言+扩展名再次上传即覆盖旧版本。
func UploadMediaSubtitle(c *gin.Context) {
	var req mediaSubtitleUploadReq
	if err := c.ShouldBindJSON(&req); err != nil {
		common.ErrorResp(c, fmt.Errorf("invalid request: %w", err), 400)
		return
	}
	videoPath := strings.TrimSpace(req.VideoPath)
	if videoPath == "" {
		common.ErrorResp(c, fmt.Errorf("video_path is required"), 400)
		return
	}
	fileName := strings.TrimSpace(req.FileName)
	ext := strings.ToLower(strings.TrimPrefix(stdpath.Ext(fileName), "."))
	if ext == "" || !externalSubtitleExts[ext] {
		common.ErrorResp(c, fmt.Errorf("invalid subtitle extension, file_name is required"), 400)
		return
	}
	if len(req.ContentBase64) > base64.StdEncoding.EncodedLen(maxSubtitleUploadBytes) {
		common.ErrorResp(c, fmt.Errorf("subtitle size must be between 1 byte and 8 MiB"), 400)
		return
	}
	content, err := base64.StdEncoding.DecodeString(req.ContentBase64)
	if err != nil {
		common.ErrorResp(c, fmt.Errorf("content_base64 is invalid"), 400)
		return
	}
	if len(content) == 0 || len(content) > maxSubtitleUploadBytes {
		common.ErrorResp(c, fmt.Errorf("subtitle size must be between 1 byte and 8 MiB"), 400)
		return
	}
	language := ""
	if raw := strings.TrimSpace(req.Language); raw != "" {
		language = subtitleLangNormalized(raw)
	}
	if language == "" {
		// 文件名形如 x.zh.ass / x.简体.ass：去掉视频名部分后解析语言标记。
		suffix := strings.TrimSuffix(fileName, stdpath.Ext(fileName))
		language = parseSubtitleLanguage(suffix)
	}
	if language == "" {
		language = "und"
	}
	source := strings.TrimSpace(req.Source)
	if len(source) > 64 {
		source = source[:64]
	}
	sub := &model.MediaSubtitle{
		PathHash:  model.SubtitlePathHash(videoPath),
		VideoPath: videoPath,
		FileName:  fileName,
		Ext:       ext,
		Language:  language,
		Source:    source,
		Content:   content,
		Size:      int64(len(content)),
	}
	if err := db.UpsertMediaSubtitle(sub); err != nil {
		common.ErrorResp(c, fmt.Errorf("failed to save subtitle: %w", err), 500)
		return
	}
	err = db.UpsertMediaSubtitleState(&model.MediaSubtitleState{
		PathHash:  sub.PathHash,
		VideoPath: videoPath,
		State:     "external",
		Source:    "warehouse",
		CheckedAt: time.Now(),
	})
	if err != nil {
		common.ErrorResp(c, fmt.Errorf("subtitle saved but status update failed: %w", err), 500)
		return
	}
	common.SuccessResp(c, gin.H{
		"path_hash": sub.PathHash,
		"language":  sub.Language,
		"ext":       sub.Ext,
		"size":      sub.Size,
	})
}

// DeleteMediaSubtitle 管理员接口：删除某视频的指定语言/扩展名字幕。
func DeleteMediaSubtitle(c *gin.Context) {
	var req struct {
		VideoPath string `json:"video_path"`
		Language  string `json:"language"`
		Ext       string `json:"ext"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		common.ErrorResp(c, fmt.Errorf("invalid request: %w", err), 400)
		return
	}
	videoPath := strings.TrimSpace(req.VideoPath)
	if videoPath == "" {
		common.ErrorResp(c, fmt.Errorf("video_path is required"), 400)
		return
	}
	language := strings.TrimSpace(req.Language)
	if language == "" {
		common.ErrorResp(c, fmt.Errorf("language is required"), 400)
		return
	}
	ext := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(req.Ext, ".")))
	if ext == "" || !externalSubtitleExts[ext] {
		common.ErrorResp(c, fmt.Errorf("invalid subtitle extension"), 400)
		return
	}
	if err := db.DeleteMediaSubtitle(videoPath, language, ext); err != nil {
		common.ErrorResp(c, fmt.Errorf("failed to delete subtitle: %w", err), 500)
		return
	}
	common.SuccessResp(c, gin.H{"deleted": true})
}

// ListMediaSubtitles 管理员接口：列出某视频的仓库字幕元数据（不含正文）。
func ListMediaSubtitles(c *gin.Context) {
	videoPath := strings.TrimSpace(c.Query("video_path"))
	if videoPath == "" {
		common.ErrorResp(c, fmt.Errorf("video_path is required"), 400)
		return
	}
	subs, err := db.ListMediaSubtitleMetaByPath(videoPath)
	if err != nil {
		common.ErrorResp(c, fmt.Errorf("failed to list subtitles: %w", err), 500)
		return
	}
	if subs == nil {
		subs = []model.MediaSubtitle{}
	}
	common.SuccessResp(c, subs)
}

// UpdateMediaSubtitleState 管理员接口：手动写入/修正探测状态。
func UpdateMediaSubtitleState(c *gin.Context) {
	var req struct {
		VideoPath string `json:"video_path"`
		State     string `json:"state"`
		Source    string `json:"source"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		common.ErrorResp(c, fmt.Errorf("invalid request: %w", err), 400)
		return
	}
	videoPath := strings.TrimSpace(req.VideoPath)
	if videoPath == "" {
		common.ErrorResp(c, fmt.Errorf("video_path is required"), 400)
		return
	}
	state := strings.ToLower(strings.TrimSpace(req.State))
	if !subtitleStateValues[state] {
		common.ErrorResp(c, fmt.Errorf("invalid state, want one of unknown/embedded/external/none"), 400)
		return
	}
	source := strings.TrimSpace(req.Source)
	if len(source) > 64 {
		source = source[:64]
	}
	if err := db.UpsertMediaSubtitleState(&model.MediaSubtitleState{
		PathHash:  model.SubtitlePathHash(videoPath),
		VideoPath: videoPath,
		State:     state,
		Source:    source,
		CheckedAt: time.Now(),
	}); err != nil {
		common.ErrorResp(c, fmt.Errorf("failed to save subtitle state: %w", err), 500)
		return
	}
	common.SuccessResp(c, gin.H{"path_hash": model.SubtitlePathHash(videoPath), "state": state, "source": source})
}

// ListMediaSubtitleStates 管理员接口：分页列出字幕状态，可按状态过滤。
func ListMediaSubtitleStates(c *gin.Context) {
	state := strings.TrimSpace(c.Query("state"))
	if state != "" && !subtitleStateValues[strings.ToLower(state)] {
		common.ErrorResp(c, fmt.Errorf("invalid state filter"), 400)
		return
	}
	limit, _ := strconv.Atoi(c.Query("limit"))
	offset, _ := strconv.Atoi(c.Query("offset"))
	if offset < 0 {
		offset = 0
	}
	list, total, err := db.ListMediaSubtitleStates(state, limit, offset)
	if err != nil {
		common.ErrorResp(c, fmt.Errorf("failed to list subtitle states: %w", err), 500)
		return
	}
	if list == nil {
		list = []model.MediaSubtitleState{}
	}
	common.SuccessResp(c, gin.H{"total": total, "list": list})
}
