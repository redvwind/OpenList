package handles

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	stdpath "path"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/OpenListTeam/OpenList/v4/internal/db"
	"github.com/OpenListTeam/OpenList/v4/internal/media"
	"github.com/OpenListTeam/OpenList/v4/internal/model"
)

// ==================== 媒体库索引 ====================

// 四个视频媒体库。扫描路径 basename 映射到库；纪录片/演唱会等没有独立库，
// 只按扫描路径归类（无法映射时回落到条目的 VideoType）。
const (
	embyLibMovie   = "lib-movie"
	embyLibTV      = "lib-tv"
	embyLibAnime   = "lib-anime"
	embyLibVariety = "lib-variety"
	embyLibMusic   = "lib-music"
)

const (
	embyLegacySortMovie   = 10
	embyLegacySortTV      = 20
	embyLegacySortAnime   = 30
	embyLegacySortVariety = 40
	embyCustomSortDefault = 100
)

type embyVideoLibraryDef struct {
	ID             string
	Name           string
	CollectionType string
	ViewType       string
	Subviews       []string
	Sort           int
	Cover          string
}

var embyVideoLibraries = []embyVideoLibraryDef{
	{ID: embyLibMovie, Name: "电影", CollectionType: "movies", ViewType: "movies", Subviews: []string{"movies"}, Sort: embyLegacySortMovie, Cover: "movie"},
	{ID: embyLibTV, Name: "电视剧", CollectionType: "tvshows", ViewType: "tvshows", Sort: embyLegacySortTV, Cover: "tv"},
	{ID: embyLibAnime, Name: "动漫（含剧场版）", CollectionType: "tvshows", ViewType: "tvshows", Sort: embyLegacySortAnime, Cover: "anime"},
	{ID: embyLibVariety, Name: "综艺", CollectionType: "tvshows", ViewType: "tvshows", Sort: embyLegacySortVariety, Cover: "variety"},
}

var legacyVideoLibraryAliases = map[string]string{
	"电影":       embyLibMovie,
	"电视剧":      embyLibTV,
	"动漫":       embyLibAnime,
	"动漫（含剧场版）": embyLibAnime,
	"综艺":       embyLibVariety,
}

func isEmbyVideoLibraryID(id string) bool {
	switch id {
	case embyLibMovie, embyLibTV, embyLibAnime, embyLibVariety:
		return true
	}
	return false
}

func legacyVideoLibraryDefByID(id string) (embyVideoLibraryDef, bool) {
	for _, def := range embyVideoLibraries {
		if def.ID == id {
			return def, true
		}
	}
	return embyVideoLibraryDef{}, false
}

func normalizeLibraryType(s string) string {
	switch v := strings.ToLower(strings.TrimSpace(s)); v {
	case "movies", "tvshows", "mixed":
		return v
	}
	return ""
}

func customVideoLibraryID(name, collectionType string) string {
	sum := sha256.Sum256([]byte(name + "\x00" + collectionType))
	return "lib-custom-" + hex.EncodeToString(sum[:])[:16]
}

func inferCustomVideoLibraryCollectionType(name string, sp *model.MediaScanPath) string {
	for _, libID := range []string{libraryForPathText(name), videoLibraryForScanPath(sp)} {
		switch libID {
		case embyLibMovie:
			return "movies"
		case embyLibTV, embyLibAnime, embyLibVariety:
			return "tvshows"
		}
	}
	switch media.VideoTypeForTypeTag(sp.TypeTag) {
	case "movie":
		return "movies"
	case "tv":
		return "tvshows"
	}
	return "tvshows"
}

func sortVideoLibraryDefs(defs []embyVideoLibraryDef) {
	sort.SliceStable(defs, func(i, j int) bool {
		if defs[i].Sort != defs[j].Sort {
			return defs[i].Sort < defs[j].Sort
		}
		if defs[i].Name != defs[j].Name {
			return defs[i].Name < defs[j].Name
		}
		return defs[i].ID < defs[j].ID
	})
}

