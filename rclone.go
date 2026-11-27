package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"
)

const remoteName = "r2sync:"

var (
	accountPattern = regexp.MustCompile(`^[a-f0-9]{32}$`)
	bucketPattern  = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,61}[a-z0-9]$`)
)

func (c connection) validate() error {
	if !accountPattern.MatchString(c.Account) {
		return errors.New("Account ID 应为 32 位十六进制字符")
	}
	if c.KeyID == "" || c.Secret == "" || strings.ContainsAny(c.KeyID+c.Secret, "\x00\r\n") {
		return errors.New("请输入有效的 Access Key ID 和 Secret Access Key")
	}
	return nil
}

func remotePath(bucket, key string, folder bool) string {
	if bucket == "" {
		return remoteName
	}
	if folder && key != "" {
		key += "/"
	}
	return remoteName + bucket + "/" + key
}

// An object key must survive rclone's path handling without normalization.
func validKey(key string) bool {
	if key == "" || strings.ContainsRune(key, 0) {
		return false
	}
	for segment := range strings.SplitSeq(key, "/") {
		if segment == "" || segment == "." || segment == ".." {
			return false
		}
	}
	return true
}

func validEntryName(name string) bool {
	return validKey(name) && !strings.ContainsAny(name, "/\\")
}

type remoteEntry struct {
	Name  string
	IsDir bool
}

type rcloneClient struct {
	executable string
	connection connection
	endpoint   string
}

func (r rcloneClient) endpointURL() string {
	if r.endpoint != "" {
		return r.endpoint
	}
	return "https://" + r.connection.Account + ".r2.cloudflarestorage.com"
}

func (r rcloneClient) version(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	out, err := r.run(ctx, "version")
	if err != nil {
		return err
	}
	if !bytes.HasPrefix(out, []byte("rclone v")) {
		return errors.New("所选程序未返回 rclone 版本信息")
	}
	return nil
}

func (r rcloneClient) list(ctx context.Context, bucket, prefix string) ([]remoteEntry, error) {
	if err := r.connection.validate(); err != nil {
		return nil, err
	}
	if bucket != "" && !bucketPattern.MatchString(bucket) {
		return nil, errors.New("请输入有效的 R2 Bucket 名称")
	}
	if prefix != "" && !validKey(prefix) {
		return nil, errors.New("此 R2 路径无法通过 rclone 浏览")
	}
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	out, err := r.run(ctx, "lsjson", remotePath(bucket, prefix, true), "--no-modtime", "--no-mimetype")
	if err != nil {
		return nil, err
	}
	var entries []remoteEntry
	if err := json.Unmarshal(out, &entries); err != nil {
		return nil, fmt.Errorf("无法解析 rclone 列表：%w", err)
	}
	sortRemoteEntries(entries)
	return entries, nil
}

func sortRemoteEntries(entries []remoteEntry) {
	slices.SortFunc(entries, func(a, b remoteEntry) int {
		if a.IsDir != b.IsDir {
			if a.IsDir {
				return -1
			}
			return 1
		}
		return strings.Compare(a.Name, b.Name)
	})
}

func (r rcloneClient) createFolder(ctx context.Context, bucket, key string) error {
	if err := r.connection.validate(); err != nil {
		return err
	}
	if !bucketPattern.MatchString(bucket) || !validKey(key) {
		return errors.New("无效的 R2 文件夹路径")
	}
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	_, err := r.run(ctx, "mkdir", remotePath(bucket, key, true), "--s3-directory-markers")
	return err
}

type direction string

const (
	download direction = "下载"
	upload   direction = "上传"
)

func (r rcloneClient) validateTransfer(m mapping, d direction) error {
	if err := r.connection.validate(); err != nil {
		return err
	}
	if m.Account != r.connection.Account {
		return errors.New("请先切换到这条记录对应的 R2 账户")
	}
	if !bucketPattern.MatchString(m.Bucket) || !(m.Folder && m.Key == "" || validKey(m.Key)) {
		return errors.New("无效的 R2 文件或文件夹路径")
	}
	return checkLocalPath(m.Local, m.Folder, d == upload)
}

func (r rcloneClient) transfer(ctx context.Context, m mapping, d direction) error {
	if err := r.validateTransfer(m, d); err != nil {
		return err
	}
	switch m.Mode {
	case mergeJSONMode:
		return r.mergeTransfer(ctx, m, d)
	case overwrite:
	default:
		return errors.New("请选择有效的同步方式")
	}

	remote := remotePath(m.Bucket, m.Key, m.Folder)
	if d == download && !m.Folder {
		statCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
		out, err := r.run(statCtx, "lsjson", remote, "--stat", "--no-modtime", "--no-mimetype")
		cancel()
		if err != nil {
			return err
		}
		var entry *remoteEntry
		if err := json.Unmarshal(out, &entry); err != nil {
			return fmt.Errorf("无法确认远端文件类型：%w", err)
		}
		if entry == nil || entry.IsDir {
			return errors.New("远端文件不存在或已变成文件夹")
		}
	}
	src, dst := remote, m.Local
	if d == upload {
		src, dst = dst, src
	}
	command := "copyto"
	if m.Folder {
		command = "copy"
	}
	_, err := r.run(ctx, command, src, dst, "--ignore-times", "--error-on-no-transfer")
	return err
}

func localPath(value string) (string, error) {
	if !filepath.IsAbs(value) || strings.ContainsRune(value, 0) {
		return "", errors.New("请选择完整的本地绝对路径")
	}
	return filepath.Clean(value), nil
}

func checkLocalPath(path string, folder, source bool) error {
	path, err := localPath(path)
	if err != nil {
		return err
	}
	for current := path; ; current = filepath.Dir(current) {
		info, err := os.Lstat(current)
		if err != nil {
			if !errors.Is(err, os.ErrNotExist) || source {
				return fmt.Errorf("检查本地路径：%w", err)
			}
		} else {
			wantDirectory := folder || current != path
			if wantDirectory && !info.IsDir() && !isSystemDirectoryAlias(current, info) ||
				!wantDirectory && !info.Mode().IsRegular() {
				return fmt.Errorf("本地路径类型不匹配：%s", current)
			}
		}
		if filepath.Dir(current) == current {
			return nil
		}
	}
}

func isSystemDirectoryAlias(path string, info os.FileInfo) bool {
	if runtime.GOOS != "darwin" || info.Mode()&os.ModeSymlink == 0 {
		return false
	}
	// macOS exposes these directories from /private through root-level symlinks.
	switch path {
	case "/etc", "/tmp", "/var":
		target, err := os.Readlink(path)
		return err == nil && (target == "private"+path || target == "/private"+path)
	default:
		return false
	}
}

func findRclone(executable string) (string, error) {
	if executable != "" {
		return exec.LookPath(executable)
	}
	bin, err := exec.LookPath("rclone")
	if err == nil || runtime.GOOS != "darwin" {
		return bin, err
	}
	// Finder launches apps without the shell's Homebrew PATH.
	for _, candidate := range []string{"/opt/homebrew/bin/rclone", "/usr/local/bin/rclone"} {
		if bin, err := exec.LookPath(candidate); err == nil {
			return bin, nil
		}
	}
	return "", err
}

func (r rcloneClient) run(ctx context.Context, args ...string) ([]byte, error) {
	bin, err := findRclone(r.executable)
	if err != nil {
		return nil, fmt.Errorf("无法运行 %s，请检查安装位置或在连接设置中重新选择：%w", rcloneExecutableName, err)
	}
	cmd := exec.CommandContext(ctx, bin, append([]string{"--config", nullConfig()}, args...)...)
	hideConsole(cmd)
	cmd.Env = r.environment(os.Environ())
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	switch {
	case err == nil:
		return out, nil
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return nil, errors.New("rclone 操作超时，请检查网络和连接设置")
	case ctx.Err() != nil:
		return nil, ctx.Err()
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 9 {
		return nil, errors.New("源位置没有可传输的文件")
	}
	detail := r.redact(stderr.String())
	if detail == "" {
		detail = r.redact(err.Error())
	}
	return nil, fmt.Errorf("rclone：%s", detail)
}

func (r rcloneClient) environment(parent []string) []string {
	env := make([]string, 0, len(parent)+8)
	for _, v := range parent {
		if !strings.HasPrefix(strings.ToUpper(v), "RCLONE_") {
			env = append(env, v)
		}
	}
	c := r.connection
	if c.Account == "" {
		return env
	}
	return append(env,
		"RCLONE_CONFIG_R2SYNC_TYPE=s3",
		"RCLONE_CONFIG_R2SYNC_PROVIDER=Cloudflare",
		"RCLONE_CONFIG_R2SYNC_ENV_AUTH=false",
		"RCLONE_CONFIG_R2SYNC_REGION=auto",
		"RCLONE_CONFIG_R2SYNC_ENDPOINT="+r.endpointURL(),
		"RCLONE_CONFIG_R2SYNC_ACCESS_KEY_ID="+c.KeyID,
		"RCLONE_CONFIG_R2SYNC_SECRET_ACCESS_KEY="+c.Secret,
		"RCLONE_CONFIG_R2SYNC_NO_CHECK_BUCKET=true",
	)
}

func (r rcloneClient) redact(value string) string {
	for _, credential := range []string{r.connection.Secret, r.connection.KeyID} {
		if credential != "" {
			value = strings.ReplaceAll(value, credential, "[已隐藏]")
		}
	}
	lines := strings.Split(strings.TrimSpace(value), "\n")
	if len(lines) > 3 {
		lines = lines[len(lines)-3:]
	}
	message := []rune(strings.Join(lines, "\n"))
	if len(message) > 750 {
		return string(message[:750]) + "…"
	}
	return string(message)
}
