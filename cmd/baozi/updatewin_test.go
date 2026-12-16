package main

import (
	"os"
	"strings"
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

// 弹窗高度跟内容走：已是最新时不该还留着 340 高的大块空白，有日志/在下载时再长高。
func TestUpdateDialogHeightFitsContent(t *testing.T) {
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:7892")
	latest := updateDialogHeight(updateSnapshot{Tag: "v0.5.8"})
	if latest > 240 {
		t.Fatalf("已是最新时弹窗还是太高：%d", latest)
	}
	newer := updateDialogHeight(updateSnapshot{
		Tag: "v0.5.9", Newer: true,
		Notes: "## 改动\n\n- 跨网互传不再转圈\n- 右上角显示版本号\n- 更新改成右下角弹窗\n",
	})
	if newer <= latest {
		t.Fatalf("有新版本和更新日志时应该更高：latest=%d newer=%d", latest, newer)
	}
	if newer > updateWinMaxH {
		t.Fatalf("弹窗高度超过上限：%d", newer)
	}
	installing := updateDialogHeight(updateSnapshot{
		Tag: "v0.5.9", Newer: true, Installing: true,
		Notes: "## 改动\n\n- 跨网互传不再转圈\n",
	})
	if installing <= latest {
		t.Fatalf("下载中加上进度条应更高：latest=%d installing=%d", latest, installing)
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
	tr := ui.NewTester(u.view, updateWinW, updateDialogHeight(a.upd.snapshot()))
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
	tr := ui.NewTester(u.view, updateWinW, updateDialogHeight(a.upd.snapshot()))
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

// 代理开关现在在右下角更新弹窗里：地址打开时现读，点掉立刻生效并写回配置。
func TestUpdateDialogProxyCheckbox(t *testing.T) {
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:7892")
	old := update.UseProxy()
	update.SetUseProxy(true)
	t.Cleanup(func() { update.SetUseProxy(old) })

	a := testApp(t)
	u := &updateWindow{app: a}
	tr := ui.NewTester(u.view, updateWinW, updateDialogHeight(a.upd.snapshot()))
	tr.Frame()
	if !tr.HasText("使用代理 127.0.0.1:7892") {
		t.Fatalf("更新弹窗里没有代理开关：%v", tr.Texts())
	}
	if err := tr.Click("使用代理 127.0.0.1:7892"); err != nil {
		t.Fatalf("点代理开关失败：%v", err)
	}
	tr.Frame()
	if a.cfg.UpdatesUseProxy() {
		t.Fatal("点掉后配置里还是开着代理")
	}
	if update.UseProxy() {
		t.Fatal("点掉后没立刻关掉代理")
	}
	if got := update.ProxySummary(); got != "直连（已关掉代理）" {
		t.Fatalf("关掉后还在走代理：%q", got)
	}
	raw, err := os.ReadFile(a.cfgPath)
	if err != nil {
		t.Fatalf("读回 config.json 失败：%v", err)
	}
	if !strings.Contains(string(raw), `"useProxy": false`) {
		t.Fatalf("config.json 里没落盘 useProxy=false：\n%s", string(raw))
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
	tr := ui.NewTester(u.view, updateWinW, updateDialogHeight(a.upd.snapshot()))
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