func resolveVideoLibraryDefinitions(paths []model.MediaScanPath) ([]embyVideoLibraryDef, map[uint]string, map[uint]bool) {
	type accumulator struct {
		def           embyVideoLibraryDef
		hasExplicit   bool
		minSort       int
		coverAssigned bool
	}
	accs := map[string]*accumulator{}
	var order []string
	add := func(def embyVideoLibraryDef) *accumulator {
		a := &accumulator{def: def}
		accs[def.ID] = a
		order = append(order, def.ID)
		return a
	}
	for _, def := range embyVideoLibraries {
		add(def)
	}
	pathLibraries := map[uint]string{}
	pathExplicit := map[uint]bool{}
	apply := func(id string, sortVal int, cover string) {
		a := accs[id]
		if a == nil {
			return
		}
		if sortVal != 0 && (!a.hasExplicit || sortVal < a.minSort) {
			a.hasExplicit = true
			a.minSort = sortVal
		}
		cover = strings.TrimSpace(cover)
		if cover != "" && !a.coverAssigned {
			a.def.Cover = cover
			a.coverAssigned = true
		}
	}
	for i := range paths {
		sp := &paths[i]
		name := strings.TrimSpace(sp.LibraryName)
		cover := strings.TrimSpace(sp.LibraryCover)
		if name == "" {
			if libID := videoLibraryForScanPath(sp); libID != "" {
				apply(libID, sp.LibrarySort, cover)
				pathLibraries[sp.ID] = libID
			}
			continue
		}
		pathExplicit[sp.ID] = true
		var libID string
		if alias, ok := legacyVideoLibraryAliases[name]; ok {
			libID = alias
		} else {
			collectionType := normalizeLibraryType(sp.LibraryType)
			if collectionType == "" {
				collectionType = inferCustomVideoLibraryCollectionType(name, sp)
			}
			libID = customVideoLibraryID(name, collectionType)
			if accs[libID] == nil {
				def := embyVideoLibraryDef{
					ID:             libID,
					Name:           name,
					CollectionType: collectionType,
					ViewType:       collectionType,
					Sort:           embyCustomSortDefault,
				}
				if collectionType == "mixed" {
					def.ViewType = ""
				}
				if collectionType == "movies" {
					def.Subviews = []string{"movies"}
				}
				add(def)
			}
		}
		apply(libID, sp.LibrarySort, cover)
		pathLibraries[sp.ID] = libID
	}
	defs := make([]embyVideoLibraryDef, 0, len(order))
	for _, id := range order {
		a := accs[id]
		if a.hasExplicit {
			a.def.Sort = a.minSort
		}
		defs = append(defs, a.def)
	}
	sortVideoLibraryDefs(defs)
	return defs, pathLibraries, pathExplicit
}

func normalizeLibraryKey(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(s)) {
		switch r {
		case ' ', '\t', '.', '_', '-', '·', '(', ')', '（', '）', '[', ']', '【', '】', '/', '\\':
			b.WriteByte(' ')
		}
		b.WriteRune(r)
	}
	return b.String()
}

func isASCIILetterByte(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}

func libraryContainsKeyword(normalized, keyword string) bool {
	if normalized == "" || keyword == "" {
		return false
	}
	asciiWord := true
	for i := 0; i < len(keyword); i++ {
		if !isASCIILetterByte(keyword[i]) {
			asciiWord = false
			break
		}
	}
	if !asciiWord {
		return strings.Contains(normalized, keyword)
	}
	for start := 0; start < len(normalized); {
		pos := strings.Index(normalized[start:], keyword)
		if pos < 0 {
			return false
		}
		idx := start + pos
		end := idx + len(keyword)
		leftOK := idx == 0 || !isASCIILetterByte(normalized[idx-1])
		rightOK := end == len(normalized) || !isASCIILetterByte(normalized[end])
		if leftOK && rightOK {
			return true
		}
		start = idx + 1
	}
	return false
}

var (
	animeLibraryKeywords   = []string{"anime", "animation", "动漫", "动画", "番剧"}
	varietyLibraryKeywords = []string{"variety", "综艺"}
	movieLibraryKeywords   = []string{"movies", "movie", "films", "film", "电影", "影片"}
	tvLibraryKeywords      = []string{"tvshows", "tvshow", "tv", "series", "电视剧", "剧集", "连续剧", "电视节目"}
)

func libraryForPathText(text string) string {
	norm := normalizeLibraryKey(text)
	if norm == "" {
		return ""
	}
	for _, kw := range animeLibraryKeywords {
		if libraryContainsKeyword(norm, kw) {
			return embyLibAnime
		}
	}
	for _, kw := range varietyLibraryKeywords {
		if libraryContainsKeyword(norm, kw) {
			return embyLibVariety
		}
	}
	for _, kw := range movieLibraryKeywords {
		if libraryContainsKeyword(norm, kw) {
			return embyLibMovie
		}
	}
	for _, kw := range tvLibraryKeywords {
		if libraryContainsKeyword(norm, kw) {
			return embyLibTV
		}
	}
	return ""
}

