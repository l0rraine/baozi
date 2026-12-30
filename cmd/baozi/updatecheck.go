package main

import (
	"context"
	"log"
	"os"
	"sync"
	"time"

	"baozi/internal/update"
	"baozi/internal/version"

	"github.com/egoist/mygo"
	"golang.org/x/sys/windows"
)

// openExternal 用系统默认浏览器打开一个链接。
//
// 只走 ShellExecute("open")：不自己拼命令行、不经过 cmd.exe —— 链接里有 "&"
// 或 "?" 的时候，拼命令行那条路会把参数吃掉一半。
func openExternal(url string) {
	if url == "" {
		return
	}
	verb := windows.StringToUTF16Ptr("open")
	file := windows.StringToUTF16Ptr(url)
	if err := windows.ShellExecute(0, verb, file, nil, nil, 0); err != nil {
		log.Printf("打开链接失败（%s）：%v", url, err)
	}
}

// updateState 是"查新版本"这件事的全部状态。
//
// 为什么单开一个类型：这份状态要同时被三处读（面板底栏、关于页、日志），
// 而被一个后台 goroutine 写。用一把小锁把"写结果"和"读快照"圈起来，
// 比零散的 atomic 字段好维护。
type updateState struct {
	mu   sync.Mutex
	busy bool            // 正在查
	last *update.Release // 最近一次成功的结果（可能是"已是最新"）
	err  string          // 最近一次失败的原因（空表示没失败过）
	at   time.Time       // 最近一次发起检查的时刻

	// shownTag 是"已经为哪个版本自动弹过右下角更新弹窗"。每 6 小时查一轮，
	// 不加这个的话同一个版本会没完没了地弹窗 —— 自动提醒一次就够了。
	shownTag string

	// 下载/覆盖阶段的状态。"关于"页和右下角更新弹窗在 installing 时把按钮换成
	// 一句进度（有 Content-Length 时另把百分比摆出来），用户能看见下到哪一步了。
	installing bool
	progress   string
	percent    float64 // 下载百分比 0~100；-1 表示未知/不适用
}

// updateSnapshot 是给界面读的一帧快照（值拷贝，出了锁就不用再管并发）。
type updateSnapshot struct {
	Busy       bool
	Installing bool
	Progress   string
	Percent    float64 // 0~100，-1 表示没有确定进度
	HasPercent bool
	Tag        string
	PageURL    string
	ZipURL     string
	Notes      string
	Newer      bool
	Err        string
	At         time.Time
	Current    string
}

// updateCheckEvery 是"开着自动检查"时的复查间隔。
//
// 六小时：比"只在启动时查一次"实用得多（这程序常年开着不关），又不至于把
// GitHub API 的限额当柴火烧 —— 一天四次，连不上也只是四条日志。
const updateCheckEvery = 6 * time.Hour

// startUpdateCheck 在启动后**后台**查一次新版本，并在自动检查开着时每 6 小时复查。
//
// 三条硬约束（用户明确要求"一定不要阻塞正常功能"）：
//  1. 只起 goroutine，调用方立刻返回 —— 线程池里那个 goroutine 先睡 3 秒，
//     让窗口、索引、钩子先起来，别跟它们抢网络和 CPU；
//  2. 整个请求有超时（8 秒），失败就当没查过，界面写"检查失败"；
//  3. 拿不到网、机场、代理挂了，都只是这一条日志的事，没有任何重试。
//
// 关掉的方式：配置里的 updates.autoCheck=false，或环境变量 BAOZI_NOUPDATE=1
// （后者给调试/离线场景用，不落盘）。
func (a *application) startUpdateCheck() {
	if a.cfg == nil || !a.cfg.UpdateAutoCheck() {
		return
	}
	if os.Getenv("BAOZI_NOUPDATE") == "1" {
		return
	}
	if os.Getenv("BAOZI_HEADLESS") == "1" {
		// 测试/自动截图这类没有真实界面的运行，没必要打扰 GitHub。
		return
	}
	go func() {
		// 启动后先让一让：这时候正在抓屏、扫索引、拉起钩子，网络请求晚几秒毫无损失。
		time.Sleep(3 * time.Second)
		a.runUpdateCheck(false)
		// 长时间挂着的时候也要复查 —— 只查启动那一次的话，一个开着一周不关的
		// 程序永远看不到这一周里发的新版本。
		for {
			time.Sleep(updateCheckEvery)
			if a.cfg == nil || !a.cfg.UpdateAutoCheck() {
				// 用户中途在设置里关掉了：不必真退出这条 goroutine，
				// 下一轮再看一眼就行，醒来没有成本。
				continue
			}
			a.runUpdateCheck(false)
		}
	}()
}

// checkUpdatesNow 是"关于"页那个按钮：立刻查一次（仍然是后台）。
//
// 返回前不做任何网络动作，所以按钮回调不会卡住绘制。
func (a *application) checkUpdatesNow(onDone func()) {
	go func() {
		a.runUpdateCheck(false)
		if onDone != nil {
			onDone()
		}
	}()
}

