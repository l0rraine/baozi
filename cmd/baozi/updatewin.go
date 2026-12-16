package main

import (
	"log"

	"baozi/internal/config"
	"baozi/internal/update"
	"baozi/internal/version"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

// 右下角更新弹窗的尺寸（DIP）。
//
// 比设置窗小一大截：它只回答"这一版改了什么、要不要现在装"，
// 摆在任务栏上方不挡正在做的事。
const (
	updateWinW      = 400
	updateWinH      = 340
	updateWinMargin = 16
)

// updateWindow 是"更新"那个右下角对话框。
//
// 主面板右上角的版本号、设置 → 关于里的「下载并更新」都只打开它；
// 真正动安装目录的按钮只有弹窗下面那一个（installUpdate）。
// 弹窗自己只读 application.upd 的快照，后台检查/下载推进度时重画一帧。
type updateWindow struct {
	app   *application
	win   *mygo.Window
	glass *subGlass
}

func newUpdateWindow(a *application) *updateWindow {
	u := &updateWindow{app: a}
	u.win = mygo.NewWindow(mygo.WindowOptions{
		Title:             "Baozi 更新",
		Width:             updateWinW,
		Height:            updateWinH,
		Hidden:            true,
		TitleBarStyle:     mygo.TitleBarHidden,
		HideWindowButtons: true,
		Transparent:       true,
		CornerRadius:      0,
		DisableResize:     true,
		DisableMinimize:   true,
		DisableMaximize:   true,
		// 右下角的小对话框不进任务栏、不挡别的窗口。
		SkipTaskbar: true,
		AlwaysOnTop: true,
		Content:     ui.View(u.view),
	})
	u.glass = a.newSubGlass(u.win, "更新")
	installShadowFollower(u.win, u.glass)
	u.win.OnResize(func() {
		if u.glass == nil {
			return
		}
		u.glass.hideShadow()
		u.glass.refresh(true)
	})
	u.win.OnClose(func(e *mygo.CloseEvent) {
		if a.quitting.Load() {
			return
		}
		e.PreventDefault()
		u.hide()
	})
	return u
}

// openUpdateDialog 打开右下角更新对话框。
//
// 还没查过更新就顺手在后台查一次：用户点版本号就是想看有没有新版，
// 不能只摆一句"还没查过"让他再点一次。
func (a *application) openUpdateDialog() {
	if a.updateWin == nil {
		return
	}
	a.updateWin.show()
	if a.upd.snapshot().At.IsZero() {
		a.checkUpdatesNow(nil)
	}
}

func (u *updateWindow) show() {
	u.placeBottomRight()
	if u.glass != nil {
		installShadowFollower(u.win, u.glass)
		u.glass.show()
		u.glass.refresh(true)
	}
	// 先排一帧让底图和内容就位再 Show，不会先露一个空框。
	u.win.Update(func() {})
	u.win.Show()
	if u.glass != nil {
		u.glass.refresh(true)
		u.glass.refreshShadow()
	}
}

func (u *updateWindow) hide() {
	if u.glass != nil {
		u.glass.hide()
	}
	if u.win != nil {
		u.win.Hide()
	}
}

// placeBottomRight 把弹窗摆到主显示器工作区的右下角（任务栏上方）。
func (u *updateWindow) placeBottomRight() {
	if u.win == nil {
		return
	}
	d := mygo.Screen.PrimaryDisplay()
	wa := d.WorkArea
	x := wa.X + wa.Width - updateWinW - updateWinMargin
	y := wa.Y + wa.Height - updateWinH - updateWinMargin
	u.win.SetPosition(x, y)
}

func (u *updateWindow) view(c *ui.Context) {
	if u.glass != nil && u.app != nil && u.app.frost != nil {
		th := ui.LightTheme()
		if u.app.deskDark {
			th = ui.DarkTheme()
		}
		// 圆角外要透出桌面：noRedirect 窗口透明处会变白，所以交给玻璃底图。
		th.Background = ui.Transparent
		c.SetTheme(th)
	}
	t := c.Theme()
	usePanelFont(t)
	if u.glass != nil {
		c.Root().Background(ui.Transparent)
		if u.glass.bitmap() == nil {
			u.glass.refresh(true)
		}
		if !u.glass.shadowShown() {
			u.glass.refreshShadow()
		}
	} else {
		c.Root().Background(t.Background)
	}

	if u.glass == nil {
		ui.Column(c).Fill().Padding(16, 20).Children(func() { u.body(c, t) })
		return
	}
	ui.Column(c).Fill().Children(func() {
		u.glass.drawBitmap(c)
		pw, ph := u.glass.dipSize()
		ui.Overlay(c, func() {
			ui.Column(c).Absolute().Left(0).Top(0).Size(pw, ph).
				Radius(float32(glassClipRadius)).Clip().
				Background(settingsCanvas(t)).
				Children(func() { u.body(c, t) })
		})
	})
}

// body 是弹窗内容：版本标题 → 更新日志 → 状态/进度 → 底部更新按钮。
func (u *updateWindow) body(c *ui.Context, t *ui.Theme) {
	snap := u.app.upd.snapshot()
	ui.Column(c).Fill().Padding(16, 20).Gap(gapBlock).Children(func() {
		ui.Column(c).Gap(4).Children(func() {
			ui.Text(c, updateDialogTitle(snap)).FontSize(fsLead).Bold().SingleLine()
			ui.Text(c, "当前版本 "+version.Display()).FontSize(fsCaption).
				TextColor(t.TextMuted).SingleLine()
		})

		if snap.Newer {
			if notes := notesPreview(snap.Notes, 6); notes != "" {
				ui.Divider(c)
				ui.Text(c, notes).FontSize(fsBody).TextColor(t.TextMuted)
			}
		}

		if status := updateDialogStatus(snap); status != "" {
			ui.Text(c, status).FontSize(fsBody).SingleLine().
				TextColor(updateStatusColor(t, snap))
		}
		if snap.Installing {
			pct := -1.0
			if snap.HasPercent {
				pct = snap.Percent / 100
			}
			ui.Progress(c, pct)
		}

		// 代理开关从设置挪到这里：更新走不走代理是"这一次更新"的网络选择，
		// 摆在更新弹窗里离动作更近；地址每次现读，跟系统/环境变量保持一致。
		if addr := update.ProxyAddress(); addr != "" {
			on := update.UseProxy()
			if u.app.cfg != nil {
				on = u.app.cfg.UpdatesUseProxy()
			}
			if ui.Checkbox(c, &on, "使用代理 "+addr).Changed() {
				u.setUseProxy(on)
			}
		}

		ui.Spacer(c)

		ui.Row(c).Gap(10).AlignItems(ui.Center).Children(func() {
			switch {
			case snap.Installing:
				// 下载/替换途中不再给可点的按钮，进度行就是当前状态。
			case snap.Newer && snap.ZipURL != "":
				if ui.PrimaryButton(c, "立即更新").Grow(1).Clicked() {
					u.app.installUpdate(snap)
				}
			case snap.Newer && snap.PageURL != "":
				if ui.PrimaryButton(c, "打开下载页").Grow(1).Clicked() {
					openExternal(snap.PageURL)
				}
			default:
				label := "检查更新"
				if snap.Busy {
					label = "正在检查…"
				}
				if ui.PrimaryButton(c, label).Grow(1).Clicked() {
					if !snap.Busy {
						u.app.checkUpdatesNow(func() {
							if u.win != nil {
								u.win.Update(func() {})
							}
						})
					}
				}
			}
			if ui.Button(c, "关闭").Clicked() {
				u.hide()
			}
		})
	})
}

// setUseProxy 立刻切换更新代理并写回配置，下次启动仍按这个选择走。
func (u *updateWindow) setUseProxy(on bool) {
	update.SetUseProxy(on)
	if u.app == nil || u.app.cfg == nil {
		return
	}
	u.app.cfg.Updates.UseProxy = &on
	if u.app.cfgPath == "" {
		return
	}
	if err := config.Save(u.app.cfg, u.app.cfgPath); err != nil {
		log.Printf("保存代理开关: %v", err)
	}
}

// updateDialogStatus 决定弹窗里状态行要不要说话：
// 已经发现新版本时，标题和日志已经把事说完了，再摆一句"发现新版本"就是重复；
// 检查中、失败、下载进度、已是最新这些才需要一行字。
func updateDialogStatus(snap updateSnapshot) string {
	if snap.Newer && !snap.Installing && !snap.Busy && snap.Err == "" && snap.Progress == "" {
		return ""
	}
	return updateStatusText(snap)
}

func updateDialogTitle(snap updateSnapshot) string {
	if snap.Newer {
		return "发现新版本 " + snap.Tag
	}
	return "Baozi " + version.Display()
}

func updateStatusColor(t *ui.Theme, snap updateSnapshot) ui.Color {
	switch {
	case snap.Err != "":
		return t.Warning
	case snap.Newer:
		return t.Accent
	default:
		return t.TextMuted
	}
}