// videoLibraryForScanPath 根据扫描路径 basename（如 Movies/TV/Anime/Variety）映射媒体库。
func videoLibraryForScanPath(sp *model.MediaScanPath) string {
	if sp == nil {
		return ""
	}
	base := stdpath.Base(strings.TrimRight(strings.ReplaceAll(sp.Path, "\\", "/"), "/"))
	if base == "." || base == "/" {
		base = ""
	}
	if lib := libraryForPathText(base); lib != "" {
		return lib
	}
	return libraryForPathText(sp.Name)
}

// isRealityGenreItem 判断条目的 Genre 是否包含真人秀/Reality 标签（精确 token 匹配，
// 英文不区分大小写）。命中时优先归入综艺库，覆盖扫描路径映射。
func isRealityGenreItem(it *model.MediaItem) bool {
	for _, g := range embyGenresOf(it) {
		if g == "真人秀" || strings.EqualFold(g, "reality") {
			return true
		}
	}
	return false
}

func fallbackVideoLibrary(it *model.MediaItem) string {
	if it != nil {
		switch it.VideoType {
		case "movie":
			return embyLibMovie
		case "tv":
			return embyLibTV
		}
		// 与 isEmbySeriesItem 的旧规则一致：无法判定时文件夹按剧集、单文件按电影
		if it.IsFolder {
			return embyLibTV
		}
		return embyLibMovie
	}
	return embyLibTV
}

type embyLibrary struct {
	user   *model.User
	videos []model.MediaItem
	music  []model.MediaItem

	videoLibraryDefs      []embyVideoLibraryDef
	visibleVideoLibraries map[string]bool
	visibleMusicLibrary   bool
	scanPathLibraries     map[uint]string
	scanPathExplicit      map[uint]bool
	// itemLibraries: 条目 ID -> lib-*（加载时按扫描路径/类型解析一次）
	itemLibraries map[uint]string

	userData map[[2]uint]*model.MediaUserData
	// ids 保存 GUID -> 内部可读 ID 的映射，客户端只会回传 GUID
	ids map[string]string

	// seriesCache/albumsCache 实例内缓存列表聚合结果，避免单请求内重复计算
	seriesCache []*embySeries
	albumsCache []*embyAlbum
	// movieGroupCache/movieGroupByItem 懒加载的多版本电影分组缓存（仅在当前实例内有效）
	movieGroupCache  []*embyMovieGroup
	movieGroupByItem map[uint]*embyMovieGroup

	// 快照索引（prebuildIndexes 构建期算好，请求期只读；mu 只护 ids 补登记）
	mu             sync.RWMutex
	videoByID      map[uint]*model.MediaItem
	musicByID      map[uint]*model.MediaItem
	seriesByKeyMap map[string]*embySeries
	albumByKeyMap  map[string]*embyAlbum
	episodesCache  map[string][]*embyEpisode
	childrenCache  map[string][]*embyItem
	facetsOnce     sync.Once
	facetsCache    embyFacets
}

func (l *embyLibrary) libraryOf(it *model.MediaItem) string {
	if l == nil || it == nil {
		return classifyVideoLibrary(it, "", nil)
	}
	return classifyVideoLibrary(it, l.itemLibraries[it.ID], l.scanPathLibraries, l.scanPathExplicit)
}

func (l *embyLibrary) resolvedVideoLibraryDefs() []embyVideoLibraryDef {
	if l != nil && l.videoLibraryDefs != nil {
		return l.videoLibraryDefs
	}
	return embyVideoLibraries
}

func (l *embyLibrary) videoLibraryByID(id string) (embyVideoLibraryDef, bool) {
	for _, def := range l.resolvedVideoLibraryDefs() {
		if def.ID == id {
			return def, true
		}
	}
	return embyVideoLibraryDef{}, false
}

func (l *embyLibrary) isVideoLibraryID(id string) bool {
	_, ok := l.videoLibraryByID(id)
	return ok
}

func (l *embyLibrary) isVideoLibraryVisible(id string) bool {
	if l == nil {
		return false
	}
	if l.visibleVideoLibraries != nil {
		return l.visibleVideoLibraries[id]
	}
	return l.videoLibraryDefs == nil && isEmbyVideoLibraryID(id)
}

