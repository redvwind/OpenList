package handles

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/OpenListTeam/OpenList/v4/internal/conf"
	"github.com/OpenListTeam/OpenList/v4/internal/model"
)

func TestLazyReceiveTargetPath(t *testing.T) {
	const mount = "/115/share-mount"
	cases := []struct {
		name      string
		shareCode string
		rawPath   string
		want      string
	}{
		{
			name:      "nested",
			shareCode: "abc123",
			rawPath:   "/115/share-mount/电影/2024/片名.mkv",
			want:      "/115/_Inbox/lazy-receive/abc123/f12b3cd80fcd0628/片名.mkv",
		},
		{
			name:      "root file",
			shareCode: "abc123",
			rawPath:   "/115/share-mount/movie.mkv",
			want:      "/115/_Inbox/lazy-receive/abc123/cdb4ee2aea69cc6a/movie.mkv",
		},
		{
			name:      "special chars preserved",
			shareCode: "abc123",
			rawPath:   "/115/share-mount/A B/Movie [2024] (1080p) #1 & 100% + 'x'.mkv",
			want:      "/115/_Inbox/lazy-receive/abc123/fea4c5ce720c1d6a/Movie [2024] (1080p) #1 & 100% + 'x'.mkv",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := lazyReceiveTargetPath(defaultEmbyLazyReceiveBase, mount, tc.shareCode, tc.rawPath)
			if err != nil {
				t.Fatalf("lazyReceiveTargetPath() error = %v", err)
			}
			if got != tc.want {
				t.Errorf("lazyReceiveTargetPath() = %q, want %q", got, tc.want)
			}
		})
	}

	if _, err := lazyReceiveTargetPath(defaultEmbyLazyReceiveBase, mount, "abc123", "/115/Other/file.mkv"); err == nil {
		t.Errorf("lazyReceiveTargetPath() outside mount: want error, got nil")
	}
	if _, err := lazyReceiveTargetPath(defaultEmbyLazyReceiveBase, mount, "", mount+"/file.mkv"); err == nil {
		t.Errorf("lazyReceiveTargetPath() empty shareCode: want error, got nil")
	}
}

func testLazyReceiveDeps(received *atomic.Bool, receiveCalls *atomic.Int32, receiveErr error) lazyReceiveDeps {
	return lazyReceiveDeps{
		getExisting: func(ctx context.Context, path string) (model.Obj, error) {
			if received.Load() {
				return &model.Object{ID: "dst", Name: "file.mkv", Size: 100}, nil
			}
			return nil, errors.New("not found")
		},
		getSource: func(ctx context.Context, rawPath string) (model.Obj, error) {
			return &model.Object{ID: "src-fid", Name: "file.mkv", Size: 100}, nil
		},
		makeDir: func(ctx context.Context, path string) error { return nil },
		resolveTarget: func(ctx context.Context, path string) (model.Obj, error) {
			return &model.Object{ID: "cid", Name: "lazy-receive", IsFolder: true}, nil
		},
		shareReceive: func(ctx context.Context, shareCode, receiveCode string, fileIDs []string, cid string) error {
			receiveCalls.Add(1)
			if receiveErr != nil {
				return receiveErr
			}
			received.Store(true)
			return nil
		},
		pollInterval: time.Millisecond,
		pollTimeout:  time.Second,
		base:         defaultEmbyLazyReceiveBase,
	}
}

func TestLazyReceiveFileConcurrentDedupe(t *testing.T) {
	const mount = "/115/share-mount"
	rawPath := mount + "/dir/file.mkv"
	want := "/115/_Inbox/lazy-receive/cc1/2b64c6d9afd8a34e/file.mkv"

	var received atomic.Bool
	var receiveCalls atomic.Int32
	started := make(chan struct{})
	release := make(chan struct{})
	deps := testLazyReceiveDeps(&received, &receiveCalls, nil)
	deps.shareReceive = func(ctx context.Context, shareCode, receiveCode string, fileIDs []string, cid string) error {
		receiveCalls.Add(1)
		close(started)
		<-release
		received.Store(true)
		return nil
	}

	const workers = 8
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	results := make(chan string, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			got, err := lazyReceiveFile(context.Background(), rawPath, mount, "cc1", "rc", deps)
			if err != nil {
				errs <- err
				return
			}
			results <- got
		}()
	}

	<-started
	// 给其余 goroutine 时间进入同一 singleflight 等待队列。
	time.Sleep(50 * time.Millisecond)
	close(release)
	wg.Wait()
	close(errs)
	close(results)

	for err := range errs {
		t.Fatalf("lazyReceiveFile() error = %v", err)
	}
	count := 0
	for got := range results {
		count++
		if got != want {
			t.Errorf("lazyReceiveFile() = %q, want %q", got, want)
		}
	}
	if count != workers {
		t.Errorf("got %d results, want %d", count, workers)
	}
	if got := receiveCalls.Load(); got != 1 {
		t.Errorf("shareReceive called %d times, want 1", got)
	}
}

