package handles

import (
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/OpenListTeam/OpenList/v4/internal/db"
	"github.com/OpenListTeam/OpenList/v4/internal/model"
	"github.com/OpenListTeam/OpenList/v4/internal/op"
)

// Emby 图片接口的进程内缓存。
//
// 旧实现每次图片请求都 loadEmbyLibrary 全库加载（3000+ 条约 1.5s/次，
// 列表页几十张图并发时把源站堵死）。这里改为：
//   - mv-/so-/ep- 内部 ID 按条目 ID 单行查 DB（轻量列投影）；
//   - 外部数字 ID/GUID（hash 不可逆）与 sr-/sn-/al-/ar- 聚合 key
//     走进程内索引，索引只用轻量列懒构建一次并缓存；
//   - 条目图片信息（封面/背景/权限字段）按条目 ID 缓存，无封面条目
//     同样缓存（负缓存），不存在条目短 TTL 负缓存；
//   - 失效：条目总数+最大 updated_at 指纹节流检查，扫描新增、
//     刮削/编辑更新、删除都会触发整缓存失效；另有 TTL 兜底。
//
// 缓存只存条目级信息与候选 ID 列表，权限判断每请求逐候选做，
// 不把某个用户的可见结果缓存给另一个用户。
const (
	embyImageItemTTL       = 5 * time.Minute
	embyImageNegativeTTL   = 2 * time.Minute
	embyImageIndexTTL      = 5 * time.Minute
	embyImageVersionCheck  = 5 * time.Second
	embyImageRebuildMinGap = 30 * time.Second
	embyImageCacheMaxItems = 20000
)

type embyImageCacheEntry struct {
	item    *model.MediaItem // nil 表示条目不存在（负缓存）
	expires time.Time
	// access 缓存该条目对不同用户范围的可见性（key 含用户 ID/base_path/角色），
	// 与条目缓存同 TTL；权限判断本身要查媒体开关与目录 meta，逐图查会争用 DB。
	access map[string]bool
}

type embyImageCacheState struct {
	mu sync.RWMutex
	// items: 条目 ID -> 图片信息
	items map[uint]embyImageCacheEntry
	// index: 内部 ID / 外部数字 ID / 旧 GUID -> 候选条目 ID（id 升序）
	index      map[string][]uint
	indexBuilt time.Time
	// missing: 索引查不到的外部 ID 负缓存，防伪造 ID 触发反复重建
	missing map[string]time.Time
	// version 是上次指纹检查时的条目版本，versionChecked 节流检查频率
	version        string
	versionChecked time.Time
	// guest 访客用户短缓存：匿名图片请求每张都要查访客是否启用
	guest        *model.User
	guestChecked time.Time
}

var embyImageCache = &embyImageCacheState{
	items:   map[uint]embyImageCacheEntry{},
	missing: map[string]time.Time{},
}

// resetEmbyImageCache 清空图片缓存（测试与指纹失效共用）。
func resetEmbyImageCache() {
	embyImageCache.mu.Lock()
	defer embyImageCache.mu.Unlock()
	embyImageCache.items = map[uint]embyImageCacheEntry{}
	embyImageCache.index = nil
	embyImageCache.indexBuilt = time.Time{}
	embyImageCache.missing = map[string]time.Time{}
	embyImageCache.version = ""
	embyImageCache.versionChecked = time.Time{}
	embyImageCache.guest = nil
	embyImageCache.guestChecked = time.Time{}
}

// embyImageGuest 返回访客用户（30 秒缓存），nil 表示访客不存在/查询失败。
func embyImageGuest() *model.User {
	now := time.Now()
	embyImageCache.mu.RLock()
	if now.Sub(embyImageCache.guestChecked) < 30*time.Second {
		guest := embyImageCache.guest
		embyImageCache.mu.RUnlock()
		return guest
	}
	embyImageCache.mu.RUnlock()
	guest, err := op.GetGuest()
	if err != nil {
		guest = nil
	}
	embyImageCache.mu.Lock()
	embyImageCache.guest = guest
	embyImageCache.guestChecked = now
	embyImageCache.mu.Unlock()
	return guest
}

