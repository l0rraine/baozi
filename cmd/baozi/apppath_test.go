package main

import (
	"strings"
	"testing"

	"baozi/internal/search"

	"github.com/egoist/mygo/ui"
)

func TestResultPathForApp(t *testing.T) {
	const exe = `D:\Program Files (x86)\Steam\steam.exe`
	app := search.Result{Item: search.Item{
		Name: "Steam",
		Path: `shell:AppsFolder\` + exe,
		Kind: search.KindApp,
	}}
	if got := resultPath(app); got != exe {
		t.Fatalf("应用的 shell 路径应还原为 %q，实际 %q", exe, got)
	}
	if !hasContainingFolder(app) {
		t.Fatal("还原出真实路径的应用应允许打开文件夹/拷贝路径")
	}
	if got := dirOf(app); got != `D:\Program Files (x86)\Steam` {
		t.Fatalf("应用目录应为安装目录，实际 %q", got)
	}
	// 命令和纯虚拟项仍然没有路径。
	if resultPath(search.Result{Item: search.Item{Name: "锁屏", Path: "lock.exe", Kind: search.KindCommand}}) != "" {
		t.Fatal("命令不该有真实路径")
	}
	if resultPath(search.Result{Item: search.Item{Name: "某应用", Path: "shell:AppsFolder", Kind: search.KindApp}}) != "" {
		t.Fatal("没有 ID 的 shell 项不该有真实路径")
	}
}

// 搜到的应用（Path 是 shell:AppsFolder\<ID>）右键菜单里的两项必须能点，
// 且作用于还原后的真实路径，而不是把 shell:AppsFolder\… 原样交出去。
func TestAppContextMenuUsesRealPath(t *testing.T) {
	const (
		exe = `D:\Program Files (x86)\Steam\steam.exe`
		dir = `D:\Program Files (x86)\Steam`
	)
	a := testApp(t)
	a.query = "steam"
	a.results = []search.Result{{Item: search.Item{
		Name: "Steam",
		Path: `shell:AppsFolder\` + exe,
		Kind: search.KindApp,
		Hint: "应用",
	}}}
	a.chosen = 0
	stubAllIcons(a)
	tr := ui.NewTester(a.view, panelWidth, panelHeight)
	tr.Frame()

	if err := tr.RightClick("Steam"); err != nil {
		t.Fatalf("右键 Steam：%v", err)
	}
	if err := tr.ChooseMenuItem("打开所在文件夹"); err != nil {
		t.Fatalf("应用应能选「打开所在文件夹」：%v", err)
	}
	tr.Frame()
	if !strings.Contains(a.status, dir) || strings.Contains(a.status, "shell:") {
		t.Fatalf("打开文件夹应作用于 %q，实际状态：%q", dir, a.status)
	}

	if err := tr.RightClick("Steam"); err != nil {
		t.Fatalf("再次右键 Steam：%v", err)
	}
	if err := tr.ChooseMenuItem("拷贝路径"); err != nil {
		t.Fatalf("应用应能选「拷贝路径」：%v", err)
	}
	tr.Frame()
	if !strings.Contains(a.status, exe) || strings.Contains(a.status, "shell:") {
		t.Fatalf("拷贝路径应复制 %q，实际状态：%q", exe, a.status)
	}
}