func TestLazyReceiveFileFailureNotCached(t *testing.T) {
	const mount = "/115/share-mount"
	rawPath := mount + "/dir/file.mkv"

	var received atomic.Bool
	var receiveCalls atomic.Int32
	firstErr := errors.New("boom")
	deps := testLazyReceiveDeps(&received, &receiveCalls, nil)
	deps.shareReceive = func(ctx context.Context, shareCode, receiveCode string, fileIDs []string, cid string) error {
		if receiveCalls.Add(1) == 1 {
			return firstErr
		}
		received.Store(true)
		return nil
	}

	if _, err := lazyReceiveFile(context.Background(), rawPath, mount, "cc2", "rc", deps); err == nil {
		t.Fatalf("first lazyReceiveFile() error = nil, want failure")
	}
	if got := receiveCalls.Load(); got != 1 {
		t.Fatalf("shareReceive called %d times after failure, want 1 (no retry within one call)", got)
	}

	// 第二次调用应重新尝试 receive，而不是复用上一次失败结果。
	got, err := lazyReceiveFile(context.Background(), rawPath, mount, "cc2", "rc", deps)
	if err != nil {
		t.Fatalf("second lazyReceiveFile() error = %v, want success", err)
	}
	want := "/115/_Inbox/lazy-receive/cc2/2b64c6d9afd8a34e/file.mkv"
	if got != want {
		t.Errorf("second lazyReceiveFile() = %q, want %q", got, want)
	}
	if got := receiveCalls.Load(); got != 2 {
		t.Errorf("shareReceive called %d times after retry, want 2", got)
	}
}

func TestLazyReceiveFileReusesExisting(t *testing.T) {
	const mount = "/115/share-mount"
	rawPath := mount + "/dir/file.mkv"
	want := "/115/_Inbox/lazy-receive/cc3/2b64c6d9afd8a34e/file.mkv"

	var received atomic.Bool
	received.Store(true)
	var receiveCalls atomic.Int32
	// 快路径不预查已落盘：重复 receive 被 115 拒绝后一次列表确认复用。
	deps := testLazyReceiveDeps(&received, &receiveCalls, errors.New("already exists"))

	got, err := lazyReceiveFile(context.Background(), rawPath, mount, "cc3", "rc", deps)
	if err != nil {
		t.Fatalf("lazyReceiveFile() error = %v", err)
	}
	if got != want {
		t.Errorf("lazyReceiveFile() = %q, want %q", got, want)
	}
	if n := receiveCalls.Load(); n != 1 {
		t.Errorf("shareReceive called %d times for existing target, want 1 (fast path, no pre-check)", n)
	}
}

func TestLazyReceiveFallbackViaOpsMount(t *testing.T) {
	setupEmbySecurityTest(t)
	setEmbySecuritySetting(conf.Media115OpsMount, "/115-ops")
	const mount = "/115/share-mount"
	rawPath := mount + "/dir/file.mkv"
	var received atomic.Bool
	var receiveCalls atomic.Int32
	deps := testLazyReceiveDeps(&received, &receiveCalls, nil)
	deps.base = "/115/MuseMedia/_Inbox/lazy-receive"
	deps.resolveTarget = func(ctx context.Context, path string) (model.Obj, error) {
		if len(path) >= 5 && path[:5] == "/115/" {
			return nil, errors.New("code: 0, message: ")
		}
		return &model.Object{ID: "cid", Name: "lazy-receive", IsFolder: true}, nil
	}
	deps.makeDir = func(ctx context.Context, path string) error {
		if len(path) >= 5 && path[:5] == "/115/" {
			return errors.New("code: 0, message: ")
		}
		return nil
	}
	got, err := lazyReceiveFile(context.Background(), rawPath, mount, "cc4", "rc", deps)
	if err != nil {
		t.Fatalf("lazyReceiveFile() error = %v", err)
	}
	want := "/115-ops/MuseMedia/_Inbox/lazy-receive/cc4/2b64c6d9afd8a34e/file.mkv"
	if got != want {
		t.Errorf("lazyReceiveFile() = %q, want %q", got, want)
	}
}

func TestLazyReceiveFallbackCookieOnly(t *testing.T) {
	setupEmbySecurityTest(t)
	setEmbySecuritySetting(conf.Media115OpsMount, "/115")
	if got := lazyReceiveFallbackBase("/115/MuseMedia/_Inbox/lazy-receive"); got != "" {
		t.Errorf("cookie-only fallback = %q, want empty", got)
	}
	setEmbySecuritySetting(conf.Media115OpsMount, "/115-ops")
	if got := lazyReceiveFallbackBase("/115/MuseMedia/_Inbox/lazy-receive"); got != "/115-ops/MuseMedia/_Inbox/lazy-receive" {
		t.Errorf("dual-mount fallback = %q", got)
	}
}

