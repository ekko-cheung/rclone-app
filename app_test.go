package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestLegacyJSONMergeMode(t *testing.T) {
	var m mapping
	if err := json.Unmarshal([]byte(`{"bucket":"configs","key":"settings.json","merge":true}`), &m); err != nil {
		t.Fatal(err)
	}
	if m.Mode != mergeJSONMode || m.Bucket != "configs" || m.Key != "settings.json" {
		t.Fatalf("legacy mapping = %+v", m)
	}
}

func TestStateRoundTripAndSaveEligibility(t *testing.T) {
	file := filepath.Join(t.TempDir(), "settings.json")
	m := mapping{Account: strings.Repeat("a", 32), Bucket: "configs", Key: "编辑器/config", Local: filepath.Join(t.TempDir(), "renamed")}
	a := app{selection: m}
	if a.canSave() {
		t.Fatal("new selection must require a successful transfer")
	}
	a.lastOK = &m
	if !a.canSave() {
		t.Fatal("successful transfer should make the mapping savable")
	}
	a.selection.Local += ".changed"
	if a.canSave() {
		t.Fatal("changing the path must require another successful transfer")
	}
	a.selection = m
	a.selection.Mode = mergeJSONMode
	if a.canSave() {
		t.Fatal("changing the transfer mode must require another successful transfer")
	}
	merged := a.selection
	a.lastOK = &merged
	if !a.canSave() {
		t.Fatal("successful merge should make the mapping savable")
	}
	a.state.Mappings = []mapping{m}
	if a.canSave() {
		t.Fatal("a duplicate mapping should not be savable")
	}
	if err := saveState(file, a.state); err != nil {
		t.Fatal(err)
	}
	want := a.state
	want.Mappings = []mapping{a.selection}
	want.Executable = filepath.Join(t.TempDir(), "rclone.exe")
	if err := saveState(file, want); err != nil {
		t.Fatal(err)
	}
	got, err := loadState(file)
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("loaded %+v, want %+v (error %v)", got, want, err)
	}
}

func TestRejectLocalPathTypeMismatch(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "config")
	if err := os.WriteFile(file, []byte("value"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, local    string
		folder, source bool
		wantErr        bool
	}{
		{"missing download destination", filepath.Join(dir, "new", "config"), false, false, false},
		{"missing upload source", filepath.Join(dir, "missing"), false, true, true},
		{"directory as single file", dir, false, false, true},
		{"file as directory", file, true, false, true},
		{"regular upload file", file, false, true, false},
		{"file as parent", filepath.Join(file, "new"), false, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := checkLocalPath(tc.local, tc.folder, tc.source)
			if (err != nil) != tc.wantErr {
				t.Fatalf("checkLocalPath: %v", err)
			}
		})
	}
}

func TestMacOSLocalPaths(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("requires macOS system directory aliases")
	}
	for _, dir := range []string{"/tmp", "/var", "/etc"} {
		if err := checkLocalPath(dir, true, true); err != nil {
			t.Errorf("%s: %v", dir, err)
		}
	}
	dir := t.TempDir()
	link := filepath.Join(dir, "alias")
	if err := os.Symlink(dir, link); err != nil {
		t.Fatal(err)
	}
	if err := checkLocalPath(filepath.Join(link, "new.ini"), false, false); err == nil {
		t.Fatal("accepted a download path through a user-created symlink")
	}
	first := mapping{Local: filepath.Join(dir, "config.ini")}
	second := mapping{Local: filepath.Join(dir, "Config.ini")}
	if first.same(second) {
		t.Fatal("case-distinct paths can refer to different files on macOS")
	}
}

func TestMacOSFindRclone(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("requires macOS executable lookup")
	}
	dir := t.TempDir()
	bin := filepath.Join(dir, "rclone")
	if err := os.Symlink("/usr/bin/true", bin); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	for _, configured := range []string{"", bin} {
		got, err := findRclone(configured)
		if err != nil || got != bin {
			t.Errorf("findRclone(%q) = %q, %v; want %q", configured, got, err, bin)
		}
	}
	if _, err := findRclone(filepath.Join(dir, "missing")); err == nil {
		t.Fatal("an invalid configured executable fell back to PATH")
	}
}

