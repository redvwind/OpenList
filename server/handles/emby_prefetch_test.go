package handles

import (
	"context"
	"net/http"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/OpenListTeam/OpenList/v4/internal/model"
)

func TestEmbyPrefetchDedupesSamePathAndUA(t *testing.T) {
	var calls atomic.Int32
	old := embyPrefetchLink
	embyPrefetchLink = func(ctx context.Context, path string, args model.LinkArgs) error {
		if path != "/115/MuseMedia/Movies/Prefetch Test (2026)/movie.mkv" {
			return nil // 其他测试的 PlaybackInfo 预取不计入
		}
		calls.Add(1)
		if args.Header.Get("User-Agent") != "Moonfin/Test" {
			t.Errorf("prefetch UA = %q, want request UA (link cache is UA-keyed)", args.Header.Get("User-Agent"))
		}
		if !args.Redirect {
			t.Errorf("prefetch should request redirect link like embyStream")
		}
		return nil
	}
	defer func() { embyPrefetchLink = old }()

	header := http.Header{"User-Agent": []string{"Moonfin/Test"}}
	path := "/115/MuseMedia/Movies/Prefetch Test (2026)/movie.mkv"
	embyPrefetchSeen.Delete(path + "\x00Moonfin/Test")
	// 详情 + PlaybackInfo 连发：只应真正取链一次
	embyPrefetchLinkAsync(path, "192.0.2.1", header, embyPrefetchPriorityHigh)
	embyPrefetchLinkAsync(path, "192.0.2.1", header, embyPrefetchPriorityHigh)
	embyPrefetchLinkAsync(path, "192.0.2.1", header, embyPrefetchPriorityHigh)

	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) && calls.Load() == 0 {
		// 队列满时预取会被丢弃并释放去重位，稍后重试即可
		embyPrefetchLinkAsync(path, "192.0.2.1", header, embyPrefetchPriorityHigh)
		time.Sleep(50 * time.Millisecond)
	}
	// 给潜在的重复 goroutine 留出暴露时间
	time.Sleep(200 * time.Millisecond)
	if got := calls.Load(); got != 1 {
		t.Fatalf("prefetch link calls = %d, want 1", got)
	}
}

func TestPrefetchCacheBound(t *testing.T) {
	cache := prefetchCache{entries: make(map[string]time.Time)}
	now := time.Now()
	for i := 0; i < embyPrefetchMaxSeen; i++ {
		cache.reserve("/movie\x00"+strconv.Itoa(i), now)
	}
	if !cache.reserve("new", now) || cache.reserve("new", now) || len(cache.entries) != embyPrefetchMaxSeen {
		t.Fatal("full cache must evict one entry and deduplicate its replacement")
	}
	cache.reserve("later", now.Add(embyPrefetchDedupeTTL))
	if len(cache.entries) != 1 {
		t.Fatalf("expired entries remain: %d", len(cache.entries))
	}
}

// 推测性延迟预取清理：目标集保留（不分 UA），其他延迟任务丢弃并
// 释放去重位，非延迟任务不受影响，幸存者保持原序。
func TestEmbyPrefetchDropDelayedExcept(t *testing.T) {
	now := time.Now()
	mk := func(path, ua string, priority int, delayed bool) embyPrefetchJob {
		key := path + "\x00" + ua
		embyPrefetchSeen.mu.Lock()
		embyPrefetchSeen.entries[key] = now.Add(embyPrefetchDedupeTTL)
		embyPrefetchSeen.mu.Unlock()
		// notBefore 设远期，避免常驻 worker 把测试任务取走执行
		return embyPrefetchJob{path: path, key: key, priority: priority,
			delayed: delayed, notBefore: now.Add(time.Hour)}
	}
	jobs := []embyPrefetchJob{
		mk("/share/E01.mkv", "Filmly/Test", embyPrefetchPriorityHigh, true),
		mk("/share/E02.mkv", "Filmly/Test", embyPrefetchPriorityHigh, true),
		mk("/share/E01.mkv", "Moonfin/Test", embyPrefetchPriorityHigh, true),
		mk("/share/E03.mkv", "Filmly/Test", embyPrefetchPriorityHigh, false),
		mk("/115/movie.mkv", "Filmly/Test", embyPrefetchPriorityLow, false),
	}
	embyPrefetchQueueMu.Lock()
	saved := embyPrefetchQueue
	embyPrefetchQueue = append([]embyPrefetchJob{}, jobs...)
	embyPrefetchDropDelayedExceptLocked("/share/E01.mkv")
	got := append([]embyPrefetchJob{}, embyPrefetchQueue...)
	embyPrefetchQueue = saved
	embyPrefetchQueueMu.Unlock()
	defer func() {
		for _, job := range jobs {
			embyPrefetchSeen.Delete(job.key)
		}
	}()

	want := []string{jobs[0].key, jobs[2].key, jobs[3].key, jobs[4].key}
	if len(got) != len(want) {
		t.Fatalf("survivors = %d, want %d (%v)", len(got), len(want), got)
	}
	for i, key := range want {
		if got[i].key != key {
			t.Fatalf("survivor[%d] = %q, want %q", i, got[i].key, key)
		}
	}
	embyPrefetchSeen.mu.Lock()
	defer embyPrefetchSeen.mu.Unlock()
	if _, ok := embyPrefetchSeen.entries[jobs[1].key]; ok {
		t.Fatal("dropped job must release its dedupe reservation")
	}
	for _, key := range want {
		if _, ok := embyPrefetchSeen.entries[key]; !ok {
			t.Fatalf("survivor %q lost its dedupe reservation", key)
		}
	}
}