func (l *embyLibrary) isMusicLibraryVisible() bool {
	return l.visibleMusicLibrary || len(l.music) > 0 || (l.user != nil && userPathPrefix(l.user) == "")
}

// classifyVideoLibrary keeps browse and image indexes in the same library.
func classifyVideoLibrary(it *model.MediaItem, cached string, paths map[uint]string, explicit ...map[uint]bool) string {
	if it == nil {
		return embyLibTV
	}
	var explicitPaths map[uint]bool
	if len(explicit) > 0 {
		explicitPaths = explicit[0]
	}
	if it.ScanPathID != 0 && explicitPaths != nil && explicitPaths[it.ScanPathID] {
		if lib := paths[it.ScanPathID]; lib != "" {
			return lib
		}
		if cached != "" {
			return cached
		}
	}
	if isRealityGenreItem(it) {
		return embyLibVariety
	}
	if cached != "" {
		return cached
	}
	if it.ScanPathID != 0 {
		if lib := paths[it.ScanPathID]; lib != "" {
			return lib
		}
	}
	return fallbackVideoLibrary(it)
}

// externalSubtitlesFor 只读进程级外挂字幕缓存；列表路径未命中时不探测目录，
// 由详情/播放路径的 discoverExternalSubtitlesWithProbe 探测并回填。
func (l *embyLibrary) externalSubtitlesFor(rawPath string) []externalSubtitle {
	if rawPath == "" {
		return nil
	}
	subs, _ := cachedExternalSubtitles(rawPath)
	return subs
}

// loadEmbyLibrary 返回用户范围媒体库快照（进程内缓存，见 emby_snapshot.go）。
func loadEmbyLibrary(user *model.User) *embyLibrary {
	return loadEmbyLibraryCached(user)
}

func (l *embyLibrary) loadVideoLibraryDefinitions() (map[string]bool, error) {
	paths, err := db.ListMediaScanPaths(model.MediaTypeVideo)
	if err != nil {
		return nil, err
	}
	defs, pathLibraries, pathExplicit := resolveVideoLibraryDefinitions(paths)
	// Preserve library IDs and classification while selecting artwork from
	// scan paths that the requesting user can access.
	visibleCovers := map[string]string{}
	for _, sp := range paths {
		id := pathLibraries[sp.ID]
		if cover := strings.TrimSpace(sp.LibraryCover); id != "" && cover != "" &&
			visibleCovers[id] == "" && CanUserAccessPath(l.user, sp.Path) {
			visibleCovers[id] = cover
		}
	}
	for i := range defs {
		defs[i].Cover = visibleCovers[defs[i].ID]
	}
	l.videoLibraryDefs = defs
	l.scanPathLibraries = pathLibraries
	l.scanPathExplicit = pathExplicit
	defIDs := make(map[string]bool, len(defs))
	for _, def := range defs {
		defIDs[def.ID] = true
	}
	if len(paths) == 0 {
		for _, def := range embyVideoLibraries {
			l.visibleVideoLibraries[def.ID] = true
		}
	} else {
		for i := range paths {
			libID := pathLibraries[paths[i].ID]
			if libID == "" || !defIDs[libID] {
				continue
			}
			if CanUserAccessPath(l.user, paths[i].Path) {
				l.visibleVideoLibraries[libID] = true
			}
		}
	}
	return defIDs, nil
}

func (l *embyLibrary) loadMusicLibraryVisibility() error {
	if !l.isMusicLibraryVisible() {
		musicPaths, err := db.ListMediaScanPaths(model.MediaTypeMusic)
		if err != nil {
			return err
		}
		for _, path := range musicPaths {
			if CanUserAccessPath(l.user, path.Path) {
				l.visibleMusicLibrary = true
				break
			}
		}
	}
	return nil
}

