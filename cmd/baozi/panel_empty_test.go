package main

import (
	"testing"

	"baozi/internal/search"

	"github.com/egoist/mygo/ui"
)

// 首屏空态：整块居中，不是一行灰字贴在顶上。
//
// 之前那版是 Padding(20) 的一行说明，底下一大片死白，看着像渲染没画完。
// 这条按真实排版量位置：标题的中心必须落在内容区的中段；三行示例的说明
// 必须左边缘对齐（小片固定宽度换来的，宽度一改就对不上了）。
func TestEmptyHomeCentered(t *testing.T) {
	a := testApp(t)
	tr := ui.NewTester(a.view, panelWidth, panelHeight)
	tr.Frame()

	title, ok := tr.Find("输入关键词，搜文件、应用和命令")
	if !ok {
		t.Fatal("首屏空态没有标题")
	}
	// 456 这条：旧的贴顶版本标题中心在 99 左右。给一点余量，只拦"明显贴顶"。
	if c := title.Y + title.H/2; c < 160 || c > float32(panelHeight)-120 {
		t.Fatalf("空态标题中心在 y=%v，不在内容区中段（面板高 %d）", c, panelHeight)
	}

	// 三行说明的起点必须一样：小片宽度固定，右边那列才是齐的。
	var xs []float32
	for _, s := range []string{"通配符按文件名外形找", "中文应用名的首字母", "名字直接输，中英文都行"} {
		r, ok := tr.Find(s)
		if !ok {
			t.Fatalf("空态少了示例「%s」", s)
		}
		xs = append(xs, r.X)
	}
	for i := 1; i < len(xs); i++ {
		if xs[i] != xs[0] {
			t.Fatalf("示例说明没有对齐：第 %d 行 x=%v，第一行 x=%v", i+1, xs[i], xs[0])
		}
	}

	if !tr.HasText("打开过的项目会留在这片区域") {
		t.Fatal("空态少了一句说明这片区域将来是什么")
	}
}

// 搜不到时：不用列表、整块换空态；查询本身要回显出来，用户才知道匹配的是啥。
func TestNoResultShowsEmptyState(t *testing.T) {
	a := testApp(t)
	a.offline = true
	a.query = "zzzz-没有这个"
	tr := ui.NewTester(a.view, panelWidth, panelHeight)
	tr.Frame()

	if !tr.HasText("没有找到「zzzz-没有这个」") {
		t.Fatalf("空结果没有回显查询：%v", tr.Texts())
	}
	if !tr.HasText("换个短点的关键词，或者试应用中文名的首字母") {
		t.Fatal("空结果没有给一句怎么办")
	}
	// 零条结果时列表不建，滚动条区域必须留空——留着旧矩形会把空白处的
	// 按下误判成"按在滚动条上"，面板在那儿就拖不动了。
	if a.listBar != (ui.Rect{}) {
		t.Fatalf("空结果页不该有滚动条区域，实际 %+v", a.listBar)
	}
}

// 查询太长时回显要截断，不能把整行撑破。
func TestNoResultTruncatesQuery(t *testing.T) {
	a := testApp(t)
	a.offline = true
	a.query = "这是一个特别特别长的查询词组用来测试截断"
	tr := ui.NewTester(a.view, panelWidth, panelHeight)
	tr.Frame()
	if !tr.HasText("没有找到「这是一个特别特别长的查询词组用来测试…」") {
		t.Fatalf("长查询没有按 18 个字截断：%v", tr.Texts())
	}
}

// 写错的模式要和"没搜到"分开说：错在输入，标题用 Warning。
// 只有正则能报语法错 —— 通配那套把 [ 之类的字符都当字面量转义，写不出错。
func TestBadPatternTellsInputIsWrong(t *testing.T) {
	a := testApp(t)
	a.offline = true
	a.regexOn = true
	a.query = "报告("
	a.searchAll(a.query)
	if a.patternErr == "" {
		t.Fatalf("%q 应当记录语法错误", a.query)
	}
	tr := ui.NewTester(a.view, panelWidth, panelHeight)
	tr.Frame()
	if !tr.HasText("正则表达式无效") {
		t.Fatalf("没有提示「正则表达式无效」：%v", tr.Texts())
	}
}

// 条件是"结果数变了要不要换构图"：从有结果到零条，列表整个让给空态，
// 再变回有结果，列表得正常回来（不能记住上一帧的滚动位置算出负数）。
func TestEmptyStateSwitchesWithoutPanic(t *testing.T) {
	a := testApp(t)
	stubAllIcons(a)
	one := []search.Result{{
		Item: search.Item{Name: "a.pdf", Path: `D:\docs\a.pdf`, Ext: ".pdf", Kind: search.KindFile, Hint: `D:\docs`},
	}}
	a.query, a.results = "a", one
	tr := ui.NewTester(a.view, panelWidth, panelHeight)
	tr.Frame()

	a.results = nil
	tr.Frame()
	if !tr.HasText("没有找到「a」") {
		t.Fatal("掉到零条时没有换成空态")
	}

	a.results = one
	tr.Frame()
	tr.Frame()
	if !tr.HasText("a.pdf") {
		t.Fatal("结果回来之后列表没有恢复")
	}
	if a.listBar.W <= 0 {
		t.Fatalf("列表恢复后没有重新记下滚动条区域：%+v", a.listBar)
	}
}
