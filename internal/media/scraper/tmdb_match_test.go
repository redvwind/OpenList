package scraper

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
)

// 成人结果必须被排除在搜索之外（此前 include_adult=true 导致成人片误刮）。
func TestDoTMDBSearchExcludeAdult(t *testing.T) {
	for _, endpoint := range []string{"movie", "tv", "multi"} {
		t.Run(endpoint, func(t *testing.T) {
			var got url.Values
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				got = r.URL.Query()
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"results":[]}`))
			}))
			defer srv.Close()

			s := &TMDBScraper{APIKey: "k", BaseURL: srv.URL, client: srv.Client()}
			if _, err := s.doTMDBSearch(endpoint, "Dune", "2021", "en-US"); err != nil {
				t.Fatalf("doTMDBSearch(%q) error: %v", endpoint, err)
			}
			if v := got.Get("include_adult"); v != "false" {
				t.Errorf("include_adult = %q, want %q", v, "false")
			}
		})
	}
}

// 只有年份+评分对得上、标题完全无关的命中必须被相似度地板拒绝，
// 即使原始 scoreMatch 分数足以越过兜底阈值。
func TestPickBestHitRejectsYearOnlyMatch(t *testing.T) {
	cases := []struct {
		name  string
		query string
		year  string
		hit   tmdbHit
	}{
		{
			name:  "unrelated english title same year high vote",
			query: "Dune",
			year:  "2021",
			hit:   tmdbHit{ID: 1, Title: "Some Adult Movie", ReleaseDate: "2021-01-01", VoteAverage: 9, MediaType: "movie"},
		},
		{
			name:  "unrelated chinese title same year high vote",
			query: "流浪地球",
			year:  "2019",
			hit:   tmdbHit{ID: 2, Title: "午夜凶铃", ReleaseDate: "2019-01-01", VoteAverage: 9, MediaType: "movie"},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if sim := bestTitleSimilarity(c.query, c.hit); sim >= titleSimilarityFloor {
				t.Fatalf("precondition: sim = %.2f, want < floor %.2f", sim, titleSimilarityFloor)
			}
			if _, _, _, ok := pickBestHit(c.query, c.year, []tmdbHit{c.hit}); ok {
				t.Errorf("pickBestHit accepted year-only match %q for query %q", c.hit.Title, c.query)
			}
		})
	}
}

// 首条不是最优时应挑后面真正匹配的那条；multi 端点的 person 命中应跳过。
func TestPickBestHitPicksLaterBetterHit(t *testing.T) {
	hits := []tmdbHit{
		{ID: 10, Name: "Dune", MediaType: "person"},
		{ID: 11, Title: "Dune Warriors", ReleaseDate: "2021-01-01", VoteAverage: 8, MediaType: "movie"},
		{ID: 12, Title: "Dune", ReleaseDate: "2021-10-22", VoteAverage: 8, MediaType: "movie"},
	}
	idx, _, _, ok := pickBestHit("Dune", "2021", hits)
	if !ok {
		t.Fatal("pickBestHit returned ok=false, want a hit")
	}
	if idx != 2 || hits[idx].ID != 12 {
		t.Errorf("pickBestHit idx = %d (id=%d), want idx 2 (id=12)", idx, hits[idx].ID)
	}
}

// 查询词与本地化标题语言不同时，原语言别名 original_* 对得上也应通过地板。
func TestPickBestHitOriginalTitleAlias(t *testing.T) {
	t.Run("original_title", func(t *testing.T) {
		hit := tmdbHit{
			ID:            129,
			Title:         "千与千寻",
			OriginalTitle: "千と千尋の神隠し",
			ReleaseDate:   "2001-07-20",
			VoteAverage:   8.5,
			MediaType:     "movie",
		}
		if _, _, sim, ok := pickBestHit("千と千尋の神隠し", "2001", []tmdbHit{hit}); !ok || sim < titleSimilarityFloor {
			t.Errorf("pickBestHit ok=%v sim=%.2f, want accepted via original_title", ok, sim)
		}
	})
	t.Run("original_name", func(t *testing.T) {
		hit := tmdbHit{
			ID:           95479,
			Name:         "咒术回战",
			OriginalName: "呪術廻戦",
			FirstAirDate: "2020-10-03",
			VoteAverage:  8.6,
			MediaType:    "tv",
		}
		if _, _, sim, ok := pickBestHit("呪術廻戦", "2020", []tmdbHit{hit}); !ok || sim < titleSimilarityFloor {
			t.Errorf("pickBestHit ok=%v sim=%.2f, want accepted via original_name", ok, sim)
		}
	})
	t.Run("english query chinese localized title", func(t *testing.T) {
		hit := tmdbHit{
			ID:            129,
			Title:         "千与千寻",
			OriginalTitle: "Spirited Away",
			ReleaseDate:   "2001-07-20",
			VoteAverage:   8.5,
			MediaType:     "movie",
		}
		if _, _, _, ok := pickBestHit("Spirited Away", "2001", []tmdbHit{hit}); !ok {
			t.Error("pickBestHit rejected english query matching original_title alias")
		}
	})
}

func TestTitleSimilarityGuards(t *testing.T) {
	// 无关英文标题：旧的公共字符占比会给出 0.5 上限，bigram Dice 应低于地板。
	if sim := titleSimilarity("Dune", "Some Adult Movie"); sim >= titleSimilarityFloor {
		t.Errorf("titleSimilarity(Dune, Some Adult Movie) = %.2f, want < %.2f", sim, titleSimilarityFloor)
	}
	// 短拉丁串包含是巧合，不应算包含命中。
	if sim := titleSimilarity("It", "Titanic"); sim >= titleSimilarityFloor {
		t.Errorf("titleSimilarity(It, Titanic) = %.2f, want < %.2f", sim, titleSimilarityFloor)
	}
	// 中文/阿拉伯数字差异的近似标题应通过地板。
	if sim := titleSimilarity("钢铁侠三", "钢铁侠3"); sim < titleSimilarityFloor {
		t.Errorf("titleSimilarity(钢铁侠三, 钢铁侠3) = %.2f, want >= %.2f", sim, titleSimilarityFloor)
	}
	// 2 字中文标题作为长标题前缀是可信包含。
	if sim := titleSimilarity("三体", "三体2：黑暗森林"); sim < 0.7 {
		t.Errorf("titleSimilarity(三体, 三体2：黑暗森林) = %.2f, want >= 0.7", sim)
	}
}

func TestPromoteHit(t *testing.T) {
	hits := []tmdbHit{{ID: 1}, {ID: 2}, {ID: 3}, {ID: 4}}
	promoteHit(hits, 2)
	want := []int{3, 1, 2, 4}
	for i, id := range want {
		if hits[i].ID != id {
			t.Fatalf("after promoteHit(2): hits[%d].ID = %d, want %d (full: %v)", i, hits[i].ID, id, hits)
		}
	}
	promoteHit(hits, 0)
	if hits[0].ID != 3 {
		t.Errorf("promoteHit(0) changed order: %v", hits)
	}
	promoteHit(hits, 99)
	if hits[0].ID != 3 {
		t.Errorf("promoteHit(99) changed order: %v", hits)
	}
}
