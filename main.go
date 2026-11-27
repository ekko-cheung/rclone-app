package main

import (
	"context"
	"errors"
	"log"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

const (
	savedTab = iota
	browseTab
	settingsTab
)

type browser struct {
	bucketInput string
	bucket      string
	prefix      string
	entries     []remoteEntry
	bucketList  bool
	loaded      bool
	listState   ui.ListState
	makingDir   bool
	newDir      string
}

func (b *browser) childKey(name string) string {
	if b.prefix == "" {
		return name
	}
	return b.prefix + "/" + name
}

func (b *browser) addEntry(entry remoteEntry) {
	if !slices.Contains(b.entries, entry) {
		b.entries = append(b.entries, entry)
		sortRemoteEntries(b.entries)
	}
}

type app struct {
	window *mygo.Window
	ctx    context.Context
	cancel context.CancelFunc

	tab     int
	busy    bool
	closing bool
	message string
	failure bool

	configPath string
	state      savedState
	stateErr   error
	savedRows  ui.ListState

	r2         connection
	draft      connection
	executable string
	browser    browser
	selection  mapping
	lastOK     *mapping
	textMerge  *textMergeDraft
}

func main() {
	mygo.App.SetName("R2 Config Sync")
	if !mygo.App.RequestSingleInstanceLock() {
		return
	}
	mygo.App.WhenReady(func() {
		ctx, cancel := context.WithCancel(context.Background())
		a := &app{ctx: ctx, cancel: cancel, tab: settingsTab}
		a.window = mygo.NewWindow(mygo.WindowOptions{
			Title: "R2 配置同步", Content: ui.View(a.view),
			Width: 880, Height: 690, MinWidth: 680, MinHeight: 510,
		})
		a.window.OnClose(func(e *mygo.CloseEvent) {
			if a.busy {
				e.PreventDefault()
				a.closing = true
				a.cancel()
				a.status("正在结束当前操作", nil)
				a.window.Invalidate()
			}
		})
		a.window.OnClosed(func() {
			a.cancel()
			mygo.App.Quit()
		})
		mygo.App.OnSecondInstance(func([]string, string) {
			a.window.Show()
			a.window.Focus()
		})
		a.load()
	})
	if err := mygo.App.Run(); err != nil {
		log.Fatal(err)
	}
}

func (a *app) status(message string, err error) {
	a.failure = err != nil
	a.message = message
	if err != nil {
		a.message += " · " + err.Error()
	}
}

func startJob[T any](a *app, busy string, work func(context.Context) (T, error), done func(T, error)) {
	if a.busy {
		return
	}
	a.busy = true
	a.status(busy, nil)
	ctx, win := a.ctx, a.window
	go func() {
		result, err := work(ctx)
		win.Update(func() {
			a.busy = false
			if a.closing {
				win.Close()
				return
			}
			done(result, err)
		})
	}()
}

func startAction(a *app, busy string, work func(context.Context) error, done func(error)) {
	startJob(a, busy, func(ctx context.Context) (struct{}, error) {
		return struct{}{}, work(ctx)
	}, func(_ struct{}, err error) {
		done(err)
	})
}

func (a *app) load() {
	type startup struct {
		path     string
		state    savedState
		stateErr error
		r2       connection
	}
	startJob(a, "正在读取应用设置", func(context.Context) (s startup, err error) {
		var dir string
		dir, s.stateErr = mygo.App.Path(mygo.PathUserData)
		if s.stateErr == nil {
			s.path = filepath.Join(dir, "settings.json")
			s.state, s.stateErr = loadState(s.path)
		}
		s.r2, err = loadConnection()
		return s, err
	}, func(s startup, err error) {
		a.configPath, a.state, a.stateErr = s.path, s.state, s.stateErr
		a.executable = s.state.Executable
		if err == nil {
			a.r2, a.draft = s.r2, connection{Account: s.r2.Account, KeyID: s.r2.KeyID}
		}
		switch {
		case err != nil || s.stateErr != nil:
			a.status("读取设置失败", errors.Join(err, s.stateErr))
		case len(a.state.Mappings) > 0:
			a.tab = savedTab
			a.status("", nil)
		case a.r2.Account != "":
			a.tab = browseTab
			a.status("", nil)
		default:
			a.status("请先配置 Cloudflare R2 连接", nil)
		}
	})
}

func (a *app) client() rcloneClient {
	return rcloneClient{executable: a.state.Executable, connection: a.r2}
}

func (a *app) draftConnection() connection {
	cfg := a.draft
	cfg.Account = strings.ToLower(strings.TrimSpace(cfg.Account))
	cfg.KeyID = strings.TrimSpace(cfg.KeyID)
	cfg.Secret = strings.TrimSpace(cfg.Secret)
	if cfg.Secret == "" && cfg.Account == a.r2.Account && cfg.KeyID == a.r2.KeyID {
		cfg.Secret = a.r2.Secret
	}
	return cfg
}

func (a *app) applyConnection() {
	cfg := a.draftConnection()
	if err := cfg.validate(); err != nil {
		a.status("无法保存 R2 设置", err)
		return
	}
	startAction(a, "正在保存 R2 设置", func(context.Context) error {
		return saveConnection(cfg)
	}, func(err error) {
		if err == nil {
			a.r2 = cfg
			a.draft = connection{Account: cfg.Account, KeyID: cfg.KeyID}
			a.browser = browser{bucketInput: a.browser.bucketInput}
			a.selection, a.lastOK = mapping{}, nil
			a.tab = browseTab
			a.status("R2 设置已保存", nil)
			return
		}
		a.status("无法保存 R2 设置", err)
	})
}

func (a *app) testConnection() {
	cfg := a.draftConnection()
	bucket := strings.TrimSpace(a.browser.bucketInput)
	if bucket == "" {
		a.status("无法测试连接", errors.New("请输入要测试的 Bucket 名称"))
		return
	}
	client := rcloneClient{executable: a.executable, connection: cfg}
	startAction(a, "正在读取测试 Bucket", func(ctx context.Context) error {
		_, err := client.list(ctx, bucket, "")
		return err
	}, func(err error) {
		if err != nil {
			a.status("连接测试失败", err)
			return
		}
		a.status("连接成功，已读取 Bucket", nil)
	})
}

func (a *app) saveExecutable() {
	s := a.state
	s.Executable = strings.TrimSpace(a.executable)
	if s.Executable != "" {
		var err error
		s.Executable, err = localPath(s.Executable)
		if err == nil && runtime.GOOS == "windows" && !strings.EqualFold(filepath.Ext(s.Executable), ".exe") {
			err = errors.New("请选择扩展名为 .exe 的文件")
		}
		if err != nil {
			a.status("请选择 "+rcloneExecutableName, err)
			return
		}
	}
	if a.stateErr != nil {
		a.status("无法保存设置", a.stateErr)
		return
	}
	path := a.configPath
	startAction(a, "正在保存 rclone 设置", func(ctx context.Context) error {
		if s.Executable != "" {
			if err := (rcloneClient{executable: s.Executable}).version(ctx); err != nil {
				return err
			}
		}
		return saveState(path, s)
	}, func(err error) {
		if err != nil {
			a.status("无法保存 rclone 设置", err)
			return
		}
		a.state, a.executable = s, s.Executable
		a.status("rclone 设置已保存", nil)
	})
}

func (a *app) browse(bucket, prefix string) {
	client := a.client()
	startJob(a, "正在读取 R2 列表", func(ctx context.Context) ([]remoteEntry, error) {
		return client.list(ctx, bucket, prefix)
	}, func(entries []remoteEntry, err error) {
		if err != nil {
			message := "无法读取 R2 列表"
			if bucket == "" {
				message += "，也可以输入 Bucket 名称直接打开"
			}
			a.status(message, err)
			return
		}
		b := &a.browser
		if b.bucket != bucket || b.prefix != prefix {
			b.listState = ui.ListState{}
		}
		b.bucket, b.prefix, b.entries, b.loaded, b.bucketList = bucket, prefix, entries, true, bucket == ""
		b.makingDir, b.newDir = false, ""
		if bucket != "" {
			b.bucketInput = bucket
		}
		a.selection, a.lastOK = mapping{}, nil
		a.status("", nil)
	})
}

func (a *app) selectRemote(key string, folder bool) {
	a.selection = mapping{Account: a.r2.Account, Bucket: a.browser.bucket, Key: key, Folder: folder}
	a.lastOK = nil
}

func (a *app) createFolder() {
	b := &a.browser
	name := strings.TrimSpace(b.newDir)
	if !validEntryName(name) {
		a.status("无法创建文件夹", errors.New("请输入单个文件夹名称，不能使用路径分隔符、. 或 .."))
		return
	}
	entry := remoteEntry{Name: name, IsDir: true}
	if slices.Contains(b.entries, entry) {
		a.status("文件夹已存在 · "+name, nil)
		b.makingDir, b.newDir = false, ""
		return
	}
	client := a.client()
	bucket, key := b.bucket, b.childKey(name)
	startAction(a, "正在创建文件夹 · "+name, func(ctx context.Context) error {
		return client.createFolder(ctx, bucket, key)
	}, func(err error) {
		if err != nil {
			a.status("无法创建文件夹", err)
			return
		}
		b.addEntry(entry)
		b.makingDir, b.newDir = false, ""
		a.status("文件夹已创建 · "+name, nil)
	})
}

func (a *app) selectLocalUpload(local string) {
	name := filepath.Base(local)
	if !validEntryName(name) {
		a.status("无法选择上传文件", errors.New("本地文件名无法用作 R2 对象名称"))
		return
	}
	a.selectRemote(a.browser.childKey(name), false)
	a.selection.Local = local
}

func (a *app) transfer(m mapping, d direction, draft bool) {
	if a.busy {
		return
	}
	local, err := localPath(m.Local)
	if err != nil {
		a.status("无法"+string(d), err)
		return
	}
	m.Local = local
	if draft {
		a.selection.Local = local
		a.lastOK = nil
	}
	client := a.client()
	action := string(d)
	if m.Mode == mergeTextMode {
		startJob(a, "正在读取文本 · "+m.remoteLabel(), func(ctx context.Context) (textMergeDraft, error) {
			return client.prepareTextMerge(ctx, m, d, draft)
		}, func(edit textMergeDraft, err error) {
			if err != nil {
				a.status("无法准备文本合并", err)
				return
			}
			a.textMerge = &edit
			a.status("", nil)
		})
		return
	}
	if m.Mode == mergeJSONMode {
		action = "合并" + action
	}
	startAction(a, "正在"+action+" · "+m.remoteLabel(), func(ctx context.Context) error {
		return client.transfer(ctx, m, d)
	}, func(err error) {
		a.finishTransfer(m, d, draft, action, err)
	})
}

func (a *app) applyTextMerge() {
	if a.textMerge == nil || a.busy {
		return
	}
	edit := *a.textMerge
	client := a.client()
	action := "合并" + string(edit.direction)
	startAction(a, "正在"+action+" · "+edit.mapping.remoteLabel(), func(ctx context.Context) error {
		return client.applyTextMerge(ctx, edit)
	}, func(err error) {
		if err == nil {
			a.textMerge = nil
		}
		a.finishTransfer(edit.mapping, edit.direction, edit.fromNew, action, err)
	})
}

func (a *app) finishTransfer(m mapping, d direction, draft bool, action string, err error) {
	if err != nil {
		a.status(action+"失败", err)
		return
	}
	if draft {
		a.lastOK = &m
		if d == upload && !m.Folder {
			name := path.Base(m.Key)
			if m.Bucket == a.browser.bucket && m.Key == a.browser.childKey(name) {
				a.browser.addEntry(remoteEntry{Name: name})
			}
		}
	}
	a.status(action+"完成 · "+m.remoteLabel(), nil)
}

func (a *app) canSave() bool {
	return a.lastOK != nil && a.selection.Mode == a.lastOK.Mode && a.selection.same(*a.lastOK) &&
		!slices.ContainsFunc(a.state.Mappings, a.selection.same)
}

func (a *app) changeSaved(m mapping, remove bool) {
	s := a.state
	s.Mappings = slices.Clone(s.Mappings)
	message := "快捷关系已保存"
	if remove {
		s.Mappings = slices.DeleteFunc(s.Mappings, m.same)
		message = "快捷关系已移除"
	} else if a.canSave() {
		s.Mappings = append(s.Mappings, m)
	} else {
		return
	}
	a.saveMappings(s, message, !remove)
}

func (a *app) setSavedMergeMode(m mapping, mode mergeMode) {
	s := a.state
	i := slices.IndexFunc(s.Mappings, m.same)
	if i < 0 || m.Folder || s.Mappings[i].Mode == mode {
		return
	}
	s.Mappings = slices.Clone(s.Mappings)
	s.Mappings[i].Mode = mode
	a.saveMappings(s, "同步方式已更新", false)
}

func (a *app) saveMappings(s savedState, message string, showSaved bool) {
	if a.stateErr != nil {
		a.status("无法修改快捷列表", a.stateErr)
		return
	}
	path := a.configPath
	startAction(a, "正在更新快捷列表", func(context.Context) error {
		return saveState(path, s)
	}, func(err error) {
		if err != nil {
			a.status("无法修改快捷列表", err)
			return
		}
		a.state = s
		if showSaved {
			a.tab = savedTab
		}
		a.status(message, nil)
	})
}