func buildEmbyLibrary(user *model.User) (*embyLibrary, error) {
	l := &embyLibrary{
		user:                  user,
		visibleVideoLibraries: map[string]bool{},
		scanPathLibraries:     map[uint]string{},
		scanPathExplicit:      map[uint]bool{},
		itemLibraries:         map[uint]string{},
		userData:              map[[2]uint]*model.MediaUserData{},
		ids:                   map[string]string{},
	}
	defIDs, err := l.loadVideoLibraryDefinitions()
	if err != nil {
		return l, err
	}
	enabled, err := enabledMediaTypes()
	if err != nil {
		return l, err
	}
	for _, mt := range []model.MediaType{model.MediaTypeVideo, model.MediaTypeMusic} {
		if !enabled[mt] {
			continue
		}
		items, err := db.ListAllMediaItems(mt)
		if err != nil {
			return l, err
		}
		for i := range items {
			if !canAccessEnabledItem(user, &items[i]) {
				continue
			}
			if mt == model.MediaTypeVideo {
				l.videos = append(l.videos, items[i])
			} else {
				l.music = append(l.music, items[i])
			}
		}
	}
	if enabled[model.MediaTypeMusic] {
		if err := l.loadMusicLibraryVisibility(); err != nil {
			return l, err
		}
	}
	for i := range l.videos {
		it := &l.videos[i]
		libID := classifyVideoLibrary(it, "", l.scanPathLibraries, l.scanPathExplicit)
		l.itemLibraries[it.ID] = libID
		if defIDs[libID] {
			l.visibleVideoLibraries[libID] = true
		}
	}
	ids := make([]uint, 0, len(l.videos)+len(l.music))
	for _, it := range l.videos {
		ids = append(ids, it.ID)
	}
	for _, it := range l.music {
		ids = append(ids, it.ID)
	}
	if user != nil && len(ids) > 0 {
		list, err := db.ListMediaUserDataByItems(user.ID, ids)
		if err != nil {
			return l, err
		}
		for i := range list {
			d := &list[i]
			l.userData[[2]uint{d.ItemID, uint(d.EpisodeIndex)}] = d
		}
	}
	return l, nil
}

// guid 返回内部 ID 对应的对外数字 ID，并登记反查映射。
// 名称保留 guid 是为了少改调用点，实际输出的是纯数字（Emby Item Id 规范）。
func (l *embyLibrary) guid(orig string) string {
	g := embyNumericID(orig)
	if l.ids != nil {
		l.mu.RLock()
		_, ok := l.ids[g]
		l.mu.RUnlock()
		if !ok {
			l.mu.Lock()
			l.ids[g] = orig
			// 兼容旧版本缓存下来的 GUID 形式 ID：客户端没清缓存时仍能解析，
			// 否则会一直拿旧 ID 请求并得到 {"Error":"Not Found"}
			l.ids[embyGUID(orig)] = orig
			l.mu.Unlock()
		}
	}
	return g
}

// origID 把客户端回传的数字 ID 还原为内部 ID；已是内部 ID 时原样返回
func (l *embyLibrary) origID(id string) string {
	id = strings.TrimSpace(id)
	if l.ids != nil {
		l.mu.RLock()
		orig, ok := l.ids[id]
		l.mu.RUnlock()
		if ok {
			return orig
		}
	}
	return id
}

// registerIDs 预先登记全部条目的对外 ID，保证任意请求都能反查出内部 ID
func (l *embyLibrary) registerIDs() {
	register := func(orig string) {
		l.ids[embyNumericID(orig)] = orig
		l.ids[embyGUID(orig)] = orig
	}
	register("root")
	for _, def := range l.resolvedVideoLibraryDefs() {
		register(def.ID)
	}
	register(embyLibMusic)
	for i := range l.videos {
		register(fmt.Sprintf("mv-%d", l.videos[i].ID))
	}
	for _, s := range l.seriesList() {
		register("sr-" + s.Key)
		for _, season := range l.seasonList(s) {
			register(fmt.Sprintf("sn-%s-%d", s.Key, season))
		}
		for _, ep := range l.episodesOf(s.Key, 0) {
			register(ep.ID)
			register(fmt.Sprintf("ep-%d-%d", ep.Item.ID, ep.Index))
		}
	}
	for i := range l.music {
		it := &l.music[i]
		register(fmt.Sprintf("so-%d", it.ID))
		register("al-" + albumKeyOf(it))
		register("ar-" + artistKeyOf(it))
	}
}

func (l *embyLibrary) userDataOf(itemID uint, episodeIndex int) *embyUserData {
	if l == nil || l.user == nil {
		return &embyUserData{}
	}
	d, ok := l.userData[[2]uint{itemID, uint(episodeIndex)}]
	if !ok {
		return &embyUserData{}
	}
	return &embyUserData{
		PlaybackPositionTicks: d.PositionTicks,
		PlayCount:             d.PlayCount,
		IsFavorite:            d.IsFavorite,
		Played:                d.Played,
	}
}

type embySeries struct {
	Key      string
	Name     string
	Library  string
	Items    []model.MediaItem
	Year     int
	Overview string
	Cover    string
}

