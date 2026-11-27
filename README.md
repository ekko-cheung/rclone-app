# R2 配置同步

在 macOS 和 Windows 上通过 rclone 手动上传或下载 Cloudflare R2 上的配置文件和文件夹。

## 启动

使用 Go 1.27.3 或更高版本构建。

### macOS

运行 `brew install rclone`，或从 [rclone 官网](https://rclone.org/downloads/) 下载与 Mac 架构匹配的版本。从 Finder 启动时，应用会查找 PATH 和 Apple silicon、Intel Mac 上的 Homebrew 默认安装位置。也可以在「连接设置」中选择解压后的 `rclone` 文件，点击「保存 rclone 设置」。

在 Mac 上打包当前架构的应用并打开。

```sh
go tool mygo build -skip-dmg
open "dist/darwin-$(go env GOARCH)/R2 Config Sync.app"
```

运行 `go tool mygo build -skip-dmg -platform darwin/universal` 可生成同时支持 Apple silicon 和 Intel 的应用，输出位于 `dist/darwin-universal/`。去掉 `-skip-dmg` 可同时生成磁盘映像。

### Windows

从 [rclone 官网](https://rclone.org/downloads/) 下载 Windows 版。把 rclone 加到 PATH，或在应用的「连接设置」中选择 `rclone.exe`，点击「保存 rclone 设置」。

使用 MyGo 构建带应用图标的程序。

```powershell
go tool mygo build -skip-installer
& ".\dist\windows-$(go env GOARCH)\R2 Config Sync.exe"
```

## 使用

1. 在 Cloudflare R2 创建具有目标 Bucket 对象读写权限的 [R2 API Token](https://developers.cloudflare.com/r2/api/tokens/)。将 Account ID、Access Key ID 和 Secret Access Key 填入「连接设置」。输入 Bucket 名称可测试连接。
2. 在「新建同步」里打开 Bucket，选择远端文件或进入文件夹后点击「选当前文件夹」。文件对应一个本地文件名，文件夹的内容直接传到选定目录。新路径也可以直接输入。
3. 点击「下载」或「上传」。选定方向的源端覆盖同名文件，目标端独有文件会保留。首次传输成功后，点击「保存到列表」，以后可以从快捷列表直接传输。

同步单个文件时，可以在「新建同步」或快捷列表选择同步方式。

- 「合并 JSON」递归保留两端独有的键。相同键的值不同时会报出冲突位置，并保留原文件。数组作为一个值比较。文件须为不超过 4 MiB 的 UTF-8 JSON 对象。
- 「合并文本」适用于不超过 512 KiB 的 UTF-8 纯文本，例如 INI、TOML、YAML 和 Markdown。选定上传或下载后，左侧显示源文件，右侧以目标文件内容为起点。可以复制所需片段，或点击「追加源文本」，再编辑并确认写入结果。目标文件尚不存在时，右侧以源文件内容为起点。

合并结果只写入上传或下载方向的目标端。快捷列表会保存所选同步方式。

在 Bucket 的任意目录点击「新建文件夹」并输入名称，可以创建空文件夹。点击「上传单个文件…」选择本地文件，再点击「上传」，即可将该文件按原名上传到当前远端目录。

| 平台 | R2 凭据 | 快捷关系和 rclone 程序路径 |
| --- | --- | --- |
| macOS | 登录钥匙串 | `~/Library/Application Support/R2 Config Sync/settings.json` |
| Windows | Windows 凭据管理器 | `%APPDATA%\R2 Config Sync\settings.json` |

## 验证

### macOS

```sh
CGO_ENABLED=0 go test ./...
go tool mygo vet .
# 可选，使用 rclone 启动本机 S3 服务测试真实子进程传输。
R2SYNC_TEST_RCLONE="$(command -v rclone)" go test -run TestRcloneWithLocalS3 -v
```

### Windows

```powershell
$env:CGO_ENABLED = '0'
go test ./...
go tool mygo vet .
# 可选，使用 rclone 启动本机 S3 服务测试真实子进程传输。
$env:R2SYNC_TEST_RCLONE = 'C:\tools\rclone.exe'
go test -run TestRcloneWithLocalS3 -v
```
