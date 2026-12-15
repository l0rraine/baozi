package config

import (
	"encoding/json"
	"testing"
)

// 两个更新开关的缺省值：自动查、提醒都开。
//
// 自动下载并安装那条路已经去掉 —— 替换安装目录并重启必须由用户在弹窗里点一下。
func TestUpdatesDefaults(t *testing.T) {
	var c Config
	if !c.UpdateAutoCheck() {
		t.Error("自动检查缺省应为开")
	}
	if !c.UpdateNotify() {
		t.Error("提醒缺省应为开")
	}
}

// 老配置里只有 autoCheck：读进来不能因为缺了 notify 就变成"不提醒"。
// 旧配置里的 autoInstall 即使有值，也不该再触发任何自动安装。
func TestUpdatesOldConfig(t *testing.T) {
	var c Config
	if err := json.Unmarshal([]byte(`{"updates":{"autoCheck":false,"autoInstall":true}}`), &c); err != nil {
		t.Fatal(err)
	}
	if c.UpdateAutoCheck() {
		t.Error("显式 false 应关掉自动检查")
	}
	if !c.UpdateNotify() {
		t.Error("没配过的提醒仍应为开")
	}
}

func TestUpdatesExplicitOff(t *testing.T) {
	var c Config
	if err := json.Unmarshal([]byte(`{"updates":{"notify":false}}`), &c); err != nil {
		t.Fatal(err)
	}
	if c.UpdateNotify() {
		t.Error("显式 false 应关掉提醒")
	}
}
