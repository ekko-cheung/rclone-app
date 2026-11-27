package main

import (
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

func (a *app) view(c *ui.Context) {
	t := c.Theme()
	ui.Column(c).Fill().Padding(22).Gap(16).Children(func() {
		if a.textMerge != nil {
			a.textMergeView(c)
		} else {
			a.syncView(c)
		}
		if a.message != "" {
			color := t.TextMuted
			if a.failure {
				color = t.Danger
			}
			ui.Row(c).Key("status").AlignItems(ui.Center).Padding(12, 9).Gap(9).
				Background(t.Surface).Radius(8).Children(func() {
				if a.busy {
					ui.Spinner(c).Width(16).Height(16)
				}
				ui.Text(c, a.message).Wrap().Grow(1).MinWidth(0).TextColor(color)
			})
		}
	})
}

func (a *app) syncView(c *ui.Context) {
	ui.Row(c).AlignItems(ui.Center).Gap(14).Children(func() {
		ui.Text(c, "R2 配置同步").FontSize(24).Bold().Grow(1)
		c.Key("tabs")
		ui.Tabs(c, &a.tab, "快捷列表", "新建同步", "连接设置").Disabled(a.busy)
	})
	ui.Divider(c)
	ui.Column(c).Key(a.tab).Grow(1).MinHeight(0).Children(func() {
		switch a.tab {
		case savedTab:
			a.savedView(c)
		case browseTab:
			a.browseView(c)
		case settingsTab:
			a.settingsView(c)
		}
	})
}

func (a *app) textMergeView(c *ui.Context) {
	edit := a.textMerge
	sourceLabel, targetLabel, targetPath := "远端源文件", "本地目标的合并结果", edit.mapping.Local
	if edit.direction == upload {
		sourceLabel, targetLabel, targetPath = "本地源文件", "远端目标的合并结果", edit.mapping.remoteLabel()
	}
	ui.Column(c).Key("text-merge").Grow(1).MinHeight(0).Gap(12).Children(func() {
		ui.Text(c, "合并文本 · "+string(edit.direction)).FontSize(22).Bold()
		ui.Text(c, targetPath).Ellipsis("…").Tooltip(targetPath).TextColor(c.Theme().TextMuted)
		ui.Row(c).Grow(1).MinHeight(0).AlignItems(ui.Stretch).Gap(12).Children(func() {
			ui.Column(c).Key("source").Grow(1).Basis(0).MinWidth(0).Gap(6).Children(func() {
				ui.Text(c, sourceLabel).Bold()
				ui.TextArea(c, &edit.source).Label(sourceLabel).ReadOnly(true).Grow(1).MinHeight(0)
			})
			ui.Column(c).Key("result").Grow(1).Basis(0).MinWidth(0).Gap(6).Children(func() {
				ui.Text(c, targetLabel).Bold()
				ui.TextArea(c, &edit.result).Label("编辑" + targetLabel).ReadOnly(a.busy).
					MaxLength(maxTextMergeBytes).Grow(1).MinHeight(0)
			})
		})
		ui.Row(c).Gap(8).Children(func() {
			ui.Button(c, "追加源文本").Disabled(a.busy || edit.source == "").OnClick(func() {
				if err := edit.appendSource(); err != nil {
					a.status("无法追加源文本", err)
				} else {
					a.status("", nil)
				}
			})
			ui.Box(c).Grow(1)
			ui.Button(c, "取消").Disabled(a.busy).OnClick(func() {
				a.textMerge = nil
				a.status("", nil)
			})
			ui.PrimaryButton(c, "确认写入目标").Disabled(a.busy).OnClick(a.applyTextMerge)
		})
	})
}

func (a *app) savedView(c *ui.Context) {
	if len(a.state.Mappings) == 0 {
		ui.Column(c).Gap(12).AlignItems(ui.Start).Padding(0, 16).Children(func() {
			ui.Text(c, "还没有快捷关系").FontSize(18).Bold()
			ui.Text(c, "完成一次上传或下载后，可以把对应的路径保存到这里。").Wrap().TextColor(c.Theme().TextMuted)
			ui.PrimaryButton(c, "新建同步").OnClick(func() { a.tab = browseTab })
		})
		return
	}
	ui.List(c, &a.savedRows, len(a.state.Mappings)).Grow(1).MinHeight(0).
		ItemKey(func(i int) any {
			m := a.state.Mappings[i]
			m.Mode = overwrite
			return m
		}).
		Rows(func(row ui.ListRow) {
			c := row.Context
			m := a.state.Mappings[row.Index]
			unavailable := m.Account != a.r2.Account
			ui.Column(c).Padding(0, 4).Children(func() {
				ui.Row(c).Height(76).Padding(12, 6).Radius(8).Background(c.Theme().Surface).
					AlignItems(ui.Center).Gap(12).Children(func() {
					ui.Column(c).Grow(1).MinWidth(0).Gap(3).Children(func() {
						ui.Text(c, m.remoteLabel()).Bold().Ellipsis("…").Tooltip(m.remoteLabel())
						ui.Text(c, m.Local).TextColor(c.Theme().TextMuted).Ellipsis("…").Tooltip(m.Local)
						if unavailable {
							ui.Text(c, "请切换到这条记录对应的 R2 账户").TextColor(c.Theme().TextMuted).FontSize(12)
						}
					})
					if !m.Folder {
						ui.MenuButton(c, m.Mode.label(), func(menu *ui.Menu) {
							for i, label := range mergeModeLabels {
								mode := mergeMode(i)
								if menu.Item(label).Radio(mode == m.Mode).Chosen() {
									a.setSavedMergeMode(m, mode)
								}
							}
						}).Tooltip("切换同步方式").Disabled(a.busy || a.stateErr != nil)
					}
					ui.Button(c, "下载").Disabled(a.busy || unavailable).OnClick(func() { a.transfer(m, download, false) })
					ui.Button(c, "上传").Disabled(a.busy || unavailable).OnClick(func() { a.transfer(m, upload, false) })
					ui.Button(c, "移除").Disabled(a.busy || a.stateErr != nil).OnClick(func() { a.changeSaved(m, true) })
				})
			})
		})
}

func (a *app) browseView(c *ui.Context) {
	if a.r2.Account == "" {
		ui.Column(c).Gap(12).AlignItems(ui.Start).Children(func() {
			ui.Text(c, "请先配置 Cloudflare R2 连接")
			ui.PrimaryButton(c, "打开连接设置").OnClick(func() { a.tab = settingsTab })
		})
		return
	}
	b := &a.browser
	ui.Column(c).Grow(1).MinHeight(0).Gap(10).Children(func() {
		ui.Row(c).AlignItems(ui.Center).Gap(8).Children(func() {
			c.Key("bucket")
			ui.TextInput(c, &b.bucketInput).Label("Bucket 名称").Placeholder("输入 Bucket 名称").
				Grow(1).MinWidth(0).Disabled(a.busy).OnSubmit(a.openBucket)
			ui.PrimaryButton(c, "打开 Bucket").Disabled(a.busy || strings.TrimSpace(b.bucketInput) == "").OnClick(a.openBucket)
			ui.Button(c, "列出 Bucket").Disabled(a.busy).OnClick(func() { a.browse("", "") })
		})
		if b.loaded {
			a.remoteList(c)
		} else {
			ui.Text(c, "打开 Bucket 后，选择要同步的文件或文件夹。").TextColor(c.Theme().TextMuted)
		}
		if a.selection.Bucket != "" {
			a.transferForm(c)
		}
	})
}

func (a *app) openBucket() {
	if bucket := strings.TrimSpace(a.browser.bucketInput); bucket != "" {
		a.browse(bucket, "")
	}
}

func (a *app) remoteList(c *ui.Context) {
	b := &a.browser
	if b.bucketList {
		ui.Text(c, "可访问的 Bucket").Bold()
	} else {
		ui.Row(c).AlignItems(ui.Center).Gap(8).Children(func() {
			label := (mapping{Bucket: b.bucket, Key: b.prefix, Folder: true}).remoteLabel()
			ui.Text(c, label).Bold().Ellipsis("…").Tooltip(label).Grow(1).MinWidth(0)
			ui.Button(c, "上一级").Disabled(a.busy || b.prefix == "").OnClick(func() {
				parent := path.Dir(b.prefix)
				if parent == "." {
					parent = ""
				}
				a.browse(b.bucket, parent)
			})
			ui.Button(c, "选当前文件夹").Disabled(a.busy).OnClick(func() { a.selectRemote(b.prefix, true) })
			ui.Button(c, "新建文件夹").Disabled(a.busy || b.makingDir).OnClick(func() { b.makingDir = true })
			ui.Button(c, "上传单个文件…").Disabled(a.busy).OnClick(a.chooseSingleUpload)
		})
		if b.makingDir {
			ui.Row(c).Key("new-folder").AlignItems(ui.Center).Gap(8).Children(func() {
				ui.TextInput(c, &b.newDir).Label("新文件夹名称").Placeholder("新文件夹名称").
					Grow(1).MinWidth(0).Disabled(a.busy).AutoFocus().OnSubmit(a.createFolder)
				ui.PrimaryButton(c, "创建").Disabled(a.busy || strings.TrimSpace(b.newDir) == "").OnClick(a.createFolder)
				ui.Button(c, "取消").Disabled(a.busy).OnClick(func() { b.makingDir, b.newDir = false, "" })
			})
		}
	}
	t := c.Theme()
	if len(b.entries) == 0 {
		ui.Column(c).Grow(1).MinHeight(54).Padding(12).Border(1, t.Border).Radius(8).Children(func() {
			ui.Text(c, "此处没有文件或文件夹").TextColor(t.TextMuted)
		})
		return
	}
	c.Key("remote-list")
	ui.List(c, &b.listState, len(b.entries)).Grow(1).MinHeight(64).Border(1, t.Border).Radius(8).
		ItemKey(func(i int) any { return b.entries[i] }).
		Rows(func(row ui.ListRow) {
			c := row.Context
			entry := b.entries[row.Index]
			name, action := entry.Name, "选择"
			if b.bucketList || entry.IsDir {
				name, action = name+"/", "打开"
			}
			ui.Row(c).Height(42).AlignItems(ui.Center).Gap(8).Padding(10, 2).Children(func() {
				ui.Text(c, name).Ellipsis("…").Tooltip(name).MinWidth(0).Grow(1)
				ui.Button(c, action).Disabled(a.busy || !validKey(entry.Name) || strings.Contains(entry.Name, "/")).OnClick(func() {
					if b.bucketList {
						a.browse(entry.Name, "")
						return
					}
					key := b.childKey(entry.Name)
					if entry.IsDir {
						a.browse(b.bucket, key)
					} else {
						a.selectRemote(key, false)
					}
				})
			})
		})
}

func (a *app) transferForm(c *ui.Context) {
	m := a.selection
	label := "文件"
	if m.Folder {
		label = "文件夹"
	}
	t := c.Theme()
	ui.Column(c).Key("transfer-form").Gap(8).Padding(12).Border(1, t.Border).Radius(8).Children(func() {
		ui.Text(c, "远端"+label+" · "+m.remoteLabel()).Bold().Ellipsis("…").Tooltip(m.remoteLabel())
		ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
			c.Key("local")
			ui.TextInput(c, &a.selection.Local).Label("本地" + label + "路径").Placeholder("本地" + label + "绝对路径").
				Grow(1).MinWidth(0).Disabled(a.busy)
			ui.Button(c, "选择"+label+"…").Disabled(a.busy).OnClick(a.chooseLocal)
			if !m.Folder {
				ui.Button(c, "指定新文件…").Disabled(a.busy).OnClick(a.chooseNewFile)
			}
		})
		ui.Row(c).AlignItems(ui.Center).Gap(8).Children(func() {
			disabled := a.busy || a.selection.Local == ""
			canDownload := m.Folder || slices.Contains(a.browser.entries, remoteEntry{Name: path.Base(m.Key)})
			if canDownload {
				ui.PrimaryButton(c, "下载").Disabled(disabled).OnClick(func() { a.transfer(a.selection, download, true) })
				ui.Button(c, "上传").Disabled(disabled).OnClick(func() { a.transfer(a.selection, upload, true) })
			} else {
				ui.PrimaryButton(c, "上传").Disabled(disabled).OnClick(func() { a.transfer(a.selection, upload, true) })
			}
			ui.Button(c, "保存到列表").Disabled(a.busy || a.stateErr != nil || !a.canSave()).
				OnClick(func() { a.changeSaved(a.selection, false) })
			if m.Folder {
				ui.Text(c, "源端覆盖同名文件").TextColor(t.TextMuted).FontSize(12)
			} else {
				c.Key("merge-content")
				ui.Segmented(c, (*int)(&a.selection.Mode), mergeModeLabels...).Disabled(a.busy).
					Label("同步方式")
			}
		})
	})
}

