package handles

import (
	"context"
	"fmt"
	stdpath "path"
	"strings"
	"sync"
	"time"

	share115 "github.com/OpenListTeam/OpenList/v4/drivers/115_share"
	"github.com/OpenListTeam/OpenList/v4/internal/conf"
	"github.com/OpenListTeam/OpenList/v4/internal/fs"
	"github.com/OpenListTeam/OpenList/v4/internal/model"
	"github.com/OpenListTeam/OpenList/v4/internal/setting"
	"github.com/OpenListTeam/OpenList/v4/pkg/utils"
	log "github.com/sirupsen/logrus"
)

const (
	// defaultEmbyLazyReceiveBase 是 lazy receive 默认落盘根目录，位于 115 挂载下。
	defaultEmbyLazyReceiveBase = "/115/_Inbox/lazy-receive"
	// embyLazyReceivePollInterval 与 embyLazyReceivePollTimeout 控制 115 落盘后的
	// 一致性轮询（最多约 60s，间隔 1s；每轮只列一次父目录）。
	embyLazyReceivePollInterval = 1000 * time.Millisecond
	embyLazyReceivePollTimeout  = 60 * time.Second
)

// embyLazyReceiveBase 返回当前配置的 lazy receive 落盘根目录（已规范化）。
func embyLazyReceiveBase() string {
	base := strings.TrimSpace(setting.GetStr(conf.MediaLazyReceiveBase, defaultEmbyLazyReceiveBase))
	if base == "" {
		base = defaultEmbyLazyReceiveBase
	}
	return utils.FixAndCleanPath(base)
}

// lazyReceiveFallbackBase 返回落盘失败时的兜底根目录：同一物理目录经
// 配置的 115 cookie ops 挂载访问（双挂载时 /115/... -> /115-ops/...）。
// cookie-only（ops 挂载即 /115）时兜底与主路径相同，返回空表示无兜底；
// 非 /115 前缀时同样无兜底。
func lazyReceiveFallbackBase(base string) string {
	base = utils.FixAndCleanPath(base)
	ops := media115OpsMountPath()
	if ops == "/115" {
		return ""
	}
	if base == "/115" {
		return ops
	}
	if strings.HasPrefix(base, "/115/") {
		return ops + strings.TrimPrefix(base, "/115")
	}
	return ""
}

// lazyReceiveDeps 是 lazy receive 核心逻辑的可注入依赖，便于单元测试。
type lazyReceiveDeps struct {
	getSource     func(ctx context.Context, rawPath string) (model.Obj, error)
	getExisting   func(ctx context.Context, path string) (model.Obj, error)
	makeDir       func(ctx context.Context, path string) error
	resolveTarget func(ctx context.Context, path string) (model.Obj, error)
	shareReceive  func(ctx context.Context, shareCode, receiveCode string, fileIDs []string, cid string) error
	// listDir 强制刷新并列出父目录，用于大小写不敏感地确认落盘文件：
	// 115 转存会把源文件扩展名改小写（如 .MP4 -> .mp4），按源路径精确
	// 查找永远找不到已落盘文件。
	listDir      func(ctx context.Context, path string) ([]model.Obj, error)
	pollInterval time.Duration
	pollTimeout  time.Duration
	// base 为空时使用设置项 media_lazy_receive_base（默认 defaultEmbyLazyReceiveBase）。
	base string
}

// defaultLazyReceiveDeps 返回接入真实 fs / op / 115 ops 挂载的依赖实现。
func defaultLazyReceiveDeps() lazyReceiveDeps {
	return lazyReceiveDeps{
		getSource: func(ctx context.Context, rawPath string) (model.Obj, error) {
			return fs.Get(ctx, rawPath, &fs.GetArgs{NoLog: true})
		},
		getExisting: func(ctx context.Context, path string) (model.Obj, error) {
			return fs.Get(ctx, path, &fs.GetArgs{NoLog: true})
		},
		makeDir: func(ctx context.Context, path string) error {
			return fs.MakeDir(ctx, path)
		},
		resolveTarget: resolveShareSaveTarget,
		shareReceive: func(ctx context.Context, shareCode, receiveCode string, fileIDs []string, cid string) error {
			ops, err := media115OpsStorage()
			if err != nil {
				return err
			}
			return ops.ShareReceive(ctx, shareCode, receiveCode, fileIDs, cid)
		},
		listDir: func(ctx context.Context, path string) ([]model.Obj, error) {
			return fs.List(ctx, path, &fs.ListArgs{Refresh: true, NoLog: true})
		},
		pollInterval: embyLazyReceivePollInterval,
		pollTimeout:  embyLazyReceivePollTimeout,
	}
}