// runUpdateCheck 真正跑一次查询。manual 只影响日志措辞。
func (a *application) runUpdateCheck(manual bool) {
	if !a.upd.begin() {
		// 上一次还没回来：不叠请求，直接复用那一次的结果。
		return
	}
	defer a.upd.end()

	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()

	rel, err := update.Latest(ctx)
	if err != nil {
		a.upd.fail(err)
		log.Printf("更新: 检查失败（%v）", err)
		return
	}
	newer := update.Newer(version.Version, rel.Tag)
	a.upd.ok(rel)
	if newer {
		log.Printf("更新: 发现新版本 %s（当前 %s），下载页 %s", rel.Tag, version.Display(), rel.PageURL)
	} else {
		log.Printf("更新: 已是最新（%s，当前 %s）", rel.Tag, version.Display())
	}
	if manual {
		log.Printf("更新: 手动检查完成（newer=%v）", newer)
	}
	// 结果变了：面板底栏的提示和关于页的状态都得跟上。
	// 这里只是排一帧，不重烘玻璃 —— 与外观无关的状态变化不该触发整张底图重算。
	a.refreshUpdateUI()

	if newer {
		a.afterNewVersion(rel)
	}
}

// afterNewVersion 处理"确实有新版"之后该做的事：把右下角更新弹窗自动弹出来。
//
// 同一个版本只自动弹一次；不再发 Windows 系统通知 —— 右下角弹窗本身就是提醒，
// 也顺带把更新日志和「立即更新」按钮摆在眼前。自动安装那条路已经去掉：
// 替换安装目录并重启必须由用户在弹窗里点一下。
func (a *application) afterNewVersion(rel *update.Release) {
	a.upd.mu.Lock()
	already := a.upd.shownTag == rel.Tag
	a.upd.shownTag = rel.Tag
	a.upd.mu.Unlock()
	if already || a.updateWin == nil {
		return
	}
	mygo.RunOnMain(func() {
		a.updateWin.show()
	})
}

// refreshUpdateUI 请两块界面各重画一帧。
//
// 单靠面板那一帧是不够的：设置窗是另一张表面，它不跟着面板重画。如果检查是在
// "设置 → 关于"开着的时候跑完的，那一行就会一直停在"正在检查…"，看起来像卡住
// 了 —— 实际只是没人让它重画。
func (a *application) refreshUpdateUI() {
	if a.panelUp.Load() {
		a.panel.Update(func() {})
	}
	if a.settings != nil && a.settings.win != nil {
		a.settings.win.Update(func() {})
	}
	if a.updateWin != nil && a.updateWin.win != nil {
		a.updateWin.fit()
		a.updateWin.win.Update(func() {})
	}
}

// begin 抢到"这一轮归我查"，返回 false 表示已经有人在查了。
func (s *updateState) begin() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.busy {
		return false
	}
	s.busy = true
	s.at = time.Now()
	return true
}

func (s *updateState) end() {
	s.mu.Lock()
	s.busy = false
	s.mu.Unlock()
}

func (s *updateState) ok(rel *update.Release) {
	s.mu.Lock()
	s.last = rel
	s.busy = false
	s.err = ""
	s.mu.Unlock()
}

func (s *updateState) fail(err error) {
	s.mu.Lock()
	s.err = err.Error()
	s.busy = false
	s.mu.Unlock()
}

// snapshot 给界面拿一份当前状态。
func (s *updateState) snapshot() updateSnapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	cur := version.Version
	out := updateSnapshot{
		Busy: s.busy, Installing: s.installing, Progress: s.progress,
		Percent: s.percent, Err: s.err, At: s.at, Current: cur,
	}
	if out.Percent >= 0 {
		out.HasPercent = true
	}
	if s.last != nil {
		out.Tag = s.last.Tag
		out.PageURL = s.last.PageURL
		out.ZipURL = s.last.ZipURL
		out.Notes = s.last.Notes
		out.Newer = update.Newer(cur, s.last.Tag)
	}
	return out
}

// beginInstall 抢到"这次更新归我装"，返回 false 表示已经在装或正在查。
func (s *updateState) beginInstall() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.installing {
		return false
	}
	s.installing = true
	s.progress = "准备更新…"
	s.percent = -1
	return true
}

func (s *updateState) endInstall() {
	s.mu.Lock()
	s.installing = false
	s.mu.Unlock()
}

// setUpdProgress 改一行进度，并请界面重画一帧（"关于"页和右下角弹窗
// 正开着的话立刻能看到）。
func (a *application) setUpdProgress(msg string) {
	a.setUpdProgressPct(msg, -1)
}

func (a *application) setUpdProgressPct(msg string, pct float64) {
	a.upd.mu.Lock()
	a.upd.progress = msg
	a.upd.percent = pct
	a.upd.mu.Unlock()
	if a.settings != nil && a.settings.win != nil {
		a.settings.win.Update(func() {})
	}
	if a.updateWin != nil && a.updateWin.win != nil {
		a.updateWin.fit()
		a.updateWin.win.Update(func() {})
	}
}

// latestTag 是给面板底栏用的：有新版本就返回版本号，否则空。
func (a *application) latestTag() string {
	s := a.upd.snapshot()
	if s.Newer {
		return s.Tag
	}
	return ""
}
