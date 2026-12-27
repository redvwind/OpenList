package handles

import (
	"bytes"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/encoding/traditionalchinese"
	"golang.org/x/text/encoding/unicode"
	"golang.org/x/text/transform"
)

// 字幕源文件编码五花八门：ASSRT/SubHD 抓回的中文双语字幕里，
// UTF-16LE（带 BOM）、GBK/GB18030、Big5 占了近四成，还有少量
// “UTF-8 正文 + GBK 注释头”的混合文件。Emby 客户端（ExoPlayer 系）
// 按 UTF-8 解码外挂字幕，非 UTF-8 正文会整行变成替换符乱码。
// 因此入库与下发两处都统一转码为 UTF-8：入库保证仓库干净，
// 下发覆盖存量条目与 115 同目录 sidecar 文件。

var subtitleUTF8BOM = []byte{0xEF, 0xBB, 0xBF}

// normalizeSubtitleUTF8 把任意常见编码的字幕正文转成 UTF-8。
// 已是 UTF-8 时原样返回（仅剥 BOM）；无法判定时尽量保留原文。
func normalizeSubtitleUTF8(content []byte) []byte {
	if len(content) == 0 {
		return content
	}
	// UTF-16 带 BOM：ASS 文件最常见。
	if bytes.HasPrefix(content, []byte{0xFF, 0xFE}) || bytes.HasPrefix(content, []byte{0xFE, 0xFF}) {
		dec := unicode.UTF16(unicode.LittleEndian, unicode.UseBOM).NewDecoder()
		if out, _, err := transform.Bytes(dec, content); err == nil {
			return bytes.TrimPrefix(out, subtitleUTF8BOM)
		}
		return content
	}
	body := bytes.TrimPrefix(content, subtitleUTF8BOM)
	if utf8.Valid(body) {
		return body
	}
	// 在 GB18030 与 Big5 之间按常用字命中打分选一。
	gbText := decodeSubtitle(simplifiedchinese.GB18030.NewDecoder(), body)
	big5Text := decodeSubtitle(traditionalchinese.Big5.NewDecoder(), body)
	best := gbText
	dec := simplifiedchinese.GB18030.NewDecoder()
	if scoreSubtitleText(big5Text) > scoreSubtitleText(gbText) {
		best = big5Text
		dec = traditionalchinese.Big5.NewDecoder()
	}
	// 混合文件：多数行已是合法 UTF-8 中文、少数行（如注释头）不是。
	// 逐行保留合法行、只转码坏行，避免把 UTF-8 正文按 GBK 二次解坏。
	if repaired, ok := repairMixedSubtitle(body, dec); ok {
		return repaired
	}
	return []byte(best)
}

func decodeSubtitle(dec transform.Transformer, body []byte) string {
	out, _, err := transform.Bytes(dec, body)
	if err != nil {
		// transform 在出错时仍返回已转换部分，足够打分与兜底。
		return string(out)
	}
	return string(out)
}

// repairMixedSubtitle 处理 UTF-8 正文混入非 UTF-8 行的文件。
// 仅当合法 UTF-8 中文行占多数且坏行较少时才逐行修复。
func repairMixedSubtitle(body []byte, dec transform.Transformer) ([]byte, bool) {
	lines := bytes.SplitAfter(body, []byte("\n"))
	cjkValid, invalid := 0, 0
	for _, line := range lines {
		if utf8.Valid(line) {
			if containsCJK(string(line)) {
				cjkValid++
			}
		} else {
			invalid++
		}
	}
	if cjkValid <= 20 || invalid == 0 || invalid*10 >= len(lines)*3 {
		return nil, false
	}
	var buf bytes.Buffer
	buf.Grow(len(body))
	for _, line := range lines {
		if utf8.Valid(line) {
			buf.Write(line)
			continue
		}
		buf.WriteString(decodeSubtitle(dec, line))
	}
	return buf.Bytes(), true
}

func containsCJK(s string) bool {
	for _, r := range s {
		if r >= 0x4E00 && r <= 0x9FFF {
			return true
		}
	}
	return false
}

// subtitleCommonChars 简繁常用字表：正确解码的文本命中多，
// 错码解码（GBK↔Big5 互解）命中显著更少。
const subtitleCommonChars = "的了是我不在人们有来他这上着个地到大里说去子得也和那要下看天时过出小么起你都把好还多没为又可家学只以主会样年想生同老中十从自面前头道它后然走很像见两用她国动进成回什边作对开而己些现山民候经发工向事命给长水几义三声于高正妈手知全明条們來這著個裡說時麼還沒為學會樣從頭後見兩國動進對開現經發給長幾義聲於媽條"

var subtitleCommonSet = func() map[rune]bool {
	m := make(map[rune]bool, len(subtitleCommonChars))
	for _, r := range subtitleCommonChars {
		m[r] = true
	}
	return m
}()

func scoreSubtitleText(s string) int {
	score := 0
	for _, r := range s {
		switch {
		case subtitleCommonSet[r]:
			score += 3
		case r >= 0x4E00 && r <= 0x9FFF:
			score++
		case strings.ContainsRune("。，、；：？！《》「」『』…—·", r):
			score += 2
		case r == utf8.RuneError:
			score -= 20
		case r >= 0xE000 && r <= 0xF8FF:
			score -= 5
		}
	}
	return score
}