// 115 转存把 .MP4 落盘为 .mp4：轮询必须大小写不敏感并返回实际路径，
// 否则文件已落盘却永远等不到，客户端超时后重试又撞重复转存报错。
func TestLazyReceiveLandedCaseVariant(t *testing.T) {
	const mount = "/115/share-mount"
	rawPath := mount + "/dir/file.MP4"
	want := "/115/_Inbox/lazy-receive/cc5/2b64c6d9afd8a34e/file.mp4"

	var received atomic.Bool
	var receiveCalls atomic.Int32
	deps := testLazyReceiveDeps(&received, &receiveCalls, nil)
	deps.getSource = func(ctx context.Context, rawPath string) (model.Obj, error) {
		return &model.Object{ID: "src-fid", Name: "file.MP4", Size: 100}, nil
	}
	deps.getExisting = func(ctx context.Context, path string) (model.Obj, error) {
		return nil, errors.New("not found")
	}
	deps.listDir = func(ctx context.Context, path string) ([]model.Obj, error) {
		if !received.Load() {
			return nil, nil
		}
		return []model.Obj{&model.Object{ID: "dst", Name: "file.mp4", Size: 100}}, nil
	}

	got, err := lazyReceiveFile(context.Background(), rawPath, mount, "cc5", "rc", deps)
	if err != nil {
		t.Fatalf("lazyReceiveFile() error = %v", err)
	}
	if got != want {
		t.Errorf("lazyReceiveFile() = %q, want %q", got, want)
	}
	if n := receiveCalls.Load(); n != 1 {
		t.Errorf("shareReceive called %d times, want 1", n)
	}
}

// 已落盘为小写扩展名时，重复 receive 报错后大小写不敏感复用。
func TestLazyReceiveReusesLandedCaseVariant(t *testing.T) {
	const mount = "/115/share-mount"
	rawPath := mount + "/dir/file.MP4"
	want := "/115/_Inbox/lazy-receive/cc6/2b64c6d9afd8a34e/file.mp4"

	var received atomic.Bool
	var receiveCalls atomic.Int32
	deps := testLazyReceiveDeps(&received, &receiveCalls, errors.New("already exists"))
	deps.getSource = func(ctx context.Context, rawPath string) (model.Obj, error) {
		return &model.Object{ID: "src-fid", Name: "file.MP4", Size: 100}, nil
	}
	deps.getExisting = func(ctx context.Context, path string) (model.Obj, error) {
		return nil, errors.New("not found")
	}
	deps.listDir = func(ctx context.Context, path string) ([]model.Obj, error) {
		return []model.Obj{&model.Object{ID: "dst", Name: "file.mp4", Size: 100}}, nil
	}

	got, err := lazyReceiveFile(context.Background(), rawPath, mount, "cc6", "rc", deps)
	if err != nil {
		t.Fatalf("lazyReceiveFile() error = %v", err)
	}
	if got != want {
		t.Errorf("lazyReceiveFile() = %q, want %q", got, want)
	}
	if n := receiveCalls.Load(); n != 1 {
		t.Errorf("shareReceive called %d times for landed variant, want 1 (fast path)", n)
	}
}

type fakeLazyDirLister struct {
	children map[string][]model.Obj
	made     []string
}

func (f *fakeLazyDirLister) List(ctx context.Context, dir model.Obj, args model.ListArgs) ([]model.Obj, error) {
	return f.children[dir.GetID()], nil
}

func (f *fakeLazyDirLister) MakeDir(ctx context.Context, parentDir model.Obj, dirName string) (model.Obj, error) {
	f.made = append(f.made, parentDir.GetID()+"/"+dirName)
	obj := &model.Object{ID: "cid-" + dirName, Name: dirName, IsFolder: true}
	f.children[parentDir.GetID()] = append(f.children[parentDir.GetID()], obj)
	return obj, nil
}

// 落盘父目录按 cid 逐级解析：已有目录只列一次父目录，
// 缺失目录按 cid 直接创建，不走路径递归。
func TestFindOrMakeChildDir(t *testing.T) {
	fake := &fakeLazyDirLister{children: map[string][]model.Obj{
		"root": {&model.Object{ID: "cid-exists", Name: "exists", IsFolder: true}},
	}}
	cid, err := findOrMakeChildDir(context.Background(), fake, "root", "exists")
	if err != nil || cid != "cid-exists" || len(fake.made) != 0 {
		t.Fatalf("existing dir: cid=%q err=%v made=%v", cid, err, fake.made)
	}
	cid, err = findOrMakeChildDir(context.Background(), fake, "root", "newdir")
	if err != nil || cid != "cid-newdir" || len(fake.made) != 1 {
		t.Fatalf("new dir: cid=%q err=%v made=%v", cid, err, fake.made)
	}
}