func TestRcloneEnvironment(t *testing.T) {
	r := rcloneClient{connection: connection{Account: strings.Repeat("a", 32), KeyID: "test-key", Secret: "test-secret"}}
	got := strings.Join(r.environment([]string{"SystemRoot=preserved", "RcLoNe_DRY_RUN=true"}), "\n")
	for _, part := range []string{"SystemRoot=preserved", "RCLONE_CONFIG_R2SYNC_TYPE=s3", ".r2.cloudflarestorage.com", "RCLONE_CONFIG_R2SYNC_NO_CHECK_BUCKET=true"} {
		if !strings.Contains(got, part) {
			t.Errorf("missing %s", part)
		}
	}
	if strings.Contains(got, "DRY_RUN") {
		t.Error("inherited rclone transfer flags were passed through")
	}
	detail := r.redact("rclone error for test-key with test-secret")
	if strings.Contains(detail, "test-key") || strings.Contains(detail, "test-secret") {
		t.Fatal("error retained credentials")
	}
	if _, err := (rcloneClient{executable: filepath.Join(t.TempDir(), "missing.exe")}).run(t.Context(), "version"); err == nil {
		t.Fatal("missing rclone succeeded")
	}
}

func TestBrowserSelectionAndTabs(t *testing.T) {
	a := app{tab: browseTab, r2: connection{Account: strings.Repeat("a", 32)}}
	a.browser = browser{
		bucketInput: "configs",
		bucket:      "configs",
		prefix:      "editor",
		entries:     []remoteEntry{{Name: "配置.ini"}},
		loaded:      true,
	}
	tester := ui.NewTester(a.view, 800, 620)
	if err := tester.Click("选择"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if a.selection.Key != "editor/配置.ini" || a.selection.Folder {
		t.Fatalf("wrong file selection: %+v", a.selection)
	}
	if _, visible := tester.Find("指定新文件…"); !visible {
		t.Fatal("single-file path picker not visible")
	}
	if err := tester.Click("合并 JSON"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if a.selection.Mode != mergeJSONMode {
		t.Fatal("single-file merge mode was not selected")
	}
	if err := tester.Click("选当前文件夹"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if !a.selection.Folder || a.selection.Key != "editor" {
		t.Fatalf("wrong folder selection: %+v", a.selection)
	}
	if _, visible := tester.Find("合并 JSON"); visible || a.selection.Mode != overwrite {
		t.Fatal("folder selection retained single-file merge mode")
	}
	if err := tester.Click("连接设置"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if _, visible := tester.Find("保存 R2 设置"); !visible {
		t.Fatal("connection settings not visible")
	}
	if err := tester.Click("新建同步"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if _, visible := tester.Find("保存到列表"); !visible {
		t.Fatal("transfer form not restored")
	}
}

func TestBranchActionsInBucket(t *testing.T) {
	a := app{tab: browseTab, r2: connection{Account: strings.Repeat("a", 32)}}
	a.browser = browser{bucketInput: "configs", bucket: "configs", prefix: "editor/themes", loaded: true}
	tester := ui.NewTester(a.view, 680, 510)
	if _, visible := tester.Find("上传单个文件…"); !visible {
		t.Fatal("single-file upload button missing from empty folder")
	}
	if err := tester.Click("新建文件夹"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if _, visible := tester.Find("新文件夹名称"); !visible {
		t.Fatal("folder name input not visible")
	}
	a.browser.newDir = "../sibling"
	a.createFolder()
	if !a.failure || !a.browser.makingDir {
		t.Fatal("invalid name should leave the form open with an error")
	}
	if err := tester.Click("取消"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	local := filepath.Join(t.TempDir(), "单个 文件.ini")
	a.selectLocalUpload(local)
	tester.Frame()
	if a.selection.Local != local || a.selection.Key != "editor/themes/单个 文件.ini" || a.selection.Folder {
		t.Fatalf("wrong upload selection: %+v", a.selection)
	}
	if _, visible := tester.Find("上传"); !visible {
		t.Fatal("upload confirmation not visible")
	}
	if _, visible := tester.Find("下载"); visible {
		t.Fatal("download should be available after the remote object exists")
	}
}

func TestTextMergeEditor(t *testing.T) {
	a := app{textMerge: &textMergeDraft{
		mapping: mapping{Local: "/config.ini"}, direction: download,
		source: "source=true", result: "target=true",
	}}
	tester := ui.NewTester(a.view, 680, 510)
	if err := tester.Click("追加源文本"); err != nil {
		t.Fatal(err)
	}
	if got := a.textMerge.result; got != "target=true\nsource=true" {
		t.Fatalf("appended result = %q", got)
	}
	if err := tester.Click("编辑本地目标的合并结果"); err != nil {
		t.Fatal(err)
	}
	tester.Type("# comment")
	if !strings.Contains(a.textMerge.result, "# comment") {
		t.Fatal("merge result did not retain typed input")
	}
	if err := tester.Click("取消"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if a.textMerge != nil || a.busy {
		t.Fatal("cancel should discard the draft and return to normal browsing")
	}
}
