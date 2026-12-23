package scraper

import (
	"regexp"
	"strconv"
	"strings"

	"github.com/OpenListTeam/OpenList/v4/internal/model"
)

// tmdbIDInNameRe 匹配文件夹/文件名中常见的 TMDB ID 标注格式：
// {tmdb-123}、(TMDB-123)、[tmdbid=123]、{tmdbid=123}、[tmdb-123] 等。
var tmdbIDInNameRe = regexp.MustCompile(`(?i)[\{\(\[]\s*tmdb(?:id)?\s*[-=_:]?\s*(\d+)\s*[\}\)\]]`)

// ParseTMDBIDFromName 从单个名称片段解析 TMDB ID，返回 ID 与去掉 ID 标注后的标题。
func ParseTMDBIDFromName(name string) (int, string, bool) {
	loc := tmdbIDInNameRe.FindStringSubmatchIndex(name)
	if loc == nil {
		return 0, name, false
	}
	id, err := strconv.Atoi(name[loc[2]:loc[3]])
	if err != nil || id <= 0 {
		return 0, name, false
	}
	cleaned := strings.TrimSpace(name[:loc[0]] + name[loc[1]:])
	cleaned = strings.TrimRight(cleaned, " -_·")
	return id, strings.TrimSpace(cleaned), true
}

// ApplyTMDBIDFromItemName 从条目文件名/文件夹路径解析 {tmdb-id} 等标注：
// 优先文件名，其次从近到远的父目录片段。仅在 ExternalID 为空时写入，
// 并把 ScrapedName 中的 ID 后缀去掉。返回是否命中。零存储请求。
func ApplyTMDBIDFromItemName(item *model.MediaItem) bool {
	if item == nil || item.ExternalID != "" {
		return false
	}
	candidates := []string{item.FileName}
	if item.FolderPath != "" {
		segs := strings.Split(strings.Trim(item.FolderPath, "/"), "/")
		for i := len(segs) - 1; i >= 0; i-- {
			candidates = append(candidates, segs[i])
		}
	}
	for _, cand := range candidates {
		id, _, ok := ParseTMDBIDFromName(cand)
		if !ok {
			continue
		}
		item.ExternalID = "tmdb:" + strconv.Itoa(id)
		if _, cleaned, ok2 := ParseTMDBIDFromName(item.ScrapedName); ok2 && cleaned != "" {
			item.ScrapedName = cleaned
		}
		return true
	}
	return false
}
