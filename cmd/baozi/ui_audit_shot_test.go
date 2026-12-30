package main

import (
	"fmt"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"baozi/internal/history"
	"baozi/internal/p2p"
	"baozi/internal/search"
	"baozi/internal/share"
	"baozi/internal/update"
	"baozi/internal/version"

	"github.com/egoist/mygo/ui"
)

// 设计审计用的实拍图。设 BAOZI_UI_AUDIT=<目录> 时，一个用例把界面各个画面
// 全部渲染成 PNG 落到那个目录；不设就什么都不做（跟着别的测试一起跑也不碍事）。
//
//	BAOZI_UI_AUDIT=D:/work/baozi/.workbuddy/ui-audit go test ./cmd/baozi -run TestUIAuditShots -count=1
func TestUIAuditShots(t *testing.T) {
	dir := os.Getenv("BAOZI_UI_AUDIT")
	if dir == "" {
		t.Skip("没设 BAOZI_UI_AUDIT，不出图")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("建审计目录: %v", err)
	}
	save := func(name string, tr *ui.Tester) {
		t.Helper()
		p := filepath.Join(dir, name+".png")
		f, err := os.Create(p)
		if err != nil {
			t.Fatalf("建图 %s: %v", name, err)
		}
		defer f.Close()
		if err := png.Encode(f, tr.Image()); err != nil {
			t.Fatalf("写图 %s: %v", name, err)
		}
	}

	// 1. 空面板：首屏没有内容时长什么样。
	{
		a := testApp(t)
		tr := ui.NewTester(a.view, panelWidth, panelHeight)
		tr.Frame()
		save("panel-empty", tr)
	}

	// 1b. 空面板窄宽：面板能拖到 420，示例行与标题都不许被截断。
	{
		a := testApp(t)
		tr := ui.NewTester(a.view, 420, panelHeight)
		tr.Frame()
		save("panel-empty-narrow", tr)
	}

	// 2. 首页网格：固定的和常用的混在一起。
	{
		a := testApp(t)
		for _, e := range []history.Entry{
			{Path: `D:\Games\遗忘之海\game.exe`, Name: "遗忘之海", Kind: history.KindApp, Ext: ".exe", Hint: "应用"},
			{Path: `C:\Windows\notepad.exe`, Name: "记事本", Kind: history.KindApp, Ext: ".exe", Hint: "应用"},
			{Path: `C:\Windows\System32\cmd.exe`, Name: "命令提示符", Kind: history.KindApp, Ext: ".exe", Hint: "应用"},
			{Path: `C:\Windows\System32\mstsc.exe`, Name: "远程桌面连接", Kind: history.KindApp, Ext: ".exe", Hint: "应用"},
			{Path: `C:\Windows\System32\calc.exe`, Name: "计算器", Kind: history.KindApp, Ext: ".exe", Hint: "应用"},
			{Path: `C:\Windows\System32\taskmgr.exe`, Name: "任务管理器", Kind: history.KindApp, Ext: ".exe", Hint: "应用"},
			{Path: `C:\Windows\System32\mspaint.exe`, Name: "画图", Kind: history.KindApp, Ext: ".exe", Hint: "应用"},
			{Path: `C:\Windows\regedit.exe`, Name: "注册表编辑器", Kind: history.KindApp, Ext: ".exe", Hint: "应用"},
			{Path: `D:\work\baozi`, Name: "baozi", Kind: history.KindDir, Hint: `D:\work`},
		} {
			a.hist.TouchEntry(e)
		}
		if _, ok := a.hist.TogglePin(`D:\Games\遗忘之海\game.exe`); !ok {
			t.Fatal("固定失败")
		}
		a.refilter()
		stubAllIcons(a)
		tr := ui.NewTester(a.view, panelWidth, panelHeight)
		tr.Frame()
		save("panel-home", tr)
	}

	// 3. 搜索结果列表：四种类型挨着排，看行高、图标、路径层级。
	{
		a := testApp(t)
		a.offline = true
		a.query = "zz"
		a.results = []search.Result{
			{Item: search.Item{Name: "zz-季度报告.pdf", Path: `D:\docs\zz-季度报告.pdf`, Ext: ".pdf", Kind: search.KindFile, Hint: `D:\docs`}},
			{Item: search.Item{Name: "zz-work", Path: `D:\work\zz-work`, Kind: search.KindDir, Hint: `D:\work`}},
			{Item: search.Item{Name: "zz-tools.exe", Path: `D:\1tools\zz-tools.exe`, Ext: ".exe", Kind: search.KindFile, Hint: `D:\1tools`}},
			{Item: search.Item{Name: "zz-notes.txt", Path: `D:\docs\zz-notes.txt`, Ext: ".txt", Kind: search.KindFile, Hint: `D:\docs`}},
		}
		a.choose(0)
		stubAllIcons(a)
		tr := ui.NewTester(a.view, panelWidth, panelHeight)
		tr.Frame()
		save("panel-search", tr)
	}

	// 3b. 搜不到：空态构图（结论 + 怎么办）。
	{
		a := testApp(t)
		a.offline = true
		a.query = "zzzz-没有这个"
		tr := ui.NewTester(a.view, panelWidth, panelHeight)
		tr.Frame()
		save("panel-nohit", tr)
	}

	// 3c. 正则写错：错在输入，用 Warning 标出来。
	{
		a := testApp(t)
		a.offline = true
		a.query = "报告("
		a.regexOn = true
		a.patternErr = "missing closing )"
		tr := ui.NewTester(a.view, panelWidth, panelHeight)
		tr.Frame()
		save("panel-badregex", tr)
	}

	// 4~7. 设置页各段。切段之后要等平滑滚动走完再截，否则截到的是半路。
	for _, sec := range []int{secHotkey, secAppearance, secFollow, secRank, secIndex, secCommands, secAbout} {
		a := testApp(t)
		s := &settingsWindow{app: a}
		s.load()
		tr := ui.NewTester(s.view, 900, 820)
		tr.Frame()
		if sec != secHotkey {
			if err := tr.Click(settingsNavItems[sec]); err != nil {
				t.Fatalf("点左栏「%s」: %v", settingsNavItems[sec], err)
			}
			tr.Advance(600 * time.Millisecond)
			tr.Frame()
		}
		save(fmt.Sprintf("settings-%d-%s", sec, settingsNavItems[sec]), tr)
	}

	// 7b. 关于页 · 有新版本：更新日志和三个开关摆在一起是什么样。
	{
		old := version.Version
		version.Version = "v0.5.7"
		a := testApp(t)
		a.upd.ok(&update.Release{
			Tag:    "v0.5.8",
			ZipURL: "https://example.com/baozi.zip",
			Notes: "## 改了什么\n\n" +
				"- 跨网互传不再转圈：信令配对修掉了方向性死锁\n" +
				"- 同 WiFi 的两台机器改走局域网直取，一秒命中\n" +
				"- 设置页新增更新日志，有新版时直接看改了什么\n" +
				"- 自动检查改成启动时一次、之后每 6 小时一次\n",
		})
		s := &settingsWindow{app: a}
		s.load()
		tr := ui.NewTester(s.view, 900, 820)
		tr.Frame()
		if err := tr.Click(settingsNavItems[secAbout]); err != nil {
			t.Fatalf("点左栏「关于」: %v", err)
		}
		tr.Advance(600 * time.Millisecond)
		tr.Frame()
		save("settings-about-newer", tr)
		version.Version = old
	}

	// 7c. 面板右上角的版本号 + new。
	{
		old := version.Version
		version.Version = "v0.5.7"
		a := testApp(t)
		a.upd.ok(&update.Release{Tag: "v0.5.8", ZipURL: "https://example.com/baozi.zip"})
		tr := ui.NewTester(a.view, panelWidth, panelHeight)
		tr.Frame()
		save("panel-version-new", tr)
		version.Version = old
	}

	// 7d. 右下角更新弹窗：有新版本 / 下载中。
	{
		old := version.Version
		version.Version = "v0.5.7"
		a := testApp(t)
		a.upd.ok(&update.Release{
			Tag:    "v0.5.8",
			ZipURL: "https://example.com/baozi.zip",
			Notes: "## 改了什么\n\n" +
				"- 跨网互传不再转圈：信令配对修掉了方向性死锁\n" +
				"- 同 WiFi 的两台机器改走局域网直取，一秒命中\n" +
				"- 右上角显示版本号，有新版本时标 new\n" +
				"- 更新改成右下角弹窗，带下载进度\n",
		})
		u := &updateWindow{app: a}
		tr := ui.NewTester(u.view, updateWinW, updateDialogHeight(a.upd.snapshot()))
		tr.Frame()
		save("update-dialog-newer", tr)

		// 已是最新：高度应贴近内容，不留大块空白。
		version.Version = "v0.5.8"
		fresh := testApp(t)
		fresh.upd.ok(&update.Release{Tag: "v0.5.8"})
		uLatest := &updateWindow{app: fresh}
		trLatest := ui.NewTester(uLatest.view, updateWinW, updateDialogHeight(fresh.upd.snapshot()))
		trLatest.Frame()
		save("update-dialog-latest", trLatest)
		version.Version = "v0.5.7"

		a.upd.beginInstall()
		a.setUpdProgressPct("正在下载 v0.5.8… 42%（3.0/7.0 MB）", 42)
		tr = ui.NewTester(u.view, updateWinW, updateDialogHeight(a.upd.snapshot()))
		tr.Frame()
		save("update-dialog-progress", tr)
		version.Version = old
	}

	// 8. 右键菜单。
	{
		a := testApp(t)
		a.query = "arch"
		a.results = []search.Result{{
			Path: `D:\work\baozi\docs\architecture.md`, Name: "architecture.md",
			Kind: search.KindFile, Hint: `D:\work\baozi\docs`,
		}}
		a.chosen = 0
		stubAllIcons(a)
		tr := ui.NewTester(a.view, panelWidth, panelHeight)
		tr.Frame()
		if err := tr.RightClick("architecture.md"); err != nil {
			t.Fatalf("右键: %v", err)
		}
		tr.Frame()
		tr.Frame()
		save("panel-menu", tr)
	}

	// 9. 文件互传窗口：空闲发送、待发文件、接收、跨网传输中。
	{
		a := testApp(t)
		s := &shareWindow{app: a}
		tr := ui.NewTester(s.view, 760, 680)
		tr.Frame()
		save("share-send-idle", tr)

		s.pick = pickFiles
		s.pending = []share.Item{
			{Path: `D:\docs\季度报告.pdf`, Name: "季度报告.pdf", Size: 2457600},
			{Path: `D:\work\photos`, Name: "photos", Dir: true},
		}
		tr.Frame()
		save("share-send-files", tr)

		s.mode = shareRecv
		tr.Frame()
		save("share-recv-idle", tr)

		s.mode = shareSend
		s.net = &netShare{
			win:     s,
			role:    "sender",
			code:    "k7m2xq",
			stage:   p2pTransfer,
			channel: "p2p",
			via:     "direct",
			note:    "直连已建立，开始发送",
			prog:    p2p.Progress{Done: 3145728, Total: 7340032, File: `D:\docs\季度报告.pdf`},
		}
		tr.Frame()
		save("share-p2p-transfer", tr)
	}
}
