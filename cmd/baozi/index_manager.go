package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"baozi/internal/config"
	"baozi/internal/index"
)

// indexFile 返回当前这一代索引快照的路径。
// 从 v4 起服务端每重建一次就可能写到新文件（index-<时间戳>.bin）：
// 主进程用 mmap 长期映射着上一代，Windows 不允许替换被映射的文件，
// 所以"哪一份是最新的"要靠目录里按 mtime 挑，而不是写死 index.bin。
func (a *application) indexFile() string {
	if a.idxPath != "" {
		return a.idxPath
	}
	if p, _, err := index.Latest(a.dataDir); err == nil {
		return p
	}
	return filepath.Join(a.dataDir, "index.bin")
}
func (a *application) historyFile() string { return filepath.Join(a.dataDir, "history.json") }

func (a *application) bootIndex() {
	alive := a.serviceAlive()
	path := a.indexFile()
	tab, roots, err := index.Load(path)
	n := 0
	if tab != nil {
		n = tab.Len()
	}
	if err == nil && n > 0 {
		a.idxReplace(tab)
		a.idxPath = path
		// 记下这份快照的"代次"，好让增量知道能不能往上叠
		if info, e := os.Stat(path); e == nil {
			a.idxMtime = info.ModTime()
		}
		// 顺手收掉更老的代次：映射正被自己占用的删不掉，那没关系，
		// 下次启动时（还没映射）就能删干净
		index.Prune(a.dataDir, path)
		a.idxBase = readStateBase(a.dataDir)
		a.idxSeq = 0
		a.idxOps = 0
		if alive {
			a.setStatus(fmt.Sprintf("%d 项 · USN 索引", n))
			log.Printf("索引: 服务模式，%d 项（来自 %s）", n, a.indexFile())
		} else {
			a.setStatus(fmt.Sprintf("%d 项 · 索引已就绪", n))
			log.Printf("索引: 快照 %d 项（目录扫描模式）", n)
		}
	} else {
		if err != nil && !os.IsNotExist(err) {
			log.Printf("读取索引: %v", err)
		}
		if alive {
			a.setStatus("索引服务正在建索引…")
		} else {
			a.setStatus("正在建立索引…")
		}
	}
	needScan := n == 0 || rootsChanged(roots, a.cfg.Index.Roots)
	// BAOZI_REINDEX=1 强制重建一次（改了索引规则/排除了新目录后用，不必删索引文件）。
	if os.Getenv("BAOZI_REINDEX") != "" {
		needScan = true
	}
	// 服务在跑的时候索引归它维护：主进程既不自己扫，也不去覆盖它刚写出来的快照。
	if alive {
		needScan = false
	}
	if !needScan && !alive && a.cfg.Index.RescanMinutes > 0 {
		if info, err := os.Stat(a.indexFile()); err == nil {
			needScan = time.Since(info.ModTime()) > time.Duration(a.cfg.Index.RescanMinutes)*time.Minute
		}
	}
	if needScan {
		a.rescan()
	} else if n > 0 {
		// 命中上次快照：解压时的临时缓冲已经用完，把空闲页还回去，
		// 否则任务管理器会长期显示那个加载峰值。
		releaseMemory()
	}
	// 无论服务当前在不在跑都挂上监听：用户随时可能在设置里把它打开，
	// 打开后心跳一出现，这里就自动接管（自己扫的时候它会按心跳门控跳过）。
	a.watchIndexFile()
	// 启动时立刻追一次增量：index.bin 可能是几小时前写的，
	// 服务攒下来的新条目都在 index.delta 里（这一步只叠指令，不重新读盘）。
	if alive {
		go a.refreshIndex(false)
	}
}

// rootsChanged 判断索引快照覆盖的根目录是否与当前配置一致。
func rootsChanged(old, want []string) bool { return excludesChanged(old, want) }

// excludesChanged 判断排除规则有没有实质变化。和 rootsChanged 一样按集合比：
// 用户多敲一个空行、或者把两条换个顺序，都不该触发一次分钟级的全量重建。
// 大小写也无关 —— 规则匹配本来就是大小写不敏感的。
func excludesChanged(old, want []string) bool {
	old = nonEmptyTrimmed(old)
	want = nonEmptyTrimmed(want)
	if len(old) != len(want) {
		return true
	}
	oldSet := make(map[string]int, len(old))
	for _, s := range old {
		oldSet[s]++
	}
	for _, s := range want {
		if oldSet[s] == 0 {
			return true
		}
		oldSet[s]--
	}
	return false
}

