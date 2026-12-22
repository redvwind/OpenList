package handles

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/OpenListTeam/OpenList/v4/internal/model"
)

// Emby 标签/类型输出。标签由条目元数据、media_info 与外挂字幕推导，
// 不持久化到 MediaItem，保证修改刮削字段或字幕文件后立即生效。

const (
	embyTagRegionMainland  = "中国大陆"
	embyTagRegionHKTw      = "港台"
	embyTagRegionJapan     = "日本"
	embyTagRegionKorea     = "韩国"
	embyTagRegionWest      = "欧美"
	embyTagSubtitleChinese = "中文字幕"
	embyTagClassic         = "经典"
	embyTag4K              = "4K"
	embyTagHDR             = "HDR"
	embyTagDV              = "DV"
	embyTagMandarinAudio   = "普通话原声"
	embyTagCantoneseAudio  = "粤语原声"
)

// splitMediaTags 拆分逗号/顿号/分号/竖线分隔的元数据字段。
func splitMediaTags(raw string) []string {
	parts := strings.FieldsFunc(raw, func(r rune) bool {
		switch r {
		case ',', '，', '、', ';', '；', '|':
			return true
		}
		return false
	})
	out := make([]string, 0, len(parts))
	seen := map[string]bool{}
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" || seen[p] {
			continue
		}
		seen[p] = true
		out = append(out, p)
	}
	return out
}

// normalizeLanguageToken 归一化语言代码：小写、去掉 BCP-47 地区后缀。
func normalizeLanguageToken(s string) string {
	t := strings.ToLower(strings.TrimSpace(s))
	t = strings.Trim(t, ". ")
	if i := strings.IndexAny(t, "-_"); i > 0 {
		t = t[:i]
	}
	return t
}

// embyGenresOf 把 MediaItem.Genre 拆成 Emby Genres 列表。
func embyGenresOf(item *model.MediaItem) []string {
	if item == nil {
		return nil
	}
	return splitMediaTags(item.Genre)
}

func languageDisplayName(code string, chineseDialect bool) string {
	norm := normalizeLanguageToken(code)
	switch norm {
	case "":
		return ""
	case "und", "unknown", "zxx", "mul":
		return ""
	case "zh", "zho", "chi", "chs", "hans", "hant", "cmn", "mandarin", "普通话", "国语", "华语":
		if chineseDialect {
			return "普通话"
		}
		return "中文"
	case "cn", "yue", "cantonese", "粤语", "广州话", "廣州話":
		return "粤语"
	case "en", "eng", "english", "英语":
		return "英语"
	case "ja", "jpn", "japanese", "日语":
		return "日语"
	case "ko", "kor", "korean", "韩语":
		return "韩语"
	case "fr", "fra", "fre", "french", "法语":
		return "法语"
	case "de", "deu", "ger", "german", "德语":
		return "德语"
	case "es", "spa", "spanish", "西班牙语":
		return "西班牙语"
	case "it", "ita", "italian", "意大利语":
		return "意大利语"
	case "ru", "rus", "russian", "俄语":
		return "俄语"
	case "pt", "por", "portuguese", "葡萄牙语":
		return "葡萄牙语"
	case "th", "tha", "thai", "泰语":
		return "泰语"
	case "hi", "hin", "hindi", "印地语":
		return "印地语"
	case "ar", "ara", "arabic", "阿拉伯语":
		return "阿拉伯语"
	case "sv", "swe", "瑞典语":
		return "瑞典语"
	case "da", "dan", "丹麦语":
		return "丹麦语"
	case "no", "nor", "nob", "挪威语":
		return "挪威语"
	case "nl", "nld", "dut", "荷兰语":
		return "荷兰语"
	case "pl", "pol", "波兰语":
		return "波兰语"
	case "tr", "tur", "土耳其语":
		return "土耳其语"
	default:
		if len([]rune(norm)) <= 3 {
			return strings.ToUpper(norm)
		}
		return code
	}
}

// deriveRegionTags 把 OriginCountries 映射为固定的地区标签。
func deriveRegionTags(countries string) []string {
	var out []string
	seen := map[string]bool{}
	add := func(tag string) {
		if tag == "" || seen[tag] {
			return
		}
		seen[tag] = true
		out = append(out, tag)
	}
	for _, c := range splitMediaTags(countries) {
		code := strings.ToUpper(strings.TrimSpace(c))
		switch code {
		case "CN":
			add(embyTagRegionMainland)
		case "HK", "TW", "MO":
			add(embyTagRegionHKTw)
		case "JP":
			add(embyTagRegionJapan)
		case "KR":
			add(embyTagRegionKorea)
		case "":
		default:
			add(embyTagRegionWest)
		}
	}
	return out
}

