package main

import (
	"testing"

	"baozi/internal/update"
	"baozi/internal/version"

	"github.com/egoist/mygo/ui"
)

func withVersion(t *testing.T, v string) {
	t.Helper()
	old := version.Version
	version.Version = v
	t.Cleanup(func() { version.Version = old })
}

// 面板右上角不再是 "Baozi" 字样，而是当前版本号；有新版本时旁边出现 new。
func TestPanelTopRightShowsVersionAndNewBadge(t *testing.T) {
	withVersion(t, "v0.5.7")
	a := testApp(t)
	tr := ui.NewTester(a.view, panelWidth, panelHeight)
	tr.Frame()
	if !tr.HasText("v0.5.7") {
		t.Fatalf("右上角没显示版本号：%v", tr.Texts())
	}
	if tr.HasText("Baozi") {
		t.Fatalf("右上角还留着 Baozi 字样：%v", tr.Texts())
	}
	if tr.HasText("new") {
		t.Fatal("没有新版本时不该显示 new")
	}

	a.upd.ok(&update.Release{Tag: "v0.5.8", ZipURL: "https://example.com/baozi.zip"})
	tr.Frame()
	if !tr.HasText("new") {
		t.Fatalf("发现新版本后右上角没显示 new：%v", tr.Texts())
	}
}

// 右下角更新弹窗：有新版本时写清版本、更新日志，下面是更新按钮。
func TestUpdateDialogShowsInfoAndUpdateButton(t *testing.T) {
	withVersion(t, "v0.5.7")
	a := testApp(t)
	a.upd.ok(&update.Release{
		Tag:    "v0.5.8",
		ZipURL: "https://example.com/baozi.zip",
		Notes:  "## 改动\n\n- 跨网互传不再转圈\n- 设置页多了更新日志\n",
	})
	u := &updateWindow{app: a}
	tr := ui.NewTester(u.view, updateWinW, updateWinH)
	tr.Frame()
	for _, want := range []string{
		"发现新版本 v0.5.8", "当前版本 v0.5.7", "跨网互传不再转圈", "立即更新", "关闭",
	} {
		if !tr.HasText(want) {
			t.Fatalf("更新弹窗里缺少「%s」：%v", want, tr.Texts())
		}
	}
}

// 已是最新时按钮换成「检查更新」，不摆更新日志。
func TestUpdateDialogLatestOffersCheck(t *testing.T) {
	withVersion(t, "v0.5.8")
	a := testApp(t)
	a.upd.ok(&update.Release{Tag: "v0.5.8", Notes: "## 改动\n- 这一版已经装了"})
	u := &updateWindow{app: a}
	tr := ui.NewTester(u.view, updateWinW, updateWinH)
	tr.Frame()
	if !tr.HasText("检查更新") {
		t.Fatalf("已是最新时应该给「检查更新」：%v", tr.Texts())
	}
	if tr.HasText("立即更新") {
		t.Fatal("已是最新时不该出现「立即更新」")
	}
	if tr.HasText("这一版已经装了") {
		t.Fatal("已是最新时不该摆更新日志")
	}
}

// 安装途中显示下载进度（文字 + 进度百分比），不再给可点的更新按钮。
func TestUpdateDialogShowsDownloadProgress(t *testing.T) {
	withVersion(t, "v0.5.7")
	a := testApp(t)
	a.upd.ok(&update.Release{Tag: "v0.5.8", ZipURL: "https://example.com/baozi.zip"})
	if !a.upd.beginInstall() {
		t.Fatal("抢安装状态失败")
	}
	a.setUpdProgressPct("正在下载 v0.5.8… 42%（3.0/7.0 MB）", 42)
	u := &updateWindow{app: a}
	tr := ui.NewTester(u.view, updateWinW, updateWinH)
	tr.Frame()
	if !tr.HasText("正在下载 v0.5.8… 42%") {
		t.Fatalf("弹窗没显示下载进度：%v", tr.Texts())
	}
	if tr.HasText("立即更新") {
		t.Fatal("下载途中不该还留着「立即更新」按钮")
	}
	snap := a.upd.snapshot()
	if !snap.HasPercent || snap.Percent != 42 {
		t.Fatalf("进度快照 = %+v，期望 42%%", snap)
	}
}
