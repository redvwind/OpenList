package _115_open

import (
	"net/http"
	"testing"
	"time"

	"github.com/OpenListTeam/OpenList/v4/internal/model"
)

func TestLinkCacheHitAndExpiry(t *testing.T) {
	d := &Open115{}
	link := &model.Link{
		URL:    "https://example.test/file",
		Header: http.Header{"User-Agent": []string{"ua-a"}},
	}
	d.setCachedLink("pc1", "ua-a", link)

	got, ok := d.getCachedLink("pc1", "ua-a")
	if !ok {
		t.Fatal("expected cache hit")
	}
	if got.URL != link.URL || got.Header.Get("User-Agent") != "ua-a" {
		t.Fatalf("cached link = %+v", got)
	}
	// 返回的是副本，修改不应影响缓存中的原值
	got.URL = "mutated"
	got.Header.Set("User-Agent", "mutated")
	again, ok := d.getCachedLink("pc1", "ua-a")
	if !ok {
		t.Fatal("expected cache hit after mutation")
	}
	if again.URL != link.URL || again.Header.Get("User-Agent") != "ua-a" {
		t.Fatalf("cache was mutated: %+v", again)
	}

	// 不同 UA 不命中
	if _, ok := d.getCachedLink("pc1", "ua-b"); ok {
		t.Fatal("different UA should not hit cache")
	}
	// 不同 pc 不命中
	if _, ok := d.getCachedLink("pc2", "ua-a"); ok {
		t.Fatal("different pc should not hit cache")
	}

	// 过期条目返回 miss 并被惰性删除
	d.setCachedLink("pc-expired", "ua-a", link)
	key := linkCacheKey("pc-expired", "ua-a")
	d.linkCache.Store(key, &cachedLinkEntry{
		link:      cloneLink(link),
		expiresAt: time.Now().Add(-time.Second),
	})
	if _, ok := d.getCachedLink("pc-expired", "ua-a"); ok {
		t.Fatal("expired entry should miss")
	}
	if _, exists := d.linkCache.Load(key); exists {
		t.Fatal("expired entry should be evicted on access")
	}
}