// 普通失败进入失败冷却（不释放去重位连发重试），被取消才释放。
func TestEmbyPrefetchFinishFailed(t *testing.T) {
	now := time.Now()
	job := embyPrefetchJob{key: "/share/fail.mkv\x00Filmly/Test", reserved: now}
	embyPrefetchSeen.mu.Lock()
	embyPrefetchSeen.entries[job.key] = now.Add(embyPrefetchDedupeTTL)
	embyPrefetchSeen.mu.Unlock()
	defer embyPrefetchSeen.Delete(job.key)

	embyPrefetchFinishFailed(job, false)
	embyPrefetchSeen.mu.Lock()
	expiry, ok := embyPrefetchSeen.entries[job.key]
	embyPrefetchSeen.mu.Unlock()
	if !ok {
		t.Fatal("ordinary failure must keep dedupe reservation for cooldown")
	}
	if expiry.Before(now.Add(time.Minute)) || expiry.After(now.Add(embyPrefetchFailTTL+time.Minute)) {
		t.Fatalf("cooldown expiry = %v, want about now+%v", expiry, embyPrefetchFailTTL)
	}

	embyPrefetchFinishFailed(job, true)
	embyPrefetchSeen.mu.Lock()
	_, ok = embyPrefetchSeen.entries[job.key]
	embyPrefetchSeen.mu.Unlock()
	if ok {
		t.Fatal("cancelled prefetch must release its dedupe reservation")
	}
}

// 高优先级（播放意图）到达时取消正在执行的低优先级详情预取，
// 不等它取链完成才让出 worker 与 115 限速配额。
func TestEmbyPrefetchHighCancelsRunningLow(t *testing.T) {
	old := embyPrefetchLink
	defer func() { embyPrefetchLink = old }()
	lowPath := "/115/MuseMedia/Movies/Cancel Low (2026)/movie.mkv"
	highPath := "/115/MuseMedia/Movies/Cancel High (2026)/movie.mkv"
	lowStarted := make(chan struct{}, 1)
	lowCancelled := make(chan struct{}, 1)
	highDone := make(chan struct{}, 1)
	embyPrefetchLink = func(ctx context.Context, path string, args model.LinkArgs) error {
		switch path {
		case lowPath:
			lowStarted <- struct{}{}
			<-ctx.Done()
			lowCancelled <- struct{}{}
			return ctx.Err()
		case highPath:
			highDone <- struct{}{}
			return nil
		}
		return nil
	}
	header := http.Header{"User-Agent": []string{"Filmly/Test"}}
	embyPrefetchSeen.Delete(lowPath + "\x00Filmly/Test")
	embyPrefetchSeen.Delete(highPath + "\x00Filmly/Test")
	embyPrefetchLinkAsync(lowPath, "192.0.2.1", header, embyPrefetchPriorityLow)
	select {
	case <-lowStarted:
	case <-time.After(10 * time.Second):
		t.Fatal("low prefetch did not start")
	}
	embyPrefetchLinkAsync(highPath, "192.0.2.1", header, embyPrefetchPriorityHigh)
	select {
	case <-lowCancelled:
	case <-time.After(5 * time.Second):
		t.Fatal("running low prefetch was not cancelled by high priority")
	}
	select {
	case <-highDone:
	case <-time.After(5 * time.Second):
		t.Fatal("high prefetch did not run after cancelling low")
	}
}
