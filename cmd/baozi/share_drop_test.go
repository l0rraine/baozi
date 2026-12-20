package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"baozi/internal/share"

	"github.com/egoist/mygo/ui"
)

// dropFixtures 造一个文件和一棵带子目录的文件夹，给拖入测试用。
func dropFixtures(t *testing.T) (file, folder string) {
	t.Helper()
	dir := t.TempDir()
	file = filepath.Join(dir, "note.txt")
	if err := os.WriteFile(file, []byte("hi"), 0o644); err != nil {
		t.Fatal(err)
	}
	folder = filepath.Join(dir, "assets")
	if err := os.MkdirAll(filepath.Join(folder, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(folder, "sub", "a.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	return file, folder
}

// 拖进来的东西按实际类型走对应的「添加文件 / 添加文件夹」，列表和按钮文案跟着出来。
func TestDropFilesAndFolders(t *testing.T) {
	a := testApp(t)
	file, folder := dropFixtures(t)

	s := &shareWindow{app: a, mode: shareSend, way: wayLAN}
	tr := ui.NewTester(s.view, 760, 680)
	tr.Frame()

	if !tr.DropFiles(380, 340, file) {
		t.Fatal("窗口没接住拖进来的文件")
	}
	if s.pick != pickFiles || len(s.pending) != 1 || s.pending[0].Path != file || s.pending[0].Dir {
		t.Fatalf("拖文件后状态不对：pick=%d pending=%+v", s.pick, s.pending)
	}
	if s.status != "已添加 1 项，点「生成链接」开始分享" {
		t.Fatalf("拖文件后状态 = %q", s.status)
	}
	if !tr.HasText("note.txt") {
		t.Fatal("拖入的文件没出现在列表里")
	}

	// 拖文件夹：按文件夹算；和文件互斥，原文件被换出去。
	if !tr.DropFiles(380, 340, folder) {
		t.Fatal("窗口没接住拖进来的文件夹")
	}
	if s.pick != pickFolders || len(s.pending) != 1 || !s.pending[0].Dir || s.pending[0].Name != "assets" {
		t.Fatalf("拖文件夹后状态不对：pick=%d pending=%+v", s.pick, s.pending)
	}
	if s.status != "已换成发文件夹，原来那 1 项移出去了" {
		t.Fatalf("换成文件夹后状态 = %q", s.status)
	}
	if !tr.HasText("assets") {
		t.Fatal("拖入的文件夹没出现在列表里")
	}
}

// 拖进来的文件/文件夹混在一起时按"发文件"算，两个都加进去。
func TestDropMixedPaths(t *testing.T) {
	a := testApp(t)
	file, folder := dropFixtures(t)

	s := &shareWindow{app: a, mode: shareSend, way: wayLAN}
	tr := ui.NewTester(s.view, 760, 680)
	tr.Frame()

	if !tr.DropFiles(380, 340, file, folder) {
		t.Fatal("窗口没接住拖进来的混合路径")
	}
	if s.pick != pickFiles || len(s.pending) != 2 {
		t.Fatalf("混合拖入后状态不对：pick=%d pending=%+v", s.pick, s.pending)
	}
	if s.status != "已添加 2 项，点「生成链接」开始分享" {
		t.Fatalf("混合拖入后状态 = %q", s.status)
	}
}

// 分享已经开着时拖进来就是追加：直接进会话，对方刷新清单就能看见。
func TestDropIntoActiveSession(t *testing.T) {
	a := testApp(t)
	file, folder := dropFixtures(t)
	sess, err := share.Start("", time.Hour)
	if err != nil {
		t.Fatalf("share.Start: %v", err)
	}
	defer sess.Stop()

	s := &shareWindow{app: a, session: sess}
	tr := ui.NewTester(s.view, 760, 680)
	tr.Frame()

	if !tr.DropFiles(380, 340, file) {
		t.Fatal("共享中窗口没接住拖进来的文件")
	}
	if s.status != "已添加 1 项" {
		t.Fatalf("共享中拖入后状态 = %q", s.status)
	}
	// 再拖一次同一个文件：去重，不重复加。
	if !tr.DropFiles(380, 340, file) {
		t.Fatal("第二次拖入没被接住")
	}
	if s.status != "没有新增（可能已在列表里）" {
		t.Fatalf("重复拖入后状态 = %q", s.status)
	}
	items := sess.Items()
	if len(items) != 1 || items[0].Path != file {
		t.Fatalf("会话条目不对：%+v", items)
	}
	// 拖文件夹继续追进同一个会话。
	if !tr.DropFiles(380, 340, folder) {
		t.Fatal("共享中拖入文件夹没被接住")
	}
	if items := sess.Items(); len(items) != 2 {
		t.Fatalf("会话应有 2 项，实际 %+v", items)
	}
}

// 跨网正在传的时候清单已经是快照，拖入不能假装收下了：明确拒绝并说原因。
func TestDropBlockedWhileP2PRunning(t *testing.T) {
	a := testApp(t)
	file, _ := dropFixtures(t)

	s := &shareWindow{app: a, mode: shareSend, way: wayP2P}
	s.ensureNet()
	s.net.set(func() {
		s.net.role = "sender"
		s.net.stage = p2pTransfer
	})
	tr := ui.NewTester(s.view, 760, 680)
	tr.Frame()

	tr.DropFiles(380, 340, file)
	if len(s.pending) != 0 {
		t.Fatalf("传输中不该把条目加进列表：%+v", s.pending)
	}
	if s.status != "这次正在传，等结束再拖" {
		t.Fatalf("传输中拖入的状态 = %q", s.status)
	}
}

// 接收页拖进来不生效，并说明该去哪一页。
func TestDropIgnoredOnRecvPage(t *testing.T) {
	a := testApp(t)
	file, _ := dropFixtures(t)

	s := &shareWindow{app: a, mode: shareRecv, way: wayLAN}
	tr := ui.NewTester(s.view, 760, 680)
	tr.Frame()

	tr.DropFiles(380, 340, file)
	if len(s.pending) != 0 {
		t.Fatalf("接收页不该收下拖入：%+v", s.pending)
	}
	if s.status != "先切到「发送」页再拖" {
		t.Fatalf("接收页拖入的状态 = %q", s.status)
	}
}

// 类型判定：只看实际路径；全读不到返回 pickNone。
func TestDropKind(t *testing.T) {
	file, folder := dropFixtures(t)
	cases := []struct {
		name  string
		paths []string
		want  int
	}{
		{"文件", []string{file}, pickFiles},
		{"文件夹", []string{folder}, pickFolders},
		{"混合", []string{file, folder}, pickFiles},
		{"不存在", []string{filepath.Join(t.TempDir(), "nope")}, pickNone},
		{"空", nil, pickNone},
	}
	for _, c := range cases {
		if got := dropKind(c.paths); got != c.want {
			t.Fatalf("%s：dropKind = %d，期望 %d", c.name, got, c.want)
		}
	}
}

// 拖动经过窗口时盖的那层提示：能加和不能加时的文字不一样。
func TestDropOverlayHint(t *testing.T) {
	a := testApp(t)
	s := &shareWindow{app: a, mode: shareSend, way: wayLAN}
	tr := ui.NewTester(func(c *ui.Context) {
		s.dropOverlay(c, c.Theme(), 760, 680)
	}, 760, 680)
	tr.Frame()
	if !tr.HasText("松手：把拖进来的加进这次要发的东西") {
		t.Fatalf("可加时提示不对：%v", tr.Texts())
	}

	s.mode = shareRecv
	tr2 := ui.NewTester(func(c *ui.Context) {
		s.dropOverlay(c, c.Theme(), 760, 680)
	}, 760, 680)
	tr2.Frame()
	if !tr2.HasText("先切到「发送」页再拖") {
		t.Fatalf("接收页提示不对：%v", tr2.Texts())
	}
}
