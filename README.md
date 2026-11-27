# R2 配置同步

在 Windows 上通过 rclone 手动上传或下载 Cloudflare R2 上的配置文件和文件夹。

## 启动

从 [rclone 官网](https://rclone.org/downloads/) 下载 Windows 版。把 rclone 加到 PATH，或在应用的「连接设置」中选择 `rclone.exe`，点击「保存 rclone 设置」。

使用 Go 1.27.3 或更高版本构建。生成的程序位于 `build\r2-config-sync.exe`。

```powershell
$env:CGO_ENABLED = '0'
go build -ldflags '-H=windowsgui' -o build/r2-config-sync.exe .
.\build\r2-config-sync.exe
```

## 使用

1. 在 Cloudflare R2 创建具有目标 Bucket 对象读写权限的 [R2 API Token](https://developers.cloudflare.com/r2/api/tokens/)。将 Account ID、Access Key ID 和 Secret Access Key 填入「连接设置」。输入 Bucket 名称可测试连接。
2. 在「新建同步」里打开 Bucket，选择远端文件或进入文件夹后点击「选当前文件夹」。文件对应一个本地文件名，文件夹的内容直接传到选定目录。新路径也可以直接输入。
3. 点击「下载」或「上传」。选定方向的源端覆盖同名文件，目标端独有文件会保留。首次传输成功后，点击「保存到列表」，以后可以从快捷列表直接传输。

在 Bucket 的任意目录点击「新建文件夹」并输入名称，可以创建空文件夹。点击「上传单个文件…」选择本地文件，再点击「上传」，即可将该文件按原名上传到当前远端目录。

凭据保存于 Windows 凭据管理器，快捷关系和 rclone 程序路径保存在 `%APPDATA%\R2 Config Sync\settings.json`。

## 验证

```powershell
$env:CGO_ENABLED = '0'
go test ./...
go tool mygo vet .
# 可选，使用 rclone 启动本机 S3 服务测试真实子进程传输。
$env:R2SYNC_TEST_RCLONE = 'C:\tools\rclone.exe'
go test -run TestRcloneWithLocalS3 -v
```
