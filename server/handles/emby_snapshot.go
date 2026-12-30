package handles

import (
	"compress/gzip"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/OpenListTeam/OpenList/v4/internal/db"
	"github.com/OpenListTeam/OpenList/v4/internal/model"
	"github.com/gin-gonic/gin"
	log "github.com/sirupsen/logrus"
	"gorm.io/gorm"
)

// Emby 媒体库快照缓存。
//
// 快照复用媒体条目、剧集索引、多版本分组、ID 反查表和子项列表，
// 避免并发浏览请求反复加载全库。过滤、排序和分页在请求时执行。
//
// 失效：条目总数+最大 updated_at 指纹节流检查（扫描/刮削/编辑/删除
// 都会改变），扫描路径与媒体开关一并进指纹；用户数据（进度/收藏）
// 写入时刷新用户数据并清除子项缓存；TTL 兜底。快照按用户可见范围隔离
// （用户 ID+base_path+角色），不把一个用户的可见结果给另一个用户。
// 快照构建 singleflight：同一用户范围只构建一份，其余请求等待复用。
const (
	embySnapshotTTL        = 5 * time.Minute
	embySnapshotVersionGap = 2 * time.Second
	embySnapshotMaxScopes  = 16
	embyGzipMinBytes       = 1024
)

type embySnapshotEntry struct {
	lib     *embyLibrary
	builtAt time.Time
}

type embySnapshotBuild struct {
	done chan struct{}
	lib  *embyLibrary
}

type embySnapshotState struct {
	checkMu        sync.Mutex
	builds         map[string]*embySnapshotBuild
	generation     uint64
	mu             sync.Mutex
	entries        map[string]*embySnapshotEntry
	version        string
	versionChecked time.Time
	dbPtr          *gorm.DB
}

var embySnapshots = &embySnapshotState{entries: map[string]*embySnapshotEntry{}, builds: map[string]*embySnapshotBuild{}}

func embySnapshotScopeKey(user *model.User) string {
	if user == nil {
		return "anon"
	}
	return fmt.Sprintf("%d|%s|%d|%v", user.ID, user.BasePath, user.Role, user.Disabled)
}