// isEmbySeriesItem 判断视频条目是否属于剧集。
// 扫描路径的类型标签优先：标签判定为剧集（电视剧/动漫/纪录片/综艺…）时，
// 该路径下所有视频（含单文件）都按剧集归组；标签判定为电影时，即使开启了
// 路径合并模式也按电影展示。标签无法判定时才回退到旧规则（文件夹按剧集）。
func isEmbySeriesItem(it *model.MediaItem) bool {
	switch it.VideoType {
	case "tv":
		return true
	case "movie":
		return false
	}
	return it.IsFolder
}

func seriesKeyBase(item *model.MediaItem) string {
	name := item.ScrapedName
	if name == "" {
		name = strings.TrimSuffix(stdpath.Base(mediaFolderOf(item)), "/")
	}
	return "series:" + strings.ToLower(name)
}

func seriesKeyOf(item *model.MediaItem) string {
	return embyHash(seriesKeyBase(item))
}

// seriesKeyOf 带媒体库隔离：不同库里的同名剧集不会合并成同一个系列。
func (l *embyLibrary) seriesKeyOf(item *model.MediaItem) string {
	return embyHash(seriesKeyBase(item) + "@" + l.libraryOf(item))
}

func seriesNameOf(item *model.MediaItem) string {
	if item.ScrapedName != "" {
		return item.ScrapedName
	}
	if item.IsFolder {
		return strings.TrimSuffix(item.FileName, stdpath.Ext(item.FileName))
	}
	return strings.TrimSuffix(stdpath.Base(mediaFolderOf(item)), "/")
}

// seriesList 汇总剧集（按剧名去重）
func (l *embyLibrary) seriesList() []*embySeries {
	if l.seriesCache != nil {
		return l.seriesCache
	}
	index := map[string]*embySeries{}
	var order []string
	for i := range l.videos {
		it := &l.videos[i]
		if !isEmbySeriesItem(it) {
			continue
		}
		key := l.seriesKeyOf(it)
		s, ok := index[key]
		if !ok {
			s = &embySeries{Key: key, Name: seriesNameOf(it), Library: l.libraryOf(it), Cover: it.Cover}
			if len(it.ReleaseDate) >= 4 {
				s.Year, _ = strconv.Atoi(it.ReleaseDate[:4])
			}
			s.Overview = it.Plot
			index[key] = s
			order = append(order, key)
		}
		if s.Cover == "" {
			s.Cover = it.Cover
		}
		if s.Overview == "" {
			s.Overview = it.Plot
		}
		s.Items = append(s.Items, *it)
	}
	out := make([]*embySeries, 0, len(order))
	for _, k := range order {
		out = append(out, index[k])
	}
	l.seriesCache = out
	return out
}

func (l *embyLibrary) seriesByKey(key string) *embySeries {
	if l.seriesByKeyMap != nil {
		return l.seriesByKeyMap[key]
	}
	for _, s := range l.seriesList() {
		if s.Key == key {
			return s
		}
	}
	return nil
}

type embyEpisode struct {
	ID         string
	Item       *model.MediaItem
	Episode    model.EpisodeInfo
	Index      int
	Season     int
	SeriesKey  string
	SeriesName string
}

func parseEpisodeList(item *model.MediaItem) []model.EpisodeInfo {
	if item.Episodes == "" {
		return nil
	}
	var eps []model.EpisodeInfo
	if err := json.Unmarshal([]byte(item.Episodes), &eps); err != nil {
		return nil
	}
	return eps
}

// 季号兜底解析用的正则，规则与前端 episodeSeasonOf 保持一致：
// 第N季（中文数字）→ Season N → SxxEyy
var (
	seasonCNRe  = regexp.MustCompile(`第\s*([0-9]+|[一二三四五六七八九十百零两]+)\s*季`)
	seasonENRe  = regexp.MustCompile(`(?i)season[\s._-]*([0-9]{1,2})`)
	seasonSxxRe = regexp.MustCompile(`(?i)\bS([0-9]{1,2})E[0-9]{1,3}\b`)
)

var cnDigits = map[rune]int{
	'零': 0, '一': 1, '二': 2, '两': 2, '三': 3, '四': 4,
	'五': 5, '六': 6, '七': 7, '八': 8, '九': 9,
}

