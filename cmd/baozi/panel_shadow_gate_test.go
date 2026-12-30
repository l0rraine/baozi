package main

import (
	"testing"
	"time"

	"baozi/internal/win"
)

// 主面板投影层必须受 panelUp 门控：面板隐藏时即使收到分辨率/DPI 变化引起的
// OnResize 或延迟的 finishResize，也不能把 BaoziShadowWnd 重新摆到屏幕上。
func TestPanelShadowGateFollowsPanelUp(t *testing.T) {
	a := testApp(t)
	a.pane = paneState{
		ap:     a,
		shadow: &win.Shadow{},
		gate:   func() bool { return a.panelUp.Load() },
	}
	if a.pane.shouldShowShadow() {
		t.Fatal("面板隐藏时（panelUp=false）不应允许显示投影层")
	}
	a.panelUp.Store(true)
	if !a.pane.shouldShowShadow() {
		t.Fatal("面板显示时（panelUp=true）应当允许显示投影层")
	}
	a.panelUp.Store(false)
	if a.pane.shouldShowShadow() {
		t.Fatal("面板再次隐藏后不应允许显示投影层")
	}
	// stopCornerTimer 必须在隐藏时清掉定时器，重复调用也安全。
	a.cornerTimer = time.AfterFunc(time.Hour, func() {})
	a.stopCornerTimer()
	if a.cornerTimer != nil {
		t.Fatal("stopCornerTimer 后定时器应清空")
	}
	a.stopCornerTimer()
}