// nonEmptyTrimmed 去掉空白项并统一小写，供集合比较用。
func nonEmptyTrimmed(in []string) []string {
	out := make([]string, 0, len(in))
	for _, s := range in {
		if s = strings.ToLower(strings.TrimSpace(s)); s != "" {
			out = append(out, s)
		}
	}
	return out
}

// idxReplace 换索引快照。名字 arena 和 nodes 一起换，旧快照被替换后依然完整。
func (a *application) idxReplace(t *index.Table) {
	a.cat.Store(t)
}

// rescan 在界面线程上按请求顺序取消上一轮，后台只读自己的配置副本。
func (a *application) rescan() {
	cfg := a.cfg.Index
	cfg.Roots = slices.Clone(cfg.Roots)
	cfg.Excludes = slices.Clone(cfg.Excludes)
	cfg.Frozen = slices.Clone(cfg.Frozen)
	ctx := a.beginScan()
	if ctx == nil {
		return
	}
	go func() {
		defer a.scanWG.Done()
		a.runScan(ctx, cfg)
	}()
}

func (a *application) beginScan() context.Context {
	a.scanMu.Lock()
	defer a.scanMu.Unlock()
	if a.scanClosed {
		return nil
	}
	if a.scanOff != nil {
		a.scanOff()
	}
	ctx, cancel := context.WithCancel(context.Background())
	a.scanOff = cancel
	a.scanWG.Add(1)
	return ctx
}

func (a *application) stopScans() {
	a.scanMu.Lock()
	defer a.scanMu.Unlock()
	a.scanClosed = true
	if a.scanOff != nil {
		a.scanOff()
	}
}

func (a *application) scanStatus(ctx context.Context, msg string) {
	if a.panel == nil {
		return
	}
	a.panel.Update(func() {
		if ctx.Err() == nil {
			a.status = msg
		}
	})
}

func (a *application) runScan(ctx context.Context, cfg config.Index) {
	if ctx.Err() != nil {
		return
	}
	if a.serviceAlive() {
		if err := os.WriteFile(filepath.Join(a.dataDir, "index.rebuild"), []byte(time.Now().Format(time.RFC3339)), 0o644); err != nil {
			log.Printf("请求服务重建: %v", err)
			a.scanStatus(ctx, "请求服务重建失败，见日志")
			return
		}
		a.scanStatus(ctx, "已请求索引服务重建")
		return
	}
	start := time.Now()
	tab, err := index.Build(ctx, cfg, func(n int) { a.scanStatus(ctx, fmt.Sprintf("正在建立索引… %d 项", n)) })
	if ctx.Err() != nil {
		return
	}
	if err != nil || tab.Len() == 0 {
		log.Printf("建立索引失败，目录 %v，错误 %v", cfg.Roots, err)
		a.scanStatus(ctx, "索引未更新，请检查目录是否可用")
		return
	}
	path := filepath.Join(a.dataDir, "index.bin")
	tmp, err := index.Stage(path, tab, cfg.Roots)
	if err != nil {
		log.Printf("写入索引: %v", err)
		a.scanStatus(ctx, "写入索引失败，见日志")
		return
	}
	defer os.Remove(tmp)
	if err := a.commitScan(ctx, tab, tmp, path); err != nil {
		if ctx.Err() == nil {
			log.Printf("发布索引: %v", err)
			a.scanStatus(ctx, "索引未更新，见日志")
		}
		return
	}
	a.scanStatus(ctx, fmt.Sprintf("%d 项 · 扫描 %s", tab.Len(), time.Since(start).Round(time.Second)))
	releaseMemory()
}

// 仅在最后重命名和替换内存快照时与新请求互斥。每一轮的 ctx 就是该轮标识。
func (a *application) commitScan(ctx context.Context, tab *index.Table, tmp, path string) error {
	a.idxMu.Lock()
	defer a.idxMu.Unlock()
	a.scanMu.Lock()
	defer a.scanMu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if a.serviceAlive() {
		return fmt.Errorf("索引服务已接管")
	}
	published, err := index.Publish(tmp, path)
	if err != nil {
		return err
	}
	a.idxPath = published
	a.idxReplace(tab)
	return nil
}