// lazyReceiveTargetPath 根据落盘根目录、分享挂载路径、shareCode 与源文件虚拟路径
// 构造确定性落盘路径：
// <base>/<shareCode>/<相对分享挂载的目录结构>/<文件名>。
// 只做路径拼接与清理，不做 URL 编码，保留文件名中的特殊字符。
func lazyReceiveTargetPath(base, mountPath, shareCode, rawPath string) (string, error) {
	mount := utils.FixAndCleanPath(mountPath)
	raw := utils.FixAndCleanPath(rawPath)
	var rel string
	if mount == "/" {
		rel = strings.TrimPrefix(raw, "/")
	} else {
		if !strings.HasPrefix(raw, mount+"/") {
			return "", fmt.Errorf("path %q is not under share mount %q", rawPath, mountPath)
		}
		rel = strings.TrimPrefix(raw, mount+"/")
	}
	if rel == "" {
		return "", fmt.Errorf("empty relative path for %q", rawPath)
	}
	if shareCode == "" {
		return "", fmt.Errorf("empty share code")
	}
	return stdpath.Join(utils.FixAndCleanPath(base), shareCode, rel), nil
}

// lazyReceiveFileReady 判断落盘文件是否可用：非目录且大小 > 0，或与源文件大小一致。
// srcSize < 0 表示尚未获取源文件大小，只按大小 > 0 判断。
func lazyReceiveFileReady(obj model.Obj, srcSize int64) bool {
	if obj == nil || obj.IsDir() {
		return false
	}
	if obj.GetSize() > 0 {
		return true
	}
	return srcSize >= 0 && obj.GetSize() == srcSize
}

// lazyReceiveCall 表示一次进行中的 lazy receive 调用，供并发等待者复用结果。
type lazyReceiveCall struct {
	done chan struct{}
	path string
	err  error
}

var lazyReceiveGroup = struct {
	mu    sync.Mutex
	calls map[string]*lazyReceiveCall
}{calls: make(map[string]*lazyReceiveCall)}

