package config

import (
	"encoding/json"
	"testing"
)

// 更新开关的缺省值：自动查开。
//
// 自动下载并安装、系统通知提醒都已去掉 —— 发现新版只自动弹右下角更新弹窗。
func TestUpdatesDefaults(t *testing.T) {
	var c Config
	if !c.UpdateAutoCheck() {
		t.Error("自动检查缺省应为开")
	}
}

// 老配置里只有 autoCheck：读进来不影响自动检查。
// 旧配置里的 autoInstall / notify 即使有值，也不该再触发任何行为。
func TestUpdatesOldConfig(t *testing.T) {
	var c Config
	if err := json.Unmarshal([]byte(`{"updates":{"autoCheck":false,"autoInstall":true,"notify":true}}`), &c); err != nil {
		t.Fatal(err)
	}
	if c.UpdateAutoCheck() {
		t.Error("显式 false 应关掉自动检查")
	}
}

func TestUpdatesOldConfigDefaultsOn(t *testing.T) {
	var c Config
	if err := json.Unmarshal([]byte(`{"updates":{"notify":false}}`), &c); err != nil {
		t.Fatal(err)
	}
	if !c.UpdateAutoCheck() {
		t.Error("没配过 autoCheck 时自动检查应缺省为开")
	}
}