// mediaInfoAudioLanguages 返回 media_info 中音频轨的语言标记。
func mediaInfoAudioLanguages(raw string) []string {
	info, ok := parseEmbyMediaInfo(raw)
	if !ok {
		return nil
	}
	var out []string
	for _, st := range info.Streams {
		if !strings.EqualFold(strings.TrimSpace(st.Type), "audio") {
			continue
		}
		if lang := strings.TrimSpace(st.Language); lang != "" {
			out = append(out, lang)
		}
	}
	return out
}

// deriveAudioLanguageTags 优先使用 media_info 音轨语言，缺失时回落到 SpokenLanguages。
func deriveAudioLanguageTags(item *model.MediaItem, mediaInfo string) []string {
	langs := mediaInfoAudioLanguages(mediaInfo)
	var out []string
	seen := map[string]bool{}
	collect := func(list []string) {
		for _, lang := range list {
			name := languageDisplayName(lang, true)
			if name == "" || seen[name] {
				continue
			}
			seen[name] = true
			out = append(out, "音轨："+name)
		}
	}
	collect(langs)
	if len(out) == 0 && item != nil {
		collect(splitMediaTags(item.SpokenLanguages))
	}
	return out
}

// isChineseSubtitleLanguage 判断字幕语言标记是否中文（简/繁/通用）。
func isChineseSubtitleLanguage(lang string) bool {
	norm := subtitleLangNormalized(lang)
	if norm == "chi" || norm == "cht" {
		return true
	}
	tok := normalizeLanguageToken(lang)
	switch tok {
	case "zh", "zho", "chi", "chs", "cht", "cmn", "yue", "cn", "hans", "hant", "tw", "hk",
		"chinese", "中文", "简体", "繁体", "繁體", "简体中文", "繁体中文", "繁體中文", "中字", "普通话", "粤语":
		return true
	}
	return false
}

// mediaInfoHasChineseSubtitle 检查 media_info 是否包含中文内嵌/内封字幕轨。
func mediaInfoHasChineseSubtitle(raw string) bool {
	info, ok := parseEmbyMediaInfo(raw)
	if !ok {
		return false
	}
	for _, st := range info.Streams {
		if !strings.EqualFold(strings.TrimSpace(st.Type), "subtitle") {
			continue
		}
		if isChineseSubtitleLanguage(st.Language) {
			return true
		}
	}
	return false
}

// externalSubtitlesHaveChinese 检查外挂字幕中是否存在中文轨。
func externalSubtitlesHaveChinese(subs []externalSubtitle) bool {
	for _, sub := range subs {
		if isChineseSubtitleLanguage(sub.Language) || isChineseSubtitleLanguage(sub.DisplayTitle) {
			return true
		}
	}
	return false
}

func deriveDecadeTag(releaseDate string) string {
	d := strings.TrimSpace(releaseDate)
	if len(d) < 4 {
		return ""
	}
	year, err := strconv.Atoi(d[:4])
	if err != nil || year < 1800 || year > 2200 {
		return ""
	}
	return fmt.Sprintf("%d年代", year/10*10)
}

var qualityTokenRe = regexp.MustCompile(`[a-zA-Z0-9]+`)

// deriveQualityTags 从文件名与 media_info 分辨率推导 4K/HDR/DV 标签。
func deriveQualityTags(mediaInfo string, names ...string) []string {
	has4K, hasHDR, hasDV := false, false, false
	for _, name := range names {
		lower := strings.ToLower(name)
		if strings.Contains(lower, "dolby") && strings.Contains(lower, "vision") {
			hasDV = true
		}
		for _, tok := range qualityTokenRe.FindAllString(lower, -1) {
			switch tok {
			case "4k", "2160p", "uhd", "8k", "4320p":
				has4K = true
			case "hdr", "hdr10", "hdr10plus", "hlg":
				hasHDR = true
			case "dv", "dovi", "dolbyvision":
				hasDV = true
			}
			if strings.HasPrefix(tok, "hdr") {
				hasHDR = true
			}
		}
	}
	if info, ok := parseEmbyMediaInfo(mediaInfo); ok {
		for _, st := range info.Streams {
			if !strings.EqualFold(strings.TrimSpace(st.Type), "video") {
				continue
			}
			if st.Width >= 3800 || st.Height >= 2000 {
				has4K = true
			}
			hdr := strings.ToLower(strings.TrimSpace(st.HDR))
			transfer := strings.ToLower(strings.TrimSpace(st.ColorTransfer))
			if hdr != "" || strings.Contains(hdr, "dolby") || strings.Contains(hdr, "dv") {
				hasHDR = true
			}
			if strings.Contains(hdr, "dolby") || strings.Contains(hdr, "dovi") || strings.Contains(hdr, "dv") {
				hasDV = true
			}
			if transfer == "smpte2084" || transfer == "arib-std-b67" || strings.Contains(transfer, "hdr") {
				hasHDR = true
			}
			if st.DolbyVision {
				hasHDR = true
				hasDV = true
			}
		}
	}
	var out []string
	if has4K {
		out = append(out, embyTag4K)
	}
	if hasHDR {
		out = append(out, embyTagHDR)
	}
	if hasDV {
		out = append(out, embyTagDV)
	}
	return out
}

