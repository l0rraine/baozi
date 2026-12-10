package main

import "testing"

// 索引服务的状态文案：三种"没心跳"的情况不能混成一句。
//
// 用户装完默认选项（两个都勾）打开设置，看到的必须是"已启动，正在建首轮索引"，
// 而不是"已安装但未运行"——后者听起来像选项没生效。
func TestIndexServiceStateText(t *testing.T) {
	cases := []struct {
		name                string
		alive, running, ins bool
		want                string
	}{
		{"心跳新鲜", true, true, true, "运行中（USN 增量维护，主程序无需管理员权限）"},
		{"已启动但还在建首轮", false, true, true, "已启动，正在建首轮索引（本轮建完自动转「运行中」）"},
		{"装了没启动", false, false, true, "已安装但未运行"},
		{"没装", false, false, false, "未安装（用目录扫描，普通权限即可）"},
	}
	for _, c := range cases {
		got := indexServiceStateText(c.alive, c.running, c.ins)
		if got != c.want {
			t.Errorf("%s：得到 %q，想要 %q", c.name, got, c.want)
		}
	}
}
