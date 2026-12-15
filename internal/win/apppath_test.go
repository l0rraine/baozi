package win

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestResolveAppPath(t *testing.T) {
	// 桌面应用的 ID 直接就是 exe 路径：剥掉 shell 前缀即可，不需要碰 Shell。
	const exe = `D:\Program Files (x86)\Steam\steam.exe`
	if got := ResolveAppPath(`shell:AppsFolder\`+exe, "Steam"); got != exe {
		t.Fatalf("应还原为 %q，实际 %q", exe, got)
	}
	// 历史里本来就存真实路径的应用条目要原样返回。
	if got := ResolveAppPath(exe, "Steam"); got != exe {
		t.Fatalf("真实路径不该被改：%q", got)
	}
	// 网址快捷方式不是文件，没有真实路径。
	if got := ResolveAppPath(`shell:AppsFolder\https://example.com/`, "主页"); got != "" {
		t.Fatalf("网址快捷方式不应解析出路径，实际 %q", got)
	}
	if got := ResolveAppPath("shell:AppsFolder", "某个应用"); got != "" {
		t.Fatalf("只有前缀没有 ID 应返回空，实际 %q", got)
	}
	if got := ResolveAppPath("", "空"); got != "" {
		t.Fatalf("空路径应返回空，实际 %q", got)
	}
}

func TestResolveAppPathKnownFolderGUID(t *testing.T) {
	const id = `{1AC14E77-02E7-4E5D-B744-2EB1AE5198B7}\cmd.exe` // System32
	root := os.Getenv("SystemRoot")
	if root == "" {
		t.Skip("没有 SystemRoot")
	}
	want := filepath.Join(root, "System32", "cmd.exe")
	if _, err := os.Stat(want); err != nil {
		t.Skipf("本机没有 %s", want)
	}
	if got := ResolveAppPath(`shell:AppsFolder\`+id, "命令提示符"); !strings.EqualFold(got, want) {
		t.Fatalf("应还原为 %q，实际 %q", want, got)
	}
}

// 快捷方式索引是 COM 调用，至少走一遍确保不崩，且解析出来的目标都是绝对路径。
func TestWarmAppShortcuts(t *testing.T) {
	WarmAppShortcuts()
	idx := shortcutIndex()
	if idx == nil {
		t.Fatal("索引不应为空")
	}
	for id, target := range idx.byID {
		if !filepath.IsAbs(target) {
			t.Fatalf("快捷方式 %q 的目标不是绝对路径：%q", id, target)
		}
	}
}
