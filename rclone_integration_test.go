package main

import (
	"context"
	"errors"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

const testRcloneEnv = "R2SYNC_TEST_RCLONE"
const testEndpointEnv = "R2SYNC_TEST_ENDPOINT"

func TestMain(m *testing.M) {
	// Run the real rclone with only the R2 endpoint redirected to the test server.
	// The application still builds the arguments and the rest of the environment.
	if endpoint := os.Getenv(testEndpointEnv); endpoint != "" && len(os.Args) > 1 && os.Args[1] == "--config" {
		cmd := exec.Command(os.Getenv(testRcloneEnv), os.Args[1:]...)
		cmd.Env = append(os.Environ(), "RCLONE_CONFIG_R2SYNC_ENDPOINT="+endpoint)
		cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
		if err := cmd.Run(); err != nil {
			var exit *exec.ExitError
			if errors.As(err, &exit) {
				os.Exit(exit.ExitCode())
			}
			os.Stderr.WriteString(err.Error())
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func TestRcloneWithLocalS3(t *testing.T) {
	bin := os.Getenv(testRcloneEnv)
	if bin == "" {
		t.Skip("set R2SYNC_TEST_RCLONE to an rclone executable with serve s3")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	root := t.TempDir()
	bucket := filepath.Join(root, "configs")
	if err := os.MkdirAll(filepath.Join(bucket, "editor", "nested"), 0700); err != nil {
		t.Fatal(err)
	}
	writeConfig(t, filepath.Join(bucket, "editor", "nested", "config.ini"), "remote")
	writeConfig(t, filepath.Join(bucket, "editor", "remote-only"), "keep")
	const mergeName = "合并 + 配置.json"
	mergeRemote := filepath.Join(bucket, "editor", mergeName)
	writeConfig(t, mergeRemote, `{"editor":{"remote":2}}`)
	textRemote := filepath.Join(bucket, "editor", "prefs.ini")
	writeConfig(t, textRemote, "dark=true\r\n")

	endpoint := startS3(t, bin, root)
	t.Setenv(testEndpointEnv, endpoint)
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cfg := connection{Account: strings.Repeat("a", 32), KeyID: "testkey", Secret: "testsecret"}
	client := rcloneClient{executable: self, connection: cfg, endpoint: endpoint}
	buckets, err := client.list(ctx, "", "")
	if err != nil || !slices.Contains(buckets, remoteEntry{Name: "configs", IsDir: true}) {
		t.Fatalf("list buckets: %v, %v", buckets, err)
	}
	entries, err := client.list(ctx, "configs", "editor")
	if err != nil || !slices.Contains(entries, remoteEntry{Name: "nested", IsDir: true}) {
		t.Fatalf("list folder: %v, %v", entries, err)
	}
	denied := client
	denied.connection.Secret = "wrong-secret"
	if _, err := denied.list(ctx, "configs", "editor"); err == nil {
		t.Fatal("invalid S3 credentials succeeded")
	}

	local := t.TempDir()
	file := mapping{Account: cfg.Account, Bucket: "configs", Key: "editor/nested/config.ini", Local: filepath.Join(local, "改名 config.ini")}
	if err := client.transfer(ctx, file, upload); err == nil {
		t.Fatal("upload with no local file succeeded")
	}
	if err := client.transfer(ctx, file, download); err != nil {
		t.Fatal(err)
	}
	assertConfig(t, file.Local, "remote")
	timestamp, err := os.Stat(file.Local)
	if err != nil {
		t.Fatal(err)
	}
	writeConfig(t, file.Local, "local!")
	if err := os.Chtimes(file.Local, timestamp.ModTime(), timestamp.ModTime()); err != nil {
		t.Fatal(err)
	}
	if err := client.transfer(ctx, file, upload); err != nil {
		t.Fatal(err)
	}
	assertConfig(t, filepath.Join(bucket, "editor", "nested", "config.ini"), "local!")

	folder := mapping{Account: cfg.Account, Bucket: "configs", Key: "editor", Folder: true, Local: filepath.Join(local, "flat")}
	if err := os.Mkdir(folder.Local, 0700); err != nil {
		t.Fatal(err)
	}
	writeConfig(t, filepath.Join(folder.Local, "local-only"), "keep")
	if err := client.transfer(ctx, folder, download); err != nil {
		t.Fatal(err)
	}
	assertConfig(t, filepath.Join(folder.Local, "nested", "config.ini"), "local!")
	assertConfig(t, filepath.Join(folder.Local, "local-only"), "keep")
	if err := os.Remove(filepath.Join(folder.Local, "remote-only")); err != nil {
		t.Fatal(err)
	}
	writeConfig(t, filepath.Join(folder.Local, "nested", "config.ini"), "update")
	if err := client.transfer(ctx, folder, upload); err != nil {
		t.Fatal(err)
	}
	assertConfig(t, filepath.Join(bucket, "editor", "nested", "config.ini"), "update")
	assertConfig(t, filepath.Join(bucket, "editor", "remote-only"), "keep")

	const name = "空目录 + 1"
	const key = "editor/" + name
	if err := client.createFolder(ctx, "configs", key); err != nil {
		t.Fatal(err)
	}
	entries, err = client.list(ctx, "configs", "editor")
	if err != nil || !slices.Contains(entries, remoteEntry{Name: name, IsDir: true}) {
		t.Fatalf("created folder missing after relisting: %v, %v", entries, err)
	}
	entries, err = client.list(ctx, "configs", key)
	if err != nil || len(entries) != 0 {
		t.Fatalf("list new empty folder: %v, %v", entries, err)
	}
	only := filepath.Join(local, "新增配置.ini")
	writeConfig(t, only, "one file")
	writeConfig(t, filepath.Join(local, "leave-local.ini"), "local only")
	a := app{r2: cfg, browser: browser{bucket: "configs", prefix: key}}
	a.selectLocalUpload(only)
	if err := client.transfer(ctx, a.selection, upload); err != nil {
		t.Fatal(err)
	}
	entries, err = client.list(ctx, "configs", key)
	if err != nil || !slices.Equal(entries, []remoteEntry{{Name: "新增配置.ini"}}) {
		t.Fatalf("single-file upload resulted in: %v, %v", entries, err)
	}
	assertConfig(t, filepath.Join(bucket, "editor", name, "新增配置.ini"), "one file")

	merge := mapping{
		Account: cfg.Account, Bucket: "configs", Key: "editor/" + mergeName,
		Local: filepath.Join(local, "merge.json"), Mode: mergeJSONMode,
	}
	writeConfig(t, merge.Local, `{"editor":{"local":1}}`)
	newKey := merge
	newKey.Key = "editor/merge-new.json"
	if err := client.transfer(ctx, newKey, upload); err != nil {
		t.Fatalf("merge upload to new key: %v", err)
	}
	assertConfig(t, filepath.Join(bucket, filepath.FromSlash(newKey.Key)), `{"editor":{"local":1}}`)
	if err := client.transfer(ctx, merge, upload); err != nil {
		t.Fatalf("merge upload: %v", err)
	}
	assertConfig(t, mergeRemote, "{\n  \"editor\": {\n    \"local\": 1,\n    \"remote\": 2\n  }\n}\n")
	assertConfig(t, merge.Local, `{"editor":{"local":1}}`)
	if err := client.transfer(ctx, merge, download); err != nil {
		t.Fatalf("merge download: %v", err)
	}
	assertConfig(t, merge.Local, "{\n  \"editor\": {\n    \"local\": 1,\n    \"remote\": 2\n  }\n}\n")
	writeConfig(t, merge.Local, `{"editor":{"local":3}}`)
	if err := client.transfer(ctx, merge, upload); err == nil {
		t.Fatal("conflicting merge upload succeeded")
	}
	if err := client.transfer(ctx, merge, download); err == nil {
		t.Fatal("conflicting merge download succeeded")
	}
	assertConfig(t, merge.Local, `{"editor":{"local":3}}`)
	assertConfig(t, mergeRemote, "{\n  \"editor\": {\n    \"local\": 1,\n    \"remote\": 2\n  }\n}\n")

	text := mapping{
		Account: cfg.Account, Bucket: "configs", Key: "editor/prefs.ini",
		Local: filepath.Join(local, "prefs.ini"), Mode: mergeTextMode,
	}
	writeConfig(t, text.Local, "font=mono\n")
	edit, err := client.prepareTextMerge(ctx, text, upload, true)
	if err != nil {
		t.Fatal(err)
	}
	if edit.source != "font=mono\n" || edit.result != "dark=true\n" {
		t.Fatalf("unexpected text preview: source %q, result %q", edit.source, edit.result)
	}
	assertConfig(t, textRemote, "dark=true\r\n")
	if err := edit.appendSource(); err != nil {
		t.Fatal(err)
	}
	if err := client.applyTextMerge(ctx, edit); err != nil {
		t.Fatal(err)
	}
	assertConfig(t, textRemote, "dark=true\r\nfont=mono\r\n")
	assertConfig(t, text.Local, "font=mono\n")

	edit, err = client.prepareTextMerge(ctx, text, download, false)
	if err != nil {
		t.Fatal(err)
	}
	edit.result += "dark=true\n"
	if err := client.applyTextMerge(ctx, edit); err != nil {
		t.Fatal(err)
	}
	assertConfig(t, text.Local, "font=mono\ndark=true\n")
	assertConfig(t, textRemote, "dark=true\r\nfont=mono\r\n")
}

func startS3(t *testing.T, bin, root string) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := listener.Addr().String()
	listener.Close()
	cmd := exec.Command(bin, "--config", nullConfig(), "serve", "s3", root,
		"--addr", address, "--auth-key", "testkey,testsecret", "--log-level", "ERROR")
	cmd.Env = (rcloneClient{}).environment(os.Environ())
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	hideConsole(cmd)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
	endpoint := "http://" + address
	client := http.Client{Timeout: 200 * time.Millisecond}
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); {
		response, err := client.Get(endpoint)
		if err == nil {
			response.Body.Close()
			return endpoint
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("rclone S3 server did not start")
	return ""
}

func writeConfig(t *testing.T, file, content string) {
	t.Helper()
	if err := os.WriteFile(file, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
}

func assertConfig(t *testing.T, file, want string) {
	t.Helper()
	got, err := os.ReadFile(file)
	if err != nil || string(got) != want {
		t.Fatalf("%s: got %q, want %q (error %v)", file, got, want, err)
	}
}