// lazyReceiveOnce 按 key 做进程内 singleflight：同一 key 同时只执行一次 fn，
// 等待者复用结果；调用结束后从 map 移除，失败不会被缓存，下次可重试。
func lazyReceiveOnce(ctx context.Context, key string, fn func(context.Context) (string, error)) (string, error) {
	lazyReceiveGroup.mu.Lock()
	if call, ok := lazyReceiveGroup.calls[key]; ok {
		lazyReceiveGroup.mu.Unlock()
		select {
		case <-call.done:
			return call.path, call.err
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	call := &lazyReceiveCall{done: make(chan struct{})}
	lazyReceiveGroup.calls[key] = call
	lazyReceiveGroup.mu.Unlock()

	path, err := fn(ctx)

	call.path, call.err = path, err
	lazyReceiveGroup.mu.Lock()
	delete(lazyReceiveGroup.calls, key)
	close(call.done)
	lazyReceiveGroup.mu.Unlock()
	return path, err
}

// lazyReceiveFile 是 lazy receive 核心逻辑：检查目标是否已落盘，否则取源文件 ID，
// 经 115 ops 挂载原生转存单文件到确定性目标目录，并轮询确认落盘。
// 单次调用内不循环重试 receive；失败直接返回错误。
func lazyReceiveFile(ctx context.Context, rawPath, mountPath, shareCode, receiveCode string, deps lazyReceiveDeps) (string, error) {
	base := deps.base
	if base == "" {
		base = embyLazyReceiveBase()
	}
	dstPath, err := lazyReceiveTargetPath(base, mountPath, shareCode, rawPath)
	if err != nil {
		return "", fmt.Errorf("lazy receive: %w", err)
	}
	fileName := stdpath.Base(dstPath)
	key := shareCode + "|" + dstPath
	// 已落盘路径缓存：重复取流跳过逐次 115 存在性检查（1 rps 串行，
	// 冷缓存时单次检查可达数秒，足以触发客户端起播超时）。
	if landed, ok := lazyLandedCacheGet(key); ok {
		return landed, nil
	}
	path, err := lazyReceiveOnce(ctx, key, func(ctx context.Context) (string, error) {
		path, err := lazyReceiveAttempt(ctx, rawPath, dstPath, shareCode, receiveCode, fileName, deps)
		if err == nil {
			return path, nil
		}
		// 主落盘根不可用时（如存储初始化失败，mkdir code: 0），
		// 经 ops 挂载的同一物理目录重试一次，避免分享条目整体 502。
		if fb := lazyReceiveFallbackBase(base); fb != "" && (strings.Contains(err.Error(), "mkdir") || strings.Contains(err.Error(), "resolve target")) {
			altPath, altErr := lazyReceiveTargetPath(fb, mountPath, shareCode, rawPath)
			if altErr == nil && altPath != dstPath {
				log.Warnf("[emby-lazy-receive] primary base failed, retry via ops mount")
				return lazyReceiveAttempt(ctx, rawPath, altPath, shareCode, receiveCode, fileName, deps)
			}
		}
		return "", err
	})
	if err == nil {
		lazyLandedCachePut(key, path)
	}
	return path, err
}

// 落盘路径缓存（进程内，30 分钟）：落盘文件被外部删除时最迟半小时后
// 重新检查；期间取流直链失败会回落签名直链，与改动前行为一致。
const lazyLandedCacheTTL = 30 * time.Minute

var lazyLandedCache = struct {
	sync.Mutex
	entries map[string]struct {
		path   string
		expiry time.Time
	}
}{entries: make(map[string]struct {
	path   string
	expiry time.Time
})}

func lazyLandedCacheGet(key string) (string, bool) {
	lazyLandedCache.Lock()
	defer lazyLandedCache.Unlock()
	e, ok := lazyLandedCache.entries[key]
	if !ok || time.Now().After(e.expiry) {
		return "", false
	}
	return e.path, true
}

func lazyLandedCachePut(key, path string) {
	lazyLandedCache.Lock()
	defer lazyLandedCache.Unlock()
	if len(lazyLandedCache.entries) >= 4096 {
		now := time.Now()
		for k, e := range lazyLandedCache.entries {
			if now.After(e.expiry) {
				delete(lazyLandedCache.entries, k)
			}
		}
	}
	lazyLandedCache.entries[key] = struct {
		path   string
		expiry time.Time
	}{path, time.Now().Add(lazyLandedCacheTTL)}
}

// 落盘父目录 cid 缓存（进程内 6 小时）：同一季后续集跳过 mkdir/resolve，
// 每集只剩 receive + 一次父目录确认两次 115 调用。
const lazyParentCIDTTL = 6 * time.Hour

var lazyParentCIDCache = struct {
	sync.Mutex
	entries map[string]struct {
		cid    string
		expiry time.Time
	}
}{entries: make(map[string]struct {
	cid    string
	expiry time.Time
})}

func lazyParentCIDGet(parent string) (string, bool) {
	lazyParentCIDCache.Lock()
	defer lazyParentCIDCache.Unlock()
	e, ok := lazyParentCIDCache.entries[parent]
	if !ok || time.Now().After(e.expiry) {
		return "", false
	}
	return e.cid, true
}

func lazyParentCIDPut(parent, cid string) {
	if cid == "" {
		return
	}
	lazyParentCIDCache.Lock()
	defer lazyParentCIDCache.Unlock()
	if len(lazyParentCIDCache.entries) >= 4096 {
		now := time.Now()
		for k, e := range lazyParentCIDCache.entries {
			if now.After(e.expiry) {
				delete(lazyParentCIDCache.entries, k)
			}
		}
	}
	lazyParentCIDCache.entries[parent] = struct {
		cid    string
		expiry time.Time
	}{cid, time.Now().Add(lazyParentCIDTTL)}
}

func lazyParentCIDDelete(parent string) {
	lazyParentCIDCache.Lock()
	defer lazyParentCIDCache.Unlock()
	delete(lazyParentCIDCache.entries, parent)
}

func lazyReceiveAttempt(ctx context.Context, rawPath, dstPath, shareCode, receiveCode, fileName string, deps lazyReceiveDeps) (string, error) {
	parent := stdpath.Dir(dstPath)
	// 源文件 ID（分享挂载）与落盘父目录解析（cookie 挂载）走不同限速器，并行做。
	type srcResult struct {
		obj model.Obj
		err error
	}
	srcCh := make(chan srcResult, 1)
	go func() {
		obj, err := deps.getSource(ctx, rawPath)
		srcCh <- srcResult{obj, err}
	}()
	cid, cidCached := lazyParentCIDGet(parent)
	var cidErr error
	if !cidCached {
		// 先 resolve：父目录已存在时一次调用拿到 cid；不存在才 mkdir 后再 resolve。
		// 不再预先 getExisting/列目录查已落盘——重复 receive 时 115 直接报错，
		// 随后一次父目录列表确认即可，首播少两次串行 115 调用。
		if target, err := deps.resolveTarget(ctx, parent); err == nil && target.GetID() != "" {
			cid = target.GetID()
		} else if err := deps.makeDir(ctx, parent); err != nil {
			cidErr = fmt.Errorf("lazy receive: mkdir %q: %w", parent, err)
		} else if target, err := deps.resolveTarget(ctx, parent); err != nil {
			cidErr = fmt.Errorf("lazy receive: resolve target dir %q: %w", parent, err)
		} else if target.GetID() == "" {
			cidErr = fmt.Errorf("lazy receive: resolve target dir %q: empty id", parent)
		} else {
			cid = target.GetID()
		}
		if cid != "" {
			lazyParentCIDPut(parent, cid)
		}
	}
	src := <-srcCh
	if src.err != nil {
		return "", fmt.Errorf("lazy receive: get source %q: %w", rawPath, src.err)
	}
	srcObj := src.obj
	if srcObj == nil || srcObj.IsDir() {
		return "", fmt.Errorf("lazy receive: source %q is not a file", rawPath)
	}
	if srcObj.GetID() == "" {
		return "", fmt.Errorf("lazy receive: source %q has empty id", rawPath)
	}
	if cidErr != nil {
		return "", cidErr
	}

	start := time.Now()
	log.Info("[emby-lazy-receive] start")
	fail := func(err error) (string, error) {
		log.Warnf("[emby-lazy-receive] failed cost=%s", time.Since(start).Round(time.Millisecond))
		return "", err
	}
	if err := deps.shareReceive(ctx, shareCode, receiveCode, []string{srcObj.GetID()}, cid); err != nil {
		// 已落盘文件重复 receive 时 115 报错；落盘文件在则直接复用
		// （含扩展名被改小写的情况，大小写不敏感匹配）。
		if landed := findLandedInParent(ctx, dstPath, srcObj.GetSize(), deps); landed != "" {
			log.Infof("[emby-lazy-receive] success cost=%s", time.Since(start).Round(time.Millisecond))
			return landed, nil
		}
		if cidCached {
			// 缓存 cid 可能已失效（目录被删）：清掉，下次重新解析。
			lazyParentCIDDelete(parent)
		}
		return fail(fmt.Errorf("lazy receive: receive share_code=%s file=%q: %w", shareCode, fileName, err))
	}
	landed, err := waitForLazyReceiveFile(ctx, dstPath, srcObj.GetSize(), deps)
	if err != nil {
		return fail(err)
	}
	log.Infof("[emby-lazy-receive] success cost=%s", time.Since(start).Round(time.Millisecond))
	return landed, nil
}

// findLandedInParent 一次父目录列表（强制刷新）大小写不敏感地找已落盘文件，
// 返回实际路径。无 listDir 时回落精确 getExisting（单测注入路径）。
func findLandedInParent(ctx context.Context, dstPath string, srcSize int64, deps lazyReceiveDeps) string {
	if deps.listDir == nil {
		if obj, err := deps.getExisting(ctx, dstPath); err == nil && lazyReceiveFileReady(obj, srcSize) {
			return dstPath
		}
		return ""
	}
	parent := stdpath.Dir(dstPath)
	objs, err := deps.listDir(ctx, parent)
	if err != nil {
		return ""
	}
	var fallback string
	for _, obj := range objs {
		if obj == nil || !strings.EqualFold(obj.GetName(), stdpath.Base(dstPath)) {
			continue
		}
		if !lazyReceiveFileReady(obj, srcSize) {
			continue
		}
		if srcSize > 0 && obj.GetSize() == srcSize {
			return stdpath.Join(parent, obj.GetName())
		}
		if fallback == "" {
			fallback = stdpath.Join(parent, obj.GetName())
		}
	}
	return fallback
}

// waitForLazyReceiveFile 轮询确认目标文件已落盘，返回实际落盘路径
// （115 可能把扩展名改小写，与 dstPath 大小写不同），尊重 ctx 取消与超时。
// 每轮只列一次父目录，不再 refresh+get+case 三连调用挤 1 rps 配额。
func waitForLazyReceiveFile(ctx context.Context, dstPath string, srcSize int64, deps lazyReceiveDeps) (string, error) {
	timeout := deps.pollTimeout
	if timeout <= 0 {
		timeout = embyLazyReceivePollTimeout
	}
	interval := deps.pollInterval
	if interval <= 0 {
		interval = embyLazyReceivePollInterval
	}
	waitCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		if landed := findLandedInParent(waitCtx, dstPath, srcSize, deps); landed != "" {
			return landed, nil
		}
		select {
		case <-waitCtx.Done():
			if ctx.Err() != nil {
				return "", fmt.Errorf("lazy receive: waiting for %q: %w", dstPath, ctx.Err())
			}
			return "", fmt.Errorf("lazy receive: target %q not found within %s", dstPath, timeout)
		case <-ticker.C:
		}
	}
}

// ensureEmbyLazyReceive 对 115 Share 挂载上的播放目标执行 lazy receive，
// 返回实际用于取流的落盘路径。非 115 Share 存储由调用方判断，不走此函数。
func ensureEmbyLazyReceive(ctx context.Context, rawPath string, share *share115.Pan115Share) (string, error) {
	if share == nil {
		return rawPath, nil
	}
	mountPath := utils.GetActualMountPath(utils.FixAndCleanPath(share.GetStorage().MountPath))
	return lazyReceiveFile(ctx, rawPath, mountPath, share.Addition.ShareCode, share.Addition.ReceiveCode, defaultLazyReceiveDeps())
}
