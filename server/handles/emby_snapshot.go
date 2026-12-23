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
	"gorm.io/gorm"
)

// Emby 媒体库快照缓存。
//
// 旧实现每个浏览请求都 loadEmbyLibrary 全库加载并重建索引：
// 5773 条时 Views/列表/Latest/详情各约 1.8 秒，Counts 约 2.7 秒，
// 客户端并发十几个请求首屏要等 30 秒。快照把条目、剧集/季/集索引、
// 电影多版本分组、ID 反查表、子项 DTO 列表在进程内缓存一份，
// 请求只做过滤/排序/分页与 JSON 序列化。
//
// 失效：条目总数+最大 updated_at 指纹节流检查（扫描/刮削/编辑/删除
// 都会改变），扫描路径与媒体开关一并进指纹；用户数据（进度/收藏）
// 写入时主动失效该用户快照；TTL 兜底。快照按用户可见范围隔离
// （用户 ID+base_path+角色），不把一个用户的可见结果给另一个用户。
// 快照构建 singleflight：同一时刻只构建一份，其余请求等待复用。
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

type embySnapshotState struct {
	mu             sync.Mutex
	entries        map[string]*embySnapshotEntry
	version        string
	versionChecked time.Time
	dbPtr          *gorm.DB
}

var embySnapshots = &embySnapshotState{entries: map[string]*embySnapshotEntry{}}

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
	if paths, err := db.ListMediaScanPaths(""); err == nil {
		for i := range paths {
			fmt.Fprintf(&b, "|%d:%s:%s:%s", paths[i].ID, paths[i].Path, paths[i].Name, paths[i].TypeTag)
		}
	}
	for _, mt := range []model.MediaType{model.MediaTypeVideo, model.MediaTypeMusic} {
		fmt.Fprintf(&b, "|%s:%v", mt, MediaTypeEnabled(mt))
	}
	return b.String()
}

// loadEmbyLibraryCached 返回用户范围的媒体库快照，命中直接复用。
func loadEmbyLibraryCached(user *model.User) *embyLibrary {
	key := embySnapshotScopeKey(user)
	now := time.Now()

	embySnapshots.mu.Lock()
	defer embySnapshots.mu.Unlock()

	// DB 换了（重连/测试换库）立即失效，不等节流
	if ptr := db.GetDb(); ptr != embySnapshots.dbPtr {
		embySnapshots.dbPtr = ptr
		embySnapshots.entries = map[string]*embySnapshotEntry{}
		embySnapshots.version = ""
		embySnapshots.versionChecked = time.Time{}
	}
	// 节流检查指纹；变化则整缓存失效（与图片缓存同策略）
	if now.Sub(embySnapshots.versionChecked) >= embySnapshotVersionGap {
		if fp := embySnapshotFingerprint(); fp != "" {
			embySnapshots.versionChecked = now
			if embySnapshots.version != "" && embySnapshots.version != fp {
				embySnapshots.entries = map[string]*embySnapshotEntry{}
			}
			embySnapshots.version = fp
		}
	}
	if entry, ok := embySnapshots.entries[key]; ok && now.Sub(entry.builtAt) < embySnapshotTTL {
		return entry.lib
	}
	// singleflight：持锁构建，并发请求等待后直接命中
	lib := buildEmbyLibrary(user)
	lib.prebuildIndexes()
	if len(embySnapshots.entries) >= embySnapshotMaxScopes {
		embySnapshots.entries = map[string]*embySnapshotEntry{}
	}
	embySnapshots.entries[key] = &embySnapshotEntry{lib: lib, builtAt: now}
	return lib
}

// refreshEmbySnapshotUserData 用户数据写入后就地更新快照中的
// 该条目进度并清子项 DTO 缓存（DTO 内嵌 UserData）。
// 播放进度上报频繁，不能整快照失效重建。
func refreshEmbySnapshotUserData(user *model.User, d *model.MediaUserData) {
	if user == nil || d == nil {
		return
	}
	embySnapshots.mu.Lock()
	entry, ok := embySnapshots.entries[embySnapshotScopeKey(user)]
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

// resetEmbySnapshots 清空快照（测试用）。
func resetEmbySnapshots() {
	embySnapshots.mu.Lock()
	embySnapshots.entries = map[string]*embySnapshotEntry{}
	embySnapshots.version = ""
	embySnapshots.versionChecked = time.Time{}
	embySnapshots.dbPtr = nil
	embySnapshots.mu.Unlock()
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
	var out []*embyEpisode
	for i := range s.Items {
		it := &s.Items[i]
		if it.IsFolder {
			for idx, ep := range parseEpisodeList(it) {
				num := ep.Index
				if num <= 0 {
					num = idx + 1
				}
				season := episodeSeasonOf(it, ep)
				out = append(out, &embyEpisode{
					ID:         fmt.Sprintf("ep-%d-%d-%d", it.ID, season, num),
					Item:       it,
					Episode:    ep,
					Index:      num,
					Season:     season,
					SeriesKey:  s.Key,
					SeriesName: s.Name,
				})
			}
			continue
		}
		season := it.Season
		if season <= 0 {
			season = 1
		}
		num := it.Episode
		if num <= 0 {
			num = 1
		}
		out = append(out, &embyEpisode{
			ID:         fmt.Sprintf("ep-%d-%d-%d", it.ID, season, num),
			Item:       it,
			Index:      num,
			Season:     season,
			SeriesKey:  s.Key,
			SeriesName: s.Name,
		})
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
// 上海出向仅 2Mbps，列表 JSON 未压缩约 123KB、gzip 后约 29KB；
// ESA 只能压缩边缘到客户端一段，源站到 ESA 必须自己压。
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
