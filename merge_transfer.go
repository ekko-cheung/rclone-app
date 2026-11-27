package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	smithyhttp "github.com/aws/smithy-go/transport/http"
)

type mergeMode int

const (
	overwrite mergeMode = iota
	mergeJSONMode
	mergeTextMode
)

var mergeModeLabels = []string{"覆盖同名", "合并 JSON", "合并文本"}

func (mode mergeMode) label() string {
	if mode < overwrite || int(mode) >= len(mergeModeLabels) {
		return "未知方式"
	}
	return mergeModeLabels[mode]
}

type mergeSnapshot struct {
	local      []byte
	localInfo  os.FileInfo
	remote     []byte
	remoteInfo *s3.GetObjectOutput
}

func (s mergeSnapshot) contents(d direction) (source, target []byte) {
	if d == upload {
		return s.local, s.remote
	}
	return s.remote, s.local
}

func (r rcloneClient) mergeTransfer(ctx context.Context, m mapping, d direction) error {
	snapshot, err := r.readMergeSnapshot(ctx, m, d)
	if err != nil {
		return err
	}
	source, target := snapshot.contents(d)
	result, err := mergeJSON(source, target)
	if err != nil {
		return err
	}
	return r.writeMergeSnapshot(ctx, m, d, snapshot, result)
}

func (r rcloneClient) readMergeSnapshot(ctx context.Context, m mapping, d direction) (mergeSnapshot, error) {
	if m.Folder {
		return mergeSnapshot{}, errors.New("内容合并仅支持单个文件")
	}
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()

	local, info, err := readLocalMergeFile(m.Local)
	if err != nil {
		return mergeSnapshot{}, fmt.Errorf("读取本地文件：%w", err)
	}
	if d == upload && info == nil {
		return mergeSnapshot{}, errors.New("本地源文件已不存在")
	}
	remote, object, err := readRemoteMergeFile(ctx, r.mergeS3Client(), m)
	if err != nil {
		return mergeSnapshot{}, fmt.Errorf("读取远端文件：%s", r.redact(err.Error()))
	}
	if d == download && object == nil {
		return mergeSnapshot{}, errors.New("远端源文件已不存在")
	}
	return mergeSnapshot{local: local, localInfo: info, remote: remote, remoteInfo: object}, nil
}

func (r rcloneClient) mergeS3Client() *s3.Client {
	// S3 conditional PUT compares the ETag of the file we actually read.
	return s3.New(s3.Options{
		Region: "auto", BaseEndpoint: aws.String(r.endpointURL()), UsePathStyle: true,
		Credentials: aws.CredentialsProviderFunc(func(context.Context) (aws.Credentials, error) {
			return aws.Credentials{AccessKeyID: r.connection.KeyID, SecretAccessKey: r.connection.Secret}, nil
		}),
		RequestChecksumCalculation: aws.RequestChecksumCalculationWhenRequired,
		ResponseChecksumValidation: aws.ResponseChecksumValidationWhenRequired,
		RetryMaxAttempts:           1,
	})
}

func (r rcloneClient) writeMergeSnapshot(ctx context.Context, m mapping, d direction, s mergeSnapshot, data []byte) error {
	_, target := s.contents(d)
	if target != nil && bytes.Equal(data, target) {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	if d == download {
		return writeLocalMergeFile(ctx, m.Local, data, s.local, s.localInfo)
	}
	return r.writeRemoteMergeFile(ctx, r.mergeS3Client(), m, data, s.remoteInfo)
}

func readRemoteMergeFile(ctx context.Context, client *s3.Client, m mapping) ([]byte, *s3.GetObjectOutput, error) {
	object, err := client.GetObject(ctx, &s3.GetObjectInput{Bucket: &m.Bucket, Key: &m.Key})
	var missing *types.NoSuchKey
	if errors.As(err, &missing) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	data, err := readMergeContent(object.Body)
	object.Body.Close()
	object.Body = nil
	return data, object, err
}

func (r rcloneClient) writeRemoteMergeFile(ctx context.Context, client *s3.Client, m mapping, data []byte, previous *s3.GetObjectOutput) error {
	contentType := "application/json"
	if m.Mode == mergeTextMode {
		contentType = "text/plain; charset=utf-8"
	}
	put := &s3.PutObjectInput{
		Bucket: &m.Bucket, Key: &m.Key, Body: bytes.NewReader(data),
		ContentType: aws.String(contentType), IfNoneMatch: aws.String("*"),
	}
	if previous != nil {
		if aws.ToString(previous.ETag) == "" {
			return errors.New("远端文件缺少 ETag，无法安全写入")
		}
		put.IfNoneMatch, put.IfMatch = nil, previous.ETag
		put.Metadata = previous.Metadata
		put.CacheControl = previous.CacheControl
		put.ContentDisposition = previous.ContentDisposition
		put.ContentLanguage = previous.ContentLanguage
		put.Expires = previous.Expires
		put.StorageClass = previous.StorageClass
		if previous.ContentType != nil {
			put.ContentType = previous.ContentType
		}
	}
	_, err := client.PutObject(ctx, put)
	var response *smithyhttp.ResponseError
	if errors.As(err, &response) {
		switch response.HTTPStatusCode() {
		case http.StatusPreconditionFailed, http.StatusConflict:
			return errors.New("远端文件已被更改，请重新合并")
		}
	}
	if err != nil {
		return fmt.Errorf("写入远端文件：%s", r.redact(err.Error()))
	}
	return nil
}

func readLocalMergeFile(path string) ([]byte, os.FileInfo, error) {
	if err := checkLocalPath(path, false, false); err != nil {
		return nil, nil, err
	}
	file, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return nil, nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, nil, errors.New("本地路径必须是普通文件")
	}
	data, err := readMergeContent(file)
	return data, info, err
}

func writeLocalMergeFile(ctx context.Context, path string, data, previous []byte, info os.FileInfo) error {
	if err := checkLocalPath(path, false, false); err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	file, err := os.CreateTemp(dir, ".r2sync-merge-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	var writeErr error
	if info != nil {
		writeErr = file.Chmod(info.Mode().Perm())
	}
	if writeErr == nil {
		_, writeErr = file.Write(data)
	}
	if writeErr == nil {
		writeErr = file.Sync()
	}
	if err := errors.Join(writeErr, file.Close()); err != nil {
		return err
	}
	current, currentInfo, err := readLocalMergeFile(path)
	if err != nil {
		return err
	}
	sameFile := currentInfo == nil && info == nil ||
		currentInfo != nil && info != nil && os.SameFile(info, currentInfo) && currentInfo.Mode() == info.Mode()
	if !sameFile || !bytes.Equal(previous, current) {
		return errors.New("本地文件已被更改，请重新合并")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return os.Rename(file.Name(), path)
}
