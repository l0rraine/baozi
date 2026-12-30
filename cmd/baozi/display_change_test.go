package main

import (
	"image"
	"testing"

	"github.com/egoist/mygo/ui"
)

// 更新弹窗也得算"自家在屏上的窗口"：以前 selfWindowOnScreen / selfCaptureWindows
// 都漏了它，弹窗开着时抓屏会把弹窗自己糊进玻璃。
func TestSelfWindowOnScreenIncludesUpdateWin(t *testing.T) {
	a := testApp(t)
	updGlass := &subGlass{name: "更新"}
	updGlass.pane.visible = true
	a.updateWin = &updateWindow{glass: updGlass}

	if got := a.selfWindowOnScreen(nil, false); got != "更新弹窗" {
		t.Fatalf("屏上有更新弹窗，实际报 %q", got)
	}
	if got := a.selfWindowOnScreen(updGlass, false); got != "" {
		t.Fatalf("正是为更新弹窗抓屏，不该把它算脏，实际报 %q", got)
	}
	a.panelUp.Store(true)
	if got := a.selfWindowOnScreen(nil, true); got != "更新弹窗" {
		t.Fatalf("ownPanel=true 时面板不算脏，但更新弹窗仍该算，实际报 %q", got)
	}
	if got := a.selfWindowOnScreen(nil, false); got != "启动面板" {
		t.Fatalf("面板优先报，实际 %q", got)
	}
}

// 分辨率一变，旧分辨率的磨砂底片、磨砂图和取景原点全部作废；
// frostGen 要 +1，底图缓存才能跟着失效。
func TestClearFrostSnapshot(t *testing.T) {
	a := testApp(t)
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	a.deskHalf = img
	a.frostBase = img
	a.frostSmall = img
	a.frost = ui.NewBitmap(img)
	a.screenW, a.screenH, a.screenX, a.screenY = 2560, 1440, 0, 0
	a.frostGen = 7

	a.clearFrostSnapshot()
	if a.deskHalf != nil || a.frostBase != nil || a.frostSmall != nil || a.frost != nil {
		t.Fatal("旧分辨率的底片/磨砂图没清掉")
	}
	if a.screenW != 0 || a.screenH != 0 || a.screenX != 0 || a.screenY != 0 {
		t.Fatalf("取景原点没归零：%d,%d %dx%d", a.screenX, a.screenY, a.screenW, a.screenH)
	}
	if a.frostGen != 8 {
		t.Fatalf("frostGen = %d，期望 8", a.frostGen)
	}
}

// 主面板收着、屏上只有一个子窗时，分辨率变化要让它重抓一次干净底片；
// 主面板开着或有多个自家窗口时不能重抓，否则会把自家窗口截进玻璃。
func TestCanRecaptureForSub(t *testing.T) {
	a := testApp(t)
	settings := &subGlass{name: "设置"}
	settings.pane.visible = true
	settings.pane.hostShown = true
	a.settings = &settingsWindow{glass: settings}

	if !canRecaptureForSub(a, settings) {
		t.Fatal("面板收着、只有设置窗可见时应该能重抓")
	}

	share := &subGlass{name: "文件互传"}
	share.pane.visible = true
	share.pane.hostShown = true
	a.share = &shareWindow{glass: share}
	if canRecaptureForSub(a, settings) || canRecaptureForSub(a, share) {
		t.Fatal("两个子窗同时在屏上时不能重抓（排除不了对方）")
	}

	a.share = nil
	a.panelUp.Store(true)
	if canRecaptureForSub(a, settings) {
		t.Fatal("主面板在屏上时不能重抓")
	}
}
