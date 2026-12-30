package main

import (
	"log"
	"math"
	"strings"

	"baozi/internal/config"
	"baozi/internal/update"
	"baozi/internal/version"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

// 右下角更新弹窗的尺寸（DIP）。
//
// 宽度固定，高度按内容算：已是最新时只有三四行，再撑 340 高就是一大块空白；
// 有更新日志或下载进度时再长高。updateDialogHeight 负责估高度，show/fit 应用。
const (
	updateWinW        = 400
	updateWinMinH     = 180
	updateWinMaxH     = 560
	updateWinMargin   = 16
	updateDialogPadH  = 64 // 外层 + 内容层各 16 上下内边距
	updateDialogGap   = 12 // gapBlock
	updateDialogBtnH  = 31 // 主按钮高度（13px 字 + 6px 上下内边距）
	updateDialogProgH = 6  // 进度条高度
)

// updateWindow 是"更新"那个右下角对话框。
//
// 主面板右上角的版本号、设置 → 关于里的「下载并更新」都只打开它；
// 真正动安装目录的按钮只有弹窗下面那一个（installUpdate）。
// 弹窗自己只读 application.upd 的快照，后台检查/下载推进度时重画一帧。
type updateWindow struct {
	app    *application
	win    *mygo.Window
	glass  *subGlass
	height int
}

func newUpdateWindow(a *application) *updateWindow {
	u := &updateWindow{app: a}
	u.win = mygo.NewWindow(mygo.WindowOptions{
		Title:             "Baozi 更新",
		Width:             updateWinW,
		Height:            updateWinMinH,
		Hidden:            true,
		TitleBarStyle:     mygo.TitleBarHidden,
		HideWindowButtons: true,
		Transparent:       true,
		CornerRadius:      0,
		DisableResize:     true,
		DisableMinimize:   true,
		DisableMaximize:   true,
		// 右下角的小对话框不进任务栏、也不强行置顶遮挡其他窗口；
		// 点外部失焦或按 Esc 即可收起。
		SkipTaskbar: true,
		AlwaysOnTop: false,
		Content:     ui.View(u.view),
	})
	u.glass = a.newSubGlass(u.win, "更新")
	installShadowFollower(u.win, u.glass)
	u.win.OnResize(func() {
		if u.glass == nil {
			return
		}
		u.glass.hideShadow()
		if !u.glass.pane.visible || !u.glass.pane.hostShown {
			return
		}
		u.glass.refresh(true)
	})
	u.win.OnBlur(func() {
		// 下载/替换途中不自动收起，方便继续看进度；其他情况失焦即关。
		if u.app != nil && u.app.upd.snapshot().Installing {
			return
		}
		u.hide()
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
	u.fit()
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

// fit 按当前快照算弹窗高度；只在高度变了时改窗口，避免进度刷新每帧都动窗口。
func (u *updateWindow) fit() {
	if u.win == nil || u.app == nil {
		return
	}
	h := updateDialogHeight(u.app.upd.snapshot())
	if h == u.height {
		return
	}
	u.height = h
	u.win.SetSize(updateWinW, h)
	if u.win.IsVisible() {
		u.placeBottomRight()
	}
}

// placeBottomRight 把弹窗摆到主显示器工作区的右下角（任务栏上方）。
func (u *updateWindow) placeBottomRight() {
	if u.win == nil {
		return
	}
	d := mygo.Screen.PrimaryDisplay()
	wa := d.WorkArea
	h := u.height
	if h <= 0 {
		h = updateWinMinH
	}
	x := wa.X + wa.Width - updateWinW - updateWinMargin
	y := wa.Y + wa.Height - h - updateWinMargin
	u.win.SetPosition(x, y)
}

// updateDialogHeight 按快照里有几块内容估弹窗高度。
//
// 布局是外层 + 内容层各 16 上下内边距、块间距 gapBlock、块间还有一个吃剩余
// 空间的 Spacer（它上下各占一个间距）。行高按 mygo 默认 4/3 字号估，另加 2px
// 向上取整余量。
func updateDialogHeight(snap updateSnapshot) int {
	lineBody := float32(fsBody) * 4.0 / 3.0
	headerH := float32(fsLead) * 4.0 / 3.0
	if snap.Newer {
		headerH += 4 + float32(fsCaption)*4.0/3.0
	}

	// 与 body() 里的子元素一一对应（Spacer 和底部按钮行另算）。
	items := []float32{headerH}
	if snap.Newer {
		if notes := notesPreview(snap.Notes, 6); notes != "" {
			lines := wrappedLineCount(notes, updateWinW-88, fsBody)
			// 更新日志包在一张浅色卡片里：上下 padding 20。
			items = append(items, float32(lines)*lineBody*1.12+20)
		}
	}
	if status := updateDialogStatus(snap); status != "" {
		items = append(items, lineBody)
	}
	if snap.Installing {
		items = append(items, updateDialogProgH)
	}
	if update.ProxyAddress() != "" {
		items = append(items, lineBody)
	}

	total := float32(updateDialogPadH) + updateDialogBtnH
	for _, h := range items {
		total += h
	}
	total += updateDialogGap * float32(len(items)+1) // +1：Spacer 作为子元素多占一个间隔
	h := int(math.Ceil(float64(total) + 2))
	if h < updateWinMinH {
		h = updateWinMinH
	}
	if h > updateWinMaxH {
		h = updateWinMaxH
	}
	return h
}

// wrappedLineCount 粗估一段正文在给定宽度里会折成几行，用来算弹窗高度。
// 中文字符按一个字号宽、西文按 0.58 个字号宽；够用就好，不追求和排版一字不差。
func wrappedLineCount(s string, width, fontSize float32) int {
	total := 0
	for _, line := range strings.Split(s, "\n") {
		if line == "" {
			total++
			continue
		}
		n := 1
		var used float32
		for _, r := range line {
			w := fontSize * 0.58
			if r >= 0x2E80 {
				w = fontSize
			}
			if used+w > width && used > 0 {
				n++
				used = 0
			}
			used += w
		}
		total += n
	}
	if total == 0 {
		total = 1
	}
	return total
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

	if c.Shortcut(0, ui.KeyEscape) {
		u.hide()
	}

	if u.glass == nil {
		// body() 自带 Padding(16, 20)，这里不再重复套一层。
		ui.Column(c).Fill().Children(func() { u.body(c, t) })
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

// splitProgressStatus 把 "正在下载 v0.5.8… 42%（3.0/7.0 MB）" 拆成主状态和右对齐括号明细。
func splitProgressStatus(s string) (main, detail string) {
	i := strings.Index(s, "（")
	if i < 0 || !strings.HasSuffix(s, "）") {
		return s, ""
	}
	return strings.TrimSpace(s[:i]), strings.TrimSuffix(s[i+len("（"):], "）")
}

// body 是弹窗内容：版本标题 → 更新日志 → 状态/进度 → 底部更新按钮。
func (u *updateWindow) body(c *ui.Context, t *ui.Theme) {
	snap := u.app.upd.snapshot()
	ui.Column(c).Fill().Padding(16, 20).Gap(gapBlock).Children(func() {
		ui.Column(c).Gap(4).Children(func() {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Text(c, updateDialogTitle(snap)).FontSize(fsLead).Bold().SingleLine()
				if !snap.Newer && !snap.Busy && !snap.Installing && snap.Err == "" && !snap.At.IsZero() {
					ui.Text(c, "已是最新").FontSize(fsCaption).TextColor(t.TextMuted).
						Padding(2, 7).Radius(99).Background(t.Surface)
				}
			})
			if snap.Newer {
				ui.Text(c, "当前版本 "+version.Display()).FontSize(fsCaption).
					TextColor(t.TextMuted).SingleLine()
			}
		})

		ui.Scroll(c).Grow(1).Children(func() {
			ui.Column(c).Gap(gapBlock).Children(func() {
				if snap.Newer {
					if notes := notesPreview(snap.Notes, 6); notes != "" {
						truncated := strings.HasSuffix(notes, "\n…")
						if truncated {
							notes = strings.TrimSuffix(notes, "\n…")
						}
						ui.Column(c).Padding(10, 12).Gap(6).Radius(8).
							Background(settingsCard(t)).
							BorderWidth(1).BorderColor(t.Border.Alpha(0.45)).Children(func() {
							ui.Text(c, notes).FontSize(fsBody).TextColor(t.TextMuted).LineHeight(1.4)
							if truncated && snap.PageURL != "" {
								if link := ui.Link(c, "查看完整日志", ""); link.Clicked() {
									openExternal(snap.PageURL)
								}
							}
						})
					}
				}

				if status := updateDialogStatus(snap); status != "" {
					if snap.Installing {
						mainText, detailText := splitProgressStatus(status)
						ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
							ui.Text(c, mainText).FontSize(fsBody).SingleLine().Grow(1).
								TextColor(updateStatusColor(t, snap))
							if detailText != "" {
								ui.Text(c, detailText).FontSize(fsCaption).SingleLine().
									TextColor(t.TextMuted).Shrink(0)
							}
						})
					} else {
						ui.Text(c, status).FontSize(fsBody).SingleLine().
							TextColor(updateStatusColor(t, snap))
					}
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
					if ui.Checkbox(c, &on, "使用代理 "+addr).SingleLine().Changed() {
						u.setUseProxy(on)
					}
				}
			})
		})

		ui.Row(c).Gap(10).AlignItems(ui.Center).Children(func() {
			switch {
			case snap.Installing:
				// 稳住右侧「关闭」位置，下载/替换途中按钮不左右跳变。
				ui.Spacer(c)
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
				// 已是最新时降为次要按钮，不和「立即更新」抢视觉权重。
				if ui.Button(c, label).Grow(1).Disabled(snap.Busy).Clicked() {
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
	if !snap.Newer && !snap.Installing && !snap.Busy && snap.Err == "" && !snap.At.IsZero() {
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