func isMandarinToken(tok string) bool {
	switch normalizeLanguageToken(tok) {
	case "cmn", "zh", "zho", "mandarin", "普通话", "国语", "华语":
		return true
	}
	return false
}

func isCantoneseToken(tok string) bool {
	switch normalizeLanguageToken(tok) {
	case "cn", "yue", "cantonese", "粤语", "广州话", "廣州話":
		return true
	}
	return false
}

// deriveSceneTags 推导「原声」场景标签：只允许 普通话原声 / 粤语原声。
// 依据 TMDB original_language（zh=普通话、cn=粤语）、spoken_languages 与
// media_info 音轨代码（cmn/yue）。无法确定时宁可不打标签，尤其不能误标普通话原声。
func deriveSceneTags(item *model.MediaItem, mediaInfo string) []string {
	if item == nil {
		return nil
	}
	orig := normalizeLanguageToken(item.OriginalLanguage)

	hasMandarinEvidence, hasCantoneseEvidence := false, false
	for _, tok := range splitMediaTags(item.SpokenLanguages) {
		if isMandarinToken(tok) {
			hasMandarinEvidence = true
		}
		if isCantoneseToken(tok) {
			hasCantoneseEvidence = true
		}
	}
	for _, lang := range mediaInfoAudioLanguages(mediaInfo) {
		// 音轨代码只认明确的 cmn / yue（及其方言名称）；
		// chi/zho 这类通用中文代码不足以判定普通话原声。
		norm := normalizeLanguageToken(lang)
		switch norm {
		case "cmn":
			hasMandarinEvidence = true
		case "yue":
			hasCantoneseEvidence = true
		default:
			if isMandarinToken(norm) && norm != "zh" && norm != "zho" {
				hasMandarinEvidence = true
			}
			if isCantoneseToken(norm) && norm != "cn" {
				hasCantoneseEvidence = true
			}
		}
	}

	switch orig {
	case "zh", "cmn":
		// TMDB 明确标记 zh=普通话；但若所有旁证都只指向粤语，说明元数据冲突，按不确定处理。
		if hasCantoneseEvidence && !hasMandarinEvidence {
			return nil
		}
		return []string{embyTagMandarinAudio}
	case "cn", "yue":
		return []string{embyTagCantoneseAudio}
	case "", "und", "unknown", "chi", "zho", "chs":
		if hasMandarinEvidence && !hasCantoneseEvidence {
			return []string{embyTagMandarinAudio}
		}
		if hasCantoneseEvidence && !hasMandarinEvidence {
			return []string{embyTagCantoneseAudio}
		}
		return nil
	default:
		// 明确非中文原语言：不输出中文原声场景标签
		return nil
	}
}

// deriveEmbyTags 汇总条目的全部 Emby 标签。
// extraNames 用于补充文件名（如剧集单集文件名）以推导画质标签。
func deriveEmbyTags(item *model.MediaItem, mediaInfo string, externalSubs []externalSubtitle, extraNames ...string) []string {
	if item == nil {
		return nil
	}
	var out []string
	seen := map[string]bool{}
	add := func(tag string) {
		tag = strings.TrimSpace(tag)
		if tag == "" || seen[tag] {
			return
		}
		seen[tag] = true
		out = append(out, tag)
	}

	for _, t := range deriveRegionTags(item.OriginCountries) {
		add(t)
	}
	if name := languageDisplayName(item.OriginalLanguage, false); name != "" {
		add("原语言：" + name)
	}
	for _, t := range deriveAudioLanguageTags(item, mediaInfo) {
		add(t)
	}
	if mediaInfoHasChineseSubtitle(mediaInfo) || externalSubtitlesHaveChinese(externalSubs) {
		add(embyTagSubtitleChinese)
	}
	if d := deriveDecadeTag(item.ReleaseDate); d != "" {
		add(d)
	}
	names := make([]string, 0, len(extraNames)+1)
	if item.FileName != "" {
		names = append(names, item.FileName)
	}
	names = append(names, extraNames...)
	for _, t := range deriveQualityTags(mediaInfo, names...) {
		add(t)
	}
	for _, mt := range splitMediaTags(item.ManualTags) {
		if strings.EqualFold(mt, "classic") || mt == embyTagClassic {
			add(embyTagClassic)
			continue
		}
		add(mt)
	}
	for _, t := range deriveSceneTags(item, mediaInfo) {
		add(t)
	}
	return out
}
