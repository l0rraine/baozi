package config

import (
	"encoding/json"
	"testing"
)

// 三个更新开关的缺省值：自动查、提醒都开，自动安装必须关。
//
// 自动安装那条路会覆盖安装目录并让程序退出，用户没点过就发生属于事故，
// 所以它的默认值不是"顺手也开"，而是明确的 false。
func TestUpdatesDefaults(t *testing.T) {
	var c Config
	if !c.UpdateAutoCheck() {
		t.Error("自动检查缺省应为开")
	}
	if !c.UpdateNotify() {
		t.Error("提醒缺省应为开")
	}
	if c.UpdateAutoInstall() {
		t.Error("自动安装缺省必须是关")
	}
}

// 老配置里只有 autoCheck：读进来不能因为缺了 notify 就变成"不提醒"，
// 也不能因为缺了 autoInstall 就变成"自己装"。
func TestUpdatesOldConfig(t *testing.T) {
	var c Config
	if err := json.Unmarshal([]byte(`{"updates":{"autoCheck":false}}`), &c); err != nil {
		t.Fatal(err)
	}
	if c.UpdateAutoCheck() {
		t.Error("显式 false 应关掉自动检查")
	}
	if !c.UpdateNotify() {
		t.Error("没配过的提醒仍应为开")
	}
	if c.UpdateAutoInstall() {
		t.Error("没配过的自动安装仍应为关")
	}
}

func TestUpdatesExplicitOff(t *testing.T) {
	var c Config
	if err := json.Unmarshal([]byte(`{"updates":{"notify":false,"autoInstall":true}}`), &c); err != nil {
		t.Fatal(err)
	}
	if c.UpdateNotify() {
		t.Error("显式 false 应关掉提醒")
	}
	if !c.UpdateAutoInstall() {
		t.Error("显式 true 应打开自动安装")
	}
}