// embyImageCanAccess 带缓存的条目可见性判断，缓存随条目缓存失效。
func embyImageCanAccess(user *model.User, item *model.MediaItem) bool {
	if user == nil || item == nil {
		return false
	}
	key := fmt.Sprintf("%d|%s|%d|%v", user.ID, user.BasePath, user.Role, user.Disabled)
	now := time.Now()
	embyImageCache.mu.RLock()
	if entry, ok := embyImageCache.items[item.ID]; ok && now.Before(entry.expires) {
		if allowed, ok := entry.access[key]; ok {
			embyImageCache.mu.RUnlock()
			return allowed
		}
	}
	embyImageCache.mu.RUnlock()
	allowed := CanUserAccessItem(user, item)
	embyImageCache.mu.Lock()
	if entry, ok := embyImageCache.items[item.ID]; ok && now.Before(entry.expires) {
		if entry.access == nil {
			entry.access = map[string]bool{}
		}
		entry.access[key] = allowed
		embyImageCache.items[item.ID] = entry
	}
	embyImageCache.mu.Unlock()
	return allowed
}

// embyImageCacheEnsureFresh 节流检查条目版本指纹，变化则整缓存失效。
// 扫描/刮削/编辑/删除都会改变总数或最大 updated_at。
func embyImageCacheEnsureFresh() {
	now := time.Now()
	embyImageCache.mu.RLock()
	if now.Sub(embyImageCache.versionChecked) < embyImageVersionCheck {
		embyImageCache.mu.RUnlock()
		return
	}
	embyImageCache.mu.RUnlock()

	count, maxUpdate, err := db.MediaItemsVersion()
	if err != nil {
		return
	}
	version := fmt.Sprintf("%d:%s", count, maxUpdate)
	embyImageCache.mu.Lock()
	defer embyImageCache.mu.Unlock()
	embyImageCache.versionChecked = now
	if embyImageCache.version != "" && embyImageCache.version != version {
		embyImageCache.items = map[uint]embyImageCacheEntry{}
		embyImageCache.index = nil
		embyImageCache.indexBuilt = time.Time{}
		embyImageCache.missing = map[string]time.Time{}
	}
	embyImageCache.version = version
}

// embyImageItemByID 取条目图片信息：缓存命中直接返回，未命中单行查 DB
// 并回填（含无封面与不存在的负缓存）。force 时绕过缓存强制刷新，
// 用于匿名 tag 与缓存不一致时（刚刮削完、指纹尚未失效）自愈。
func embyImageItemByID(id uint, force bool) *model.MediaItem {
	now := time.Now()
	if !force {
		embyImageCache.mu.RLock()
		entry, ok := embyImageCache.items[id]
		embyImageCache.mu.RUnlock()
		if ok && now.Before(entry.expires) {
			return entry.item
		}
	}
	item, err := db.GetMediaItemImageByID(id)
	ttl := embyImageItemTTL
	if err != nil {
		item = nil
		ttl = embyImageNegativeTTL
	}
	embyImageCache.mu.Lock()
	if len(embyImageCache.items) >= embyImageCacheMaxItems {
		// 有界：超限先清过期项，仍超限整清（索引重建可回填）
		for k, e := range embyImageCache.items {
			if now.After(e.expires) {
				delete(embyImageCache.items, k)
			}
		}
		if len(embyImageCache.items) >= embyImageCacheMaxItems {
			embyImageCache.items = map[uint]embyImageCacheEntry{}
		}
	}
	embyImageCache.items[id] = embyImageCacheEntry{item: item, expires: now.Add(ttl)}
	embyImageCache.mu.Unlock()
	return item
}

// embyImageIndexLookup 查索引；未命中且距上次构建超过节流间隔时
// 重建一次再查（新入库条目的外部 ID 才能及时解析），伪造 ID 走
// 负缓存不反复重建。
func embyImageIndexLookup(key string) ([]uint, bool) {
	now := time.Now()
	embyImageCache.mu.RLock()
	if embyImageCache.index != nil && now.Sub(embyImageCache.indexBuilt) < embyImageIndexTTL {
		if ids, ok := embyImageCache.index[key]; ok {
			embyImageCache.mu.RUnlock()
			return ids, true
		}
		if exp, ok := embyImageCache.missing[key]; ok && now.Before(exp) {
			embyImageCache.mu.RUnlock()
			return nil, false
		}
	}
	embyImageCache.mu.RUnlock()

	ids, ok := embyImageIndexRebuild(key)
	if ok {
		return ids, true
	}
	embyImageCache.mu.Lock()
	if len(embyImageCache.missing) >= embyImageCacheMaxItems {
		embyImageCache.missing = map[string]time.Time{}
	}
	embyImageCache.missing[key] = now.Add(embyImageNegativeTTL)
	embyImageCache.mu.Unlock()
	return nil, false
}

