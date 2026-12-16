package main

import (
	"testing"

	"baozi/internal/update"
)

func releaseWithNotes(notes string) *update.Release {
	return &update.Release{Tag: "v0.5.8", Notes: notes}
}

// 更新日志是 release 的 markdown 原文，关于页里只留"能读的文字"：
// 去掉首个标题（页面上已经有"更新日志 · 版本号"）、粗体记号，列表换成 ·，
// 链接只留文字。
func TestNotesPreview(t *testing.T) {
	in := "## 改了什么\n\n" +
		"- **修掉转圈**：信令配对不再死等\n" +
		"- 新增 [局域网旁路](https://example.com/x)\n" +
		"\n" +
		"完整说明见发布页。\n"
	got := notesPreview(in, 12)
	want := "· 修掉转圈：信令配对不再死等\n" +
		"· 新增 局域网旁路\n" +
		"\n" +
		"完整说明见发布页。"
	if got != want {
		t.Fatalf("notesPreview:\n%q\n想要:\n%q", got, want)
	}
}

// 没有标题的说明保持原样（首行不是 # 时一个字都不能少）。
func TestNotesPreviewNoHeading(t *testing.T) {
	got := notesPreview("- 修了转圈\n- 加了日志", 12)
	if got != "· 修了转圈\n· 加了日志" {
		t.Fatalf("结果 = %q", got)
	}
}

// 行数必须收住：发版说明可以很长，全铺开会把关于页撑成一米长。
func TestNotesPreviewTruncates(t *testing.T) {
	in := "第一行\n第二行\n第三行\n第四行"
	got := notesPreview(in, 2)
	if got != "第一行\n第二行\n…" {
		t.Fatalf("截断结果 = %q", got)
	}
}

// 空说明不能返回一串空行 —— 关于页那一块靠它判断"有没有可显示的"。
func TestNotesPreviewEmpty(t *testing.T) {
	if got := notesPreview("  \n\n\t\n", 12); got != "" {
		t.Fatalf("空说明应返回空串，实际 %q", got)
	}
}

// 发布说明为空时 GitHub 只给一句 "Full Changelog: 链接"：
// 日志那一块空着就别显示，而不是把链接摆上去。
func TestNotesPreviewDropsFullChangelog(t *testing.T) {
	if got := notesPreview("**Full Changelog**: https://github.com/x/y/compare/a...b", 12); got != "" {
		t.Fatalf("只剩 Full Changelog 时应为空，实际 %q", got)
	}
	mixed := "修了转圈\n\n**Full Changelog**: https://github.com/x/y/compare/a...b"
	if got := notesPreview(mixed, 12); got != "修了转圈" {
		t.Fatalf("正文里不该留下 Full Changelog，实际 %q", got)
	}
}
