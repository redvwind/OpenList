package handles

import (
	"strings"
	"testing"
	"unicode/utf8"

	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/encoding/traditionalchinese"
	"golang.org/x/text/encoding/unicode"
	"golang.org/x/text/transform"
)

func encodeForTest(t *testing.T, enc transform.Transformer, s string) []byte {
	t.Helper()
	out, _, err := transform.Bytes(enc, []byte(s))
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	return out
}

const subtitleSampleSRT = "1\r\n00:01:03,596 --> 00:01:05,304\r\n" +
	"最让我好笑的是我的姐姐苔丝\r\n" +
	"The one who killed me the most was my mother's sister, Tessie.\r\n\r\n" +
	"2\r\n00:01:06,039 --> 00:01:08,709\r\n" +
	"我一直是几个姐妹中最有见识的\r\n"

const subtitleSampleBig5 = "1\r\n00:01:03,596 --> 00:01:05,304\r\n" +
	"這是我姐姐的故事，她一直是我們家最有見識的人\r\n" +
	"我們都說她是個好人，這是真的\r\n"

func TestNormalizeSubtitleUTF8(t *testing.T) {
	gbk := encodeForTest(t, simplifiedchinese.GBK.NewEncoder(), subtitleSampleSRT)
	big5 := encodeForTest(t, traditionalchinese.Big5.NewEncoder(), subtitleSampleBig5)
	utf16 := encodeForTest(t, unicode.UTF16(unicode.LittleEndian, unicode.UseBOM).NewEncoder(), subtitleSampleSRT)

	cases := []struct {
		name string
		in   []byte
		want string
	}{
		{"utf8 passthrough", []byte(subtitleSampleSRT), subtitleSampleSRT},
		{"utf8 bom stripped", append([]byte{0xEF, 0xBB, 0xBF}, subtitleSampleSRT...), subtitleSampleSRT},
		{"gbk", gbk, subtitleSampleSRT},
		{"big5", big5, subtitleSampleBig5},
		{"utf16le bom", utf16, subtitleSampleSRT},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := normalizeSubtitleUTF8(tc.in)
			if !utf8.Valid(got) {
				t.Fatalf("output not valid UTF-8: %q", got)
			}
			if string(got) != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestNormalizeSubtitleUTF8Mixed(t *testing.T) {
	// UTF-8 正文 + GBK 注释头（SrtEdit 导出文件常见形态）。
	var b strings.Builder
	header := encodeForTest(t, simplifiedchinese.GBK.NewEncoder(), ";本字幕文件用 SrtEdit 编辑制作\r\n")
	body := "[Script Info]\r\nTitle: test\r\n\r\n[Events]\r\n"
	for i := 0; i < 30; i++ {
		body += "Dialogue: 0,0:00:01.00,0:00:03.00,Default,,0,0,0,,这是中文台词，我们都说她是好人\r\n"
	}
	in := append(append([]byte{0xEF, 0xBB, 0xBF}, header...), body...)
	b.Write(in)
	got := string(normalizeSubtitleUTF8([]byte(b.String())))
	if !utf8.ValidString(got) {
		t.Fatalf("output not valid UTF-8")
	}
	if !strings.Contains(got, ";本字幕文件用 SrtEdit 编辑制作") {
		t.Fatalf("GBK header not repaired: %q", got[:120])
	}
	if strings.Count(got, "这是中文台词，我们都说她是好人") != 30 {
		t.Fatalf("UTF-8 body damaged")
	}
}