// embyImageIndexRebuild 在写锁下重建索引（防并发击穿），返回 key 的候选。
// 距上次构建太近时直接用现有索引结果，不重复扫表。
func embyImageIndexRebuild(key string) ([]uint, bool) {
	embyImageCache.mu.Lock()
	defer embyImageCache.mu.Unlock()
	now := time.Now()
	if embyImageCache.index != nil && now.Sub(embyImageCache.indexBuilt) < embyImageRebuildMinGap {
		ids, ok := embyImageCache.index[key]
		return ids, ok
	}
	index, items := buildEmbyImageIndex()
	if index == nil {
		// 构建失败保留旧索引（可能为 nil），不把失败结果缓存成空索引
		if embyImageCache.index != nil {
			ids, ok := embyImageCache.index[key]
			return ids, ok
		}
		return nil, false
	}
	embyImageCache.index = index
	embyImageCache.indexBuilt = now
	embyImageCache.missing = map[string]time.Time{}
	// 索引行自带封面等字段，顺带回填条目缓存，后续请求零 DB 查询
	for i := range items {
		it := items[i]
		embyImageCache.items[it.ID] = embyImageCacheEntry{
			item:    &it,
			expires: now.Add(embyImageItemTTL),
		}
	}
	ids, ok := index[key]
	return ids, ok
}

