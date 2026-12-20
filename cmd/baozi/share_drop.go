package main

import (
	"os"

	"github.com/egoist/mygo/ui"
)

// 互传窗口支持把文件/文件夹从资源管理器直接拖进来。
// 拖进来的东西和点「添加文件 / 添加文件夹」走同一条路：同一份列表、同样的
// 互斥和去重规则，只是不用再开一层文件选择框。
//
// 类型按拖进来的实际内容定：拖的全是文件夹就算「发文件夹」，夹着文件就算
// 「发文件」——和那两个按钮各自点一次完全一致。

// dropKind 看这批路径里有什么，决定这次算发文件夹还是发文件。
// 全部读不到返回 pickNone。
func dropKind(paths []string) int {
	dirs, files := 0, 0
	for _, p := range paths {
		st, err := os.Stat(p)
		if err != nil {
			continue
		}
		if st.IsDir() {
			dirs++
		} else {
			files++
		}
	}
	switch {
	case files > 0:
		return pickFiles
	case dirs > 0:
		return pickFolders
	}
	return pickNone
}

// dropBlocker 返回"现在不能收拖入"的原因；空串表示可以加。
//
// 跨网发送一开跑，清单在开头就读走成了快照：这次传输中再拖进来的东西不会
// 被发出去，所以得当场说清楚，别让用户以为已经加进去了。
func (s *shareWindow) dropBlocker() string {
	if s.mode != shareSend {
		return "先切到「发送」页再拖"
	}
	if s.session != nil {
		return ""
	}
	sn := s.netStage()
	if sn.role == "sender" && (sn.stage == p2pWaiting || sn.stage == p2pLinking || sn.stage == p2pTransfer) {
		return "这次正在传，等结束再拖"
	}
	return ""
}

// dropPaths 处理一次落进窗口的文件路径。
func (s *shareWindow) dropPaths(paths []string) {
	if len(paths) == 0 {
		return
	}
	if why := s.dropBlocker(); why != "" {
		s.status = why
		s.refresh()
		return
	}
	kind := dropKind(paths)
	if kind == pickNone {
		s.status = "拖进来的东西读不到（路径不存在？）"
		s.refresh()
		return
	}
	s.add(kind, paths)
}

// dropOverlay 是拖动经过窗口时盖在最上面的提示：说清楚松手会发生什么。
// 不能加的时候用灰字说明原因；别让界面看起来像是可以落下去的。
func (s *shareWindow) dropOverlay(c *ui.Context, t *ui.Theme, w, h float32) {
	blocker := s.dropBlocker()
	bg, border, fg := t.Accent.Alpha(0.08), t.Accent.Alpha(0.55), t.Accent
	msg := "松手：把拖进来的加进这次要发的东西"
	if blocker != "" {
		bg, border, fg = t.Surface.Alpha(0.85), t.Border, t.TextMuted
		msg = blocker
	}
	// 整层 PassThrough：提示盖在内容上，但不能把拖进来的那一下挡掉——
	// 命中链要能穿过它回到底下的内容列，drop 才落得到。
	ui.Column(c).Absolute().Left(0).Top(0).Size(w, h).
		Radius(float32(glassClipRadius)).Clip().Background(bg).PassThrough().
		AlignItems(ui.Center).Justify(ui.Center).Children(func() {
		ui.Row(c).Padding(10, 16).Radius(10).Background(t.Surface).
			BorderWidth(1).BorderColor(border).PassThrough().Children(func() {
			ui.Text(c, msg).FontSize(fsLead).TextColor(fg).PassThrough()
		})
	})
}

// addHint 是"添加成功之后该点哪个按钮"：跟发送方式走，跨网那条路的按钮叫
// 「生成短码」而不是「生成链接」。
func addHint(way int) string {
	if way == wayP2P {
		return "生成短码"
	}
	return "生成链接"
}
