package main

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

// 间距台阶必须是"组内小于组间"，否则分组等于没做：
// 上一版卡片间距 12、段内 10~14，卡片粘成一片、段内反而在呼吸。
func TestSettingsSpacingStepsKeepHierarchy(t *testing.T) {
	if !(gapRow < gapBlock && gapBlock < gapSection) {
		t.Fatalf("间距层级反了：行 %.0f / 块 %.0f / 段 %.0f", gapRow, gapBlock, gapSection)
	}
	if !(fsCaption < fsBody && fsBody < fsLead && fsLead < fsWindow) {
		t.Fatalf("字号台阶没从小到大：%.0f/%.0f/%.0f/%.0f", fsCaption, fsBody, fsLead, fsWindow)
	}
	// 中文在 100% 缩放下 10px 就是一坨笔画。底栏键帽曾经是 10。
	if fsCaption < 11 {
		t.Fatalf("最小字号 %.0f 太小，界面文字不低于 11", fsCaption)
	}
}

// 实际排出来的卡片缝不能小于 gapSection：常量写对了、卡片外面又包一层 Padding，
// 或者 Gap 被别的样式盖掉，画出来照样是粘的。
//
// 量位置必须在**建树的那一趟**里做：Element 只在这一趟有效，隔一趟再用会 panic
// （"element from pass N used in pass M"）。所以套一层 view：照常建树，建完顺手
// 记下这一帧量到的缝（Bounds 给的是上一趟的排版结果，第二趟起才有值）。
func TestSettingsSectionGapMeasured(t *testing.T) {
	a := testApp(t)
	s := &settingsWindow{app: a}
	s.load()
	var gaps []float32
	view := func(c *ui.Context) {
		s.view(c)
		gaps = gaps[:0]
		for i := 1; i < len(s.sectionEls); i++ {
			prev, cur := s.sectionEls[i-1].Bounds(), s.sectionEls[i].Bounds()
			if prev.H > 0 && cur.H > 0 {
				gaps = append(gaps, cur.Y-(prev.Y+prev.H))
			}
		}
	}
	tr := ui.NewTester(view, 900, 820)
	tr.Frame()
	tr.Frame()
	if len(gaps) < 3 {
		t.Fatalf("只量到 %d 段之间的缝", len(gaps))
	}
	for i, gap := range gaps {
		if gap < gapSection-0.5 {
			t.Fatalf("第 %d 段与上一段的缝 %.1f，应不小于 %.0f", i+1, gap, gapSection)
		}
	}
}