// chineseNumeral 解析「一 / 十二 / 二十三」这类中文数字，失败返回 0
func chineseNumeral(s string) int {
	total, current := 0, 0
	for _, ch := range s {
		if ch == '十' {
			if current == 0 {
				current = 1
			}
			total += current * 10
			current = 0
			continue
		}
		v, ok := cnDigits[ch]
		if !ok {
			return 0
		}
		current = v
	}
	return total + current
}

// seasonFromText 从选集标题 / 文件名推断季号，无法判断返回 0。
// 老数据没有 season 字段时（重扫前）Emby 侧靠它分季，
// 与前端展示保持一致，避免「网盘里分了两季、Emby 里全在第 1 季」。
func seasonFromText(text string) int {
	if text == "" {
		return 0
	}
	if m := seasonCNRe.FindStringSubmatch(text); len(m) == 2 {
		if n, err := strconv.Atoi(m[1]); err == nil && n > 0 {
			return n
		}
		if n := chineseNumeral(m[1]); n > 0 {
			return n
		}
	}
	if m := seasonENRe.FindStringSubmatch(text); len(m) == 2 {
		if n, err := strconv.Atoi(m[1]); err == nil && n > 0 {
			return n
		}
	}
	if m := seasonSxxRe.FindStringSubmatch(text); len(m) == 2 {
		if n, err := strconv.Atoi(m[1]); err == nil && n > 0 {
			return n
		}
	}
	return 0
}

// episodeSeasonOf 返回某一集的季号，优先级：
// 选集自带 season → 条目级 season → 标题/文件名里的季信息 → 第 1 季。
func episodeSeasonOf(item *model.MediaItem, ep model.EpisodeInfo) int {
	if ep.Season > 0 {
		return ep.Season
	}
	if item.Season > 0 {
		return item.Season
	}
	if n := seasonFromText(ep.Title); n > 0 {
		return n
	}
	if n := seasonFromText(ep.FileName); n > 0 {
		return n
	}
	return 1
}

func sortEpisodes(out []*embyEpisode) {
	sort.Slice(out, func(i, j int) bool {
		if out[i].Season != out[j].Season {
			return out[i].Season < out[j].Season
		}
		return out[i].Index < out[j].Index
	})
}

// episodesOf 返回某部剧（可按季过滤）的集列表，快照期已预构建索引。
func (l *embyLibrary) episodesOf(seriesKey string, season int) []*embyEpisode {
	if cached, ok := l.episodesCache[seriesKey]; ok {
		if season <= 0 {
			return cached
		}
		var out []*embyEpisode
		for _, ep := range cached {
			if ep.Season == season {
				out = append(out, ep)
			}
		}
		return out
	}
	var items []model.MediaItem
	seriesName := ""
	for i := range l.videos {
		it := &l.videos[i]
		if !isEmbySeriesItem(it) || l.seriesKeyOf(it) != seriesKey {
			continue
		}
		if seriesName == "" {
			seriesName = seriesNameOf(it)
		}
		items = append(items, *it)
	}
	return buildEmbyEpisodes(items, seriesKey, seriesName, season)
}

// parseEpisodeID 解析 Emby 集 ID。
//
// 现格式：ep-<itemID>-<season>-<num>；兼容旧格式 ep-<itemID>-<num>，
// 此时 season 返回 0，表示「未指定季」，调用方按任意季匹配。
// 多季合并成一条记录后，仅有集号无法唯一定位（S01E01 与 S02E01 同号），
// 所以新格式必须带季号；旧 ID 仍能解析，避免已缓存的客户端 ID 直接失效。
func parseEpisodeID(id string) (itemID uint, season, num int, ok bool) {
	parts := strings.Split(id, "-")
	if len(parts) != 3 && len(parts) != 4 {
		return 0, 0, 0, false
	}
	n, err := strconv.ParseUint(parts[1], 10, 64)
	if err != nil {
		return 0, 0, 0, false
	}
	num, err = strconv.Atoi(parts[len(parts)-1])
	if err != nil || num <= 0 {
		return 0, 0, 0, false
	}
	if len(parts) == 4 {
		season, _ = strconv.Atoi(parts[2])
	}
	return uint(n), season, num, true
}

func (l *embyLibrary) findEpisode(id string) *embyEpisode {
	itemID, wantSeason, num, ok := parseEpisodeID(id)
	if !ok {
		return nil
	}
	item, err := db.GetMediaItemByID(itemID)
	if err != nil || item.MediaType != model.MediaTypeVideo || !CanUserAccessItem(l.user, item) {
		return nil
	}
	return embyFindItemEpisode(item, id, wantSeason, num, l.seriesKeyOf(item), l.user)
}