// embySnapshotFingerprint 条目版本 + 扫描路径 + 媒体开关指纹。
// DB 指针一并入指纹：测试换库/重连时自动失效，不串数据。
func embySnapshotFingerprint() string {
	count, maxUpdate, err := db.MediaItemsVersion()
	if err != nil {
		return ""
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%p:%d:%s", db.GetDb(), count, maxUpdate)
	paths, err := db.ListMediaScanPaths("")
	if err != nil {
		return ""
	}
	for i := range paths {
		fmt.Fprintf(&b, "|%d:%s:%s:%s:%s:%s:%d:%s", paths[i].ID, paths[i].Path, paths[i].Name, paths[i].TypeTag,
			paths[i].LibraryName, paths[i].LibraryType, paths[i].LibrarySort, paths[i].LibraryCover)
	}
	enabled, err := enabledMediaTypes()
	if err != nil {
		return ""
	}
	for _, mt := range []model.MediaType{model.MediaTypeVideo, model.MediaTypeMusic} {
		fmt.Fprintf(&b, "|%s:%v", mt, enabled[mt])
	}
	return b.String()
}

func (s *embySnapshotState) invalidateLocked() {
	s.generation++
	s.entries = make(map[string]*embySnapshotEntry)
	s.builds = make(map[string]*embySnapshotBuild)
}

// 指纹查询单独串行化，不占用快照表锁。
func (s *embySnapshotState) checkVersion() {
	s.checkMu.Lock()
	defer s.checkMu.Unlock()
	s.mu.Lock()
	if ptr := db.GetDb(); ptr != s.dbPtr {
		s.invalidateLocked()
		s.dbPtr = ptr
		s.version = ""
		s.versionChecked = time.Time{}
	}
	generation := s.generation
	fresh := time.Since(s.versionChecked) < embySnapshotVersionGap
	s.mu.Unlock()
	if fresh {
		return
	}
	fp := embySnapshotFingerprint()
	s.mu.Lock()
	defer s.mu.Unlock()
	if generation != s.generation || fp == "" {
		return
	}
	if fp != s.version {
		s.invalidateLocked()
	}
	s.version = fp
	s.versionChecked = time.Now()
}

func (s *embySnapshotState) publishLocked(key string, lib *embyLibrary) {
	if s.entries[key] == nil && len(s.entries) >= embySnapshotMaxScopes {
		var oldest string
		for k, e := range s.entries {
			if oldest == "" || e.builtAt.Before(s.entries[oldest].builtAt) {
				oldest = k
			}
		}
		delete(s.entries, oldest)
	}
	s.entries[key] = &embySnapshotEntry{lib: lib, builtAt: time.Now()}
}

func loadEmbyLibraryCached(user *model.User) *embyLibrary {
	s := embySnapshots
	key := embySnapshotScopeKey(user)
	for {
		s.checkVersion()
		s.mu.Lock()
		if s.dbPtr != db.GetDb() {
			s.mu.Unlock()
			continue
		}
		if entry := s.entries[key]; entry != nil && time.Since(entry.builtAt) < embySnapshotTTL {
			s.mu.Unlock()
			return entry.lib
		}
		if build := s.builds[key]; build != nil {
			s.mu.Unlock()
			<-build.done
			if build.lib != nil {
				return build.lib
			}
			continue
		}
		build := &embySnapshotBuild{done: make(chan struct{})}
		s.builds[key] = build
		generation := s.generation
		s.mu.Unlock()

		lib, err := buildEmbyLibrary(user)
		if err == nil {
			lib.prebuildIndexes()
		}
		if err != nil {
			log.Errorf("Emby 媒体库快照构建失败: %v", err)
		}
		s.mu.Lock()
		// 失效或进度更新会撤销正在构建的快照，等待者也需重试。
		if generation == s.generation && s.builds[key] == build && s.dbPtr == db.GetDb() {
			delete(s.builds, key)
			build.lib = lib
			if err == nil {
				s.publishLocked(key, lib)
			}
		}
		close(build.done)
		s.mu.Unlock()
		if build.lib != nil {
			return build.lib
		}
		if err != nil {
			// Do not publish or reuse a partial build. Callers receive a minimal
			// empty library while the next request retries the failed query.
			return &embyLibrary{user: user, scanPathLibraries: map[uint]string{}, itemLibraries: map[uint]string{}, userData: map[[2]uint]*model.MediaUserData{}, ids: map[string]string{}}
		}
	}
}

// refreshEmbySnapshotUserData 用户数据写入后就地更新快照中的
// 该条目进度并清子项 DTO 缓存（DTO 内嵌 UserData）。
// 播放进度上报频繁，不能整快照失效重建。
func refreshEmbySnapshotUserData(user *model.User, d *model.MediaUserData) {
	if user == nil || d == nil {
		return
	}
	embySnapshots.mu.Lock()
	key := embySnapshotScopeKey(user)
	delete(embySnapshots.builds, key)
	entry, ok := embySnapshots.entries[key]
	embySnapshots.mu.Unlock()
	if !ok {
		return
	}
	lib := entry.lib
	lib.mu.Lock()
	cp := *d
	lib.userData[[2]uint{d.ItemID, uint(d.EpisodeIndex)}] = &cp
	lib.childrenCache = nil
	lib.mu.Unlock()
}

// prebuildIndexes 构建期一次性算好全部索引，避免请求期懒加载竞态与重复计算：
// 剧集/专辑/电影分组、每剧集列表、ID 反查、条目 ID 映射。
func (l *embyLibrary) prebuildIndexes() {
	l.videoByID = make(map[uint]*model.MediaItem, len(l.videos))
	for i := range l.videos {
		l.videoByID[l.videos[i].ID] = &l.videos[i]
	}
	l.musicByID = make(map[uint]*model.MediaItem, len(l.music))
	for i := range l.music {
		l.musicByID[l.music[i].ID] = &l.music[i]
	}
	series := l.seriesList()
	l.seriesByKeyMap = make(map[string]*embySeries, len(series))
	l.episodesCache = make(map[string][]*embyEpisode, len(series))
	for _, s := range series {
		l.seriesByKeyMap[s.Key] = s
		l.episodesCache[s.Key] = l.buildEpisodesOf(s)
	}
	albums := l.albums()
	l.albumByKeyMap = make(map[string]*embyAlbum, len(albums))
	for _, a := range albums {
		l.albumByKeyMap[a.Key] = a
	}
	l.movieGroups()
	l.registerIDs()
}

// buildEpisodesOf 只遍历该剧自己的条目（旧 episodesOf 每剧扫全库，
// registerIDs 对每剧调用一次形成 O(剧数×全库)）。
func (l *embyLibrary) buildEpisodesOf(s *embySeries) []*embyEpisode {
	return buildEmbyEpisodes(s.Items, s.Key, s.Name, 0)
}

// buildEmbyEpisodes shares episode numbering, season filtering, and ordering
// between indexed and fallback library paths.
func buildEmbyEpisodes(items []model.MediaItem, seriesKey, seriesName string, seasonFilter int) []*embyEpisode {
	var out []*embyEpisode
	for i := range items {
		it := &items[i]
		if it.IsFolder {
			for idx, ep := range parseEpisodeList(it) {
				num := ep.Index
				if num <= 0 {
					num = idx + 1
				}
				season := episodeSeasonOf(it, ep)
				if seasonFilter > 0 && season != seasonFilter {
					continue
				}
				out = append(out, &embyEpisode{ID: fmt.Sprintf("ep-%d-%d-%d", it.ID, season, num), Item: it, Episode: ep, Index: num, Season: season, SeriesKey: seriesKey, SeriesName: seriesName})
			}
			continue
		}
		season := it.Season
		if season <= 0 {
			season = 1
		}
		if seasonFilter > 0 && season != seasonFilter {
			continue
		}
		num := it.Episode
		if num <= 0 {
			num = 1
		}
		out = append(out, &embyEpisode{ID: fmt.Sprintf("ep-%d-%d-%d", it.ID, season, num), Item: it, Index: num, Season: season, SeriesKey: seriesKey, SeriesName: seriesName})
	}
	sortEpisodes(out)
	return out
}

// ==================== Fields 裁剪 ====================

// embyTrimFields 按客户端 Fields 参数裁剪列表 DTO 的重字段。
// Fields 缺失时保持原样（兼容不传 Fields 的客户端）；核心字段
// （Id/Name/Type/ImageTags/UserData/播放相关）永远保留，只裁
// Overview/Path/TagItems/GenreItems/Tags/Genres/ProviderIds 等
// 列表页通常不需要、体积占比大的可选字段。返回副本，不改快照 DTO。
func embyTrimFields(items []*embyItem, fieldsParam string) []*embyItem {
	fields := embySplitCSV(fieldsParam)
	if len(fields) == 0 {
		return items
	}
	want := func(name string) bool { return embyInList(fields, name) }
	out := make([]*embyItem, len(items))
	for i, it := range items {
		cp := *it
		if !want("Overview") {
			cp.Overview = ""
		}
		if !want("Path") {
			cp.Path = ""
		}
		if !want("Tags") {
			cp.Tags = nil
			cp.TagItems = nil
		}
		if !want("Genres") {
			cp.Genres = nil
			cp.GenreItems = nil
		}
		if !want("ProviderIds") {
			cp.ProviderIds = nil
		}
		if !want("MediaSources") {
			cp.MediaSources = nil
		}
		out[i] = &cp
	}
	return out
}

// ==================== JSON gzip ====================

// embyGzipMiddleware 对 Emby API 的 JSON 响应做 gzip。
// 在源站压缩响应以减少传输量。
// 只压 JSON 且体积达阈值的响应；图片/流/302/已编码响应不碰。
func embyGzipMiddleware(next gin.HandlerFunc) gin.HandlerFunc {
	return func(c *gin.Context) {
		if !strings.Contains(c.GetHeader("Accept-Encoding"), "gzip") {
			next(c)
			return
		}
		// 缓冲响应判断类型与体积后再决定是否压缩
		orig := c.Writer
		bw := &embyBufferWriter{ResponseWriter: orig, header: http.Header{}}
		c.Writer = bw
		next(c)
		c.Writer = orig
		body := bw.body
		ct := bw.header.Get("Content-Type")
		compressible := strings.Contains(ct, "application/json") &&
			len(body) >= embyGzipMinBytes &&
			bw.header.Get("Content-Encoding") == "" &&
			bw.status >= 200 && bw.status < 300
		for k, vs := range bw.header {
			for _, v := range vs {
				c.Writer.Header().Add(k, v)
			}
		}
		if !compressible {
			c.Writer.WriteHeader(bw.status)
			_, _ = c.Writer.Write(body)
			return
		}
		c.Writer.Header().Set("Content-Encoding", "gzip")
		c.Writer.Header().Add("Vary", "Accept-Encoding")
		c.Writer.Header().Del("Content-Length")
		c.Writer.WriteHeader(bw.status)
		gz := gzip.NewWriter(c.Writer)
		_, _ = gz.Write(body)
		_ = gz.Close()
	}
}

type embyBufferWriter struct {
	gin.ResponseWriter
	header http.Header
	body   []byte
	status int
}

func (w *embyBufferWriter) Header() http.Header { return w.header }
func (w *embyBufferWriter) WriteHeader(status int) {
	if w.status == 0 {
		w.status = status
	}
}
func (w *embyBufferWriter) WriteHeaderNow() {}
func (w *embyBufferWriter) Write(b []byte) (int, error) {
	if w.status == 0 {
		w.status = 200
	}
	w.body = append(w.body, b...)
	return len(b), nil
}
func (w *embyBufferWriter) WriteString(s string) (int, error) {
	return w.Write([]byte(s))
}
func (w *embyBufferWriter) Status() int {
	if w.status == 0 {
		return 200
	}
	return w.status
}
func (w *embyBufferWriter) Size() int { return len(w.body) }
func (w *embyBufferWriter) Written() bool {
	return w.status != 0
}