// buildEmbyImageIndex 用轻量列投影构建外部 ID / 聚合 key 索引。
// 候选顺序与 loadEmbyLibrary 一致（id 升序），代表条目选择不变。
func buildEmbyImageIndex() (map[string][]uint, []model.MediaItem) {
	rows, err := db.ListMediaItemImageIndex()
	if err != nil {
		return nil, nil
	}
	// series key 带媒体库隔离，需要扫描路径->库映射，与 loadEmbyLibrary 同法
	lib := &embyLibrary{
		scanPathLibraries: map[uint]string{},
		itemLibraries:     map[uint]string{},
	}
	if paths, err := db.ListMediaScanPaths(model.MediaTypeVideo); err == nil {
		for i := range paths {
			if l := videoLibraryForScanPath(&paths[i]); l != "" {
				lib.scanPathLibraries[paths[i].ID] = l
			}
		}
	}
	for i := range rows {
		it := &rows[i]
		if it.MediaType != model.MediaTypeVideo {
			continue
		}
		l := ""
		if isRealityGenreItem(it) {
			l = embyLibVariety
		}
		if l == "" && it.ScanPathID != 0 {
			l = lib.scanPathLibraries[it.ScanPathID]
		}
		if l == "" {
			l = fallbackVideoLibrary(it)
		}
		lib.itemLibraries[it.ID] = l
	}

	index := map[string][]uint{}
	register := func(orig string, itemID uint) {
		index[orig] = append(index[orig], itemID)
		index[embyNumericID(orig)] = append(index[embyNumericID(orig)], itemID)
		index[embyGUID(orig)] = append(index[embyGUID(orig)], itemID)
	}
	// 聚合 key 的候选去重：同一条目对同一 key 只登记一次
	seen := map[string]map[uint]bool{}
	registerAgg := func(orig string, itemID uint) {
		m := seen[orig]
		if m == nil {
			m = map[uint]bool{}
			seen[orig] = m
		}
		if m[itemID] {
			return
		}
		m[itemID] = true
		register(orig, itemID)
	}

	seriesSeasons := map[string]map[int][]uint{}
	for i := range rows {
		it := &rows[i]
		switch it.MediaType {
		case model.MediaTypeVideo:
			register(fmt.Sprintf("mv-%d", it.ID), it.ID)
			if isEmbySeriesItem(it) {
				key := lib.seriesKeyOf(it)
				registerAgg("sr-"+key, it.ID)
				seasons := seriesSeasons[key]
				if seasons == nil {
					seasons = map[int][]uint{}
					seriesSeasons[key] = seasons
				}
				if it.IsFolder {
					// 季号来自选集，稍后用 episodes 索引补登记 sn- key
				} else {
					s := it.Season
					if s <= 0 {
						s = 1
					}
					seasons[s] = append(seasons[s], it.ID)
					num := it.Episode
					if num <= 0 {
						num = 1
					}
					register(fmt.Sprintf("ep-%d-%d-%d", it.ID, s, num), it.ID)
					register(fmt.Sprintf("ep-%d-%d", it.ID, num), it.ID)
				}
			}
		case model.MediaTypeMusic:
			register(fmt.Sprintf("so-%d", it.ID), it.ID)
			registerAgg("al-"+albumKeyOf(it), it.ID)
			registerAgg("ar-"+artistKeyOf(it), it.ID)
		}
	}

	// 文件夹型剧集的单集 ID 与季 key：只查 id+episodes 两列解析一次。
	// 条目级 season 影响季号推导，从索引行取。
	byID := make(map[uint]*model.MediaItem, len(rows))
	for i := range rows {
		byID[rows[i].ID] = &rows[i]
	}
	if epRows, err := db.ListMediaItemEpisodesIndex(); err == nil {
		for i := range epRows {
			it := byID[epRows[i].ID]
			if it == nil || it.MediaType != model.MediaTypeVideo || !isEmbySeriesItem(it) || !it.IsFolder {
				continue
			}
			key := lib.seriesKeyOf(it)
			seasons := seriesSeasons[key]
			if seasons == nil {
				seasons = map[int][]uint{}
				seriesSeasons[key] = seasons
			}
			probe := *it
			probe.Episodes = epRows[i].Episodes
			for idx, ep := range parseEpisodeList(&probe) {
				num := ep.Index
				if num <= 0 {
					num = idx + 1
				}
				s := episodeSeasonOf(it, ep)
				seasons[s] = append(seasons[s], it.ID)
				register(fmt.Sprintf("ep-%d-%d-%d", it.ID, s, num), it.ID)
				register(fmt.Sprintf("ep-%d-%d", it.ID, num), it.ID)
			}
		}
	}
	for key, seasons := range seriesSeasons {
		for s, ids := range seasons {
			orig := fmt.Sprintf("sn-%s-%d", key, s)
			// 季的代表条目与旧实现一致：整个系列第一个可访问条目，
			// 不是该季第一个条目（旧 embyImage 忽略季号取 s.Items[0]，
			// DTO tag 也来自它）。候选直接复用 sr- 的候选列表。
			_ = ids
			for _, itemID := range index["sr-"+key] {
				registerAgg(orig, itemID)
			}
		}
	}
	return index, rows
}

// embyImageResolveCandidates 把客户端 ID 解析为候选条目 ID 列表。
// 返回的 orig 是还原后的内部 ID（媒体库 ID 等特殊值原样返回）。
func embyImageResolveCandidates(id string) (orig string, candidates []uint) {
	id = strings.TrimSpace(id)
	switch {
	case id == "root" || isEmbyVideoLibraryID(id) || id == embyLibMusic:
		return id, nil
	case strings.HasPrefix(id, "mv-"), strings.HasPrefix(id, "so-"):
		n, err := strconv.ParseUint(strings.TrimPrefix(strings.TrimPrefix(id, "mv-"), "so-"), 10, 64)
		if err != nil || n == 0 {
			return id, nil
		}
		return id, []uint{uint(n)}
	case strings.HasPrefix(id, "ep-"):
		if itemID, _, _, ok := parseEpisodeID(id); ok {
			return id, []uint{itemID}
		}
		return id, nil
	case strings.HasPrefix(id, "sr-"), strings.HasPrefix(id, "sn-"),
		strings.HasPrefix(id, "al-"), strings.HasPrefix(id, "ar-"):
		ids, _ := embyImageIndexLookup(id)
		return id, ids
	default:
		// 外部数字 ID / 旧 GUID，或媒体库 ID 的外部形式
		for _, libID := range []string{"root", embyLibMovie, embyLibTV, embyLibAnime, embyLibVariety, embyLibMusic} {
			if id == embyNumericID(libID) || id == embyGUID(libID) {
				return libID, nil
			}
		}
		ids, _ := embyImageIndexLookup(id)
		return id, ids
	}
}