func (a *app) chooseSingleUpload() {
	chosen, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
		Parent: a.window, Title: "选择要上传的文件", ShowHiddenFiles: true,
	})
	if err != nil {
		a.status("无法打开文件选择器", err)
	} else if len(chosen) > 0 {
		a.selectLocalUpload(chosen[0])
	}
}

func (a *app) chooseLocal() {
	m := &a.selection
	chosen, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
		Parent: a.window, Title: "选择本地路径", DefaultPath: m.Local,
		Directory: m.Folder, ShowHiddenFiles: true, CreateDirectories: m.Folder,
	})
	if err != nil {
		a.status("无法打开路径选择器", err)
	} else if len(chosen) > 0 {
		m.Local = chosen[0]
	}
}

func (a *app) chooseNewFile() {
	m := &a.selection
	initial := m.Local
	if initial == "" {
		initial = path.Base(m.Key)
	}
	chosen, err := mygo.Dialog.Save(mygo.SaveDialogOptions{
		Parent: a.window, Title: "指定本地文件路径", DefaultPath: initial,
		ShowHiddenFiles: true, CreateDirectories: true,
	})
	if err != nil {
		a.status("无法打开路径选择器", err)
	} else if chosen != "" {
		m.Local = chosen
	}
}

func (a *app) settingsView(c *ui.Context) {
	t := c.Theme()
	ui.Scroll(c).Grow(1).MinHeight(0).Children(func() {
		ui.Column(c).Gap(14).Padding(0, 0, 8, 0).Children(func() {
			ui.Column(c).Gap(9).Padding(14).Border(1, t.Border).Radius(8).Children(func() {
				ui.Text(c, "Cloudflare R2").FontSize(17).Bold()
				a.settingsField(c, "Account ID", &a.draft.Account, false, "32 位 Account ID")
				a.settingsField(c, "Access Key ID", &a.draft.KeyID, false, "")
				placeholder := ""
				if a.r2.Secret != "" {
					placeholder = "已保存，留空保留当前密钥"
				}
				a.settingsField(c, "Secret Access Key", &a.draft.Secret, true, placeholder)
				a.settingsField(c, "测试用 Bucket", &a.browser.bucketInput, false, "输入要测试的 Bucket 名称")
				ui.Row(c).Gap(8).Children(func() {
					ui.PrimaryButton(c, "保存 R2 设置").Disabled(a.busy).OnClick(a.applyConnection)
					ui.Button(c, "测试连接").Disabled(a.busy).OnClick(a.testConnection)
				})
			})
			ui.Column(c).Gap(9).Padding(14).Border(1, t.Border).Radius(8).Children(func() {
				ui.Text(c, "rclone").FontSize(17).Bold()
				ui.Row(c).AlignItems(ui.Center).Gap(8).Children(func() {
					c.Key("rclone-executable")
					ui.TextInput(c, &a.executable).Label("rclone 可执行文件").Placeholder("留空时从 PATH 查找 rclone").
						Grow(1).MinWidth(0).Disabled(a.busy)
					ui.Button(c, "选择 "+rcloneExecutableName+"…").Disabled(a.busy).OnClick(a.chooseExecutable)
				})
				ui.Row(c).Gap(8).Children(func() {
					ui.Button(c, "保存 rclone 设置").Disabled(a.busy || a.stateErr != nil).OnClick(a.saveExecutable)
				})
			})
		})
	})
}

func (a *app) settingsField(c *ui.Context, label string, value *string, password bool, placeholder string) {
	ui.Row(c).Key(label).AlignItems(ui.Center).Gap(8).Children(func() {
		ui.Text(c, label).Width(132)
		input := ui.TextInput(c, value).Label(label).Placeholder(placeholder).Grow(1).MinWidth(0).Disabled(a.busy)
		if password {
			input.Password()
		}
	})
}

func (a *app) chooseExecutable() {
	opts := mygo.OpenDialogOptions{
		Parent: a.window, Title: "选择 " + rcloneExecutableName, DefaultPath: a.executable,
	}
	if runtime.GOOS == "windows" {
		opts.Filters = []mygo.FileFilter{{Name: "Windows 可执行文件", Extensions: []string{"exe"}}}
	}
	chosen, err := mygo.Dialog.Open(opts)
	if err != nil {
		a.status("无法打开 rclone 选择器", err)
	} else if len(chosen) > 0 {
		a.executable = filepath.Clean(chosen[0])
	}
}