func embyFindItemEpisode(item *model.MediaItem, id string, wantSeason, num int, seriesKey string, user *model.User) *embyEpisode {
	season := item.Season
	if season <= 0 {
		season = 1
	}
	if item.IsFolder {
		for i, ep := range parseEpisodeList(item) {
			n := ep.Index
			if n <= 0 {
				n = i + 1
			}
			s := episodeSeasonOf(item, ep)
			if n != num {
				continue
			}
			if wantSeason > 0 && s != wantSeason {
				continue
			}
			raw := embyEpisodePath(item, &ep)
			if raw == "" || !CanUserAccessPath(user, raw) {
				continue
			}
			return &embyEpisode{ID: id, Item: item, Episode: ep, Index: n, Season: s,
				SeriesKey: seriesKey, SeriesName: seriesNameOf(item)}
		}
		return nil
	}
	return &embyEpisode{ID: id, Item: item, Index: num, Season: season,
		SeriesKey: seriesKey, SeriesName: seriesNameOf(item)}
}

// resumeEpisodeID 根据「条目 + 集号」还原 Emby 集 ID。
//
// 续播记录里只存了集号，多季合并后可能出现同号（S01E01 / S02E01），
// 能唯一定位时补上季号；出现同号则退回旧的两段 ID（按任意季匹配，
// 与原行为一致），避免把续播位置错标到别的季。
func (l *embyLibrary) resumeEpisodeID(itemID uint, index int) string {
	it := l.videoByID[itemID]
	if it == nil && l.videoByID == nil {
		for i := range l.videos {
			if l.videos[i].ID == itemID {
				it = &l.videos[i]
				break
			}
		}
	}
	if it != nil && it.IsFolder {
		season := 0
		for i, ep := range parseEpisodeList(it) {
			n := ep.Index
			if n <= 0 {
				n = i + 1
			}
			if n != index {
				continue
			}
			s := episodeSeasonOf(it, ep)
			if season != 0 && s != season {
				// 同号集出现在不同季，无法从集号反推季号
				season = -1
				break
			}
			season = s
		}
		if season > 0 {
			return fmt.Sprintf("ep-%d-%d-%d", itemID, season, index)
		}
	}
	return fmt.Sprintf("ep-%d-%d", itemID, index)
}

// music 索引

type embyAlbum struct {
	Key    string
	Name   string
	Artist string
	Cover  string
	Year   int
	Items  []model.MediaItem
}

func albumArtistOf(item *model.MediaItem) string {
	if item.AlbumArtist != "" {
		return item.AlbumArtist
	}
	if item.Authors != "" {
		return item.Authors
	}
	return "Unknown Artist"
}

func albumKeyOf(item *model.MediaItem) string {
	album := item.AlbumName
	if album == "" {
		album = "Unknown Album"
	}
	return embyHash("album:" + strings.ToLower(albumArtistOf(item)) + "\x00" + strings.ToLower(album))
}

func artistKeyOf(item *model.MediaItem) string {
	return embyHash("artist:" + strings.ToLower(albumArtistOf(item)))
}

func (l *embyLibrary) albums() []*embyAlbum {
	if l.albumsCache != nil {
		return l.albumsCache
	}
	index := map[string]*embyAlbum{}
	var order []string
	for i := range l.music {
		it := &l.music[i]
		key := albumKeyOf(it)
		al, ok := index[key]
		if !ok {
			name := it.AlbumName
			if name == "" {
				name = "Unknown Album"
			}
			al = &embyAlbum{Key: key, Name: name, Artist: albumArtistOf(it), Cover: it.Cover}
			if len(it.ReleaseDate) >= 4 {
				al.Year, _ = strconv.Atoi(it.ReleaseDate[:4])
			}
			index[key] = al
			order = append(order, key)
		}
		if al.Cover == "" {
			al.Cover = it.Cover
		}
		al.Items = append(al.Items, *it)
	}
	out := make([]*embyAlbum, 0, len(order))
	for _, k := range order {
		out = append(out, index[k])
	}
	sort.Slice(out, func(i, j int) bool { return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name) })
	l.albumsCache = out
	return out
}

func (l *embyLibrary) albumByKey(key string) *embyAlbum {
	if l.albumByKeyMap != nil {
		return l.albumByKeyMap[key]
	}
	for _, a := range l.albums() {
		if a.Key == key {
			return a
		}
	}
	return nil
}
