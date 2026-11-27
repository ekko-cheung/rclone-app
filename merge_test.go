package main

import (
	"bytes"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

func TestMergeJSON(t *testing.T) {
	original := []byte(`{ "big": 9007199254740993, "same": [1, {"flag": true}] }`)
	result, err := mergeJSON([]byte(`{"same":[1,{"flag":true}]}`), original)
	if err != nil || !bytes.Equal(result, original) {
		t.Fatalf("unchanged merge = %s, %v", result, err)
	}
	result, err = mergeJSON([]byte(`{"added":{"foo":true}}`), original)
	if err != nil || !bytes.Contains(result, []byte("9007199254740993")) || !bytes.Contains(result, []byte(`"foo": true`)) {
		t.Fatalf("merge = %s, %v", result, err)
	}
	for _, tc := range []struct{ source, target, want string }{
		{`{"root":{"x/y":1}}`, `{"root":{"x/y":2}}`, "/root/x~1y"},
		{`{"items":[1]}`, `{"items":[2]}`, "/items"},
		{`{"items":[{"one":1,"one":2}]}`, `{}`, "重复键"},
		{`[1,2]`, `{}`, "顶层必须是对象"},
		{`{}`, "", "目标文件"},
	} {
		result, err := mergeJSON([]byte(tc.source), []byte(tc.target))
		if result != nil || err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("merge %s with %s = %s, %v; expected error containing %q", tc.source, tc.target, result, err, tc.want)
		}
	}
}

func TestTextMergeEncoding(t *testing.T) {
	original := []byte("\ufefffirst\r\nsecond\r\n")
	draft := textMergeDraft{
		direction: download,
		snapshot:  mergeSnapshot{local: original},
		result:    "first\nsecond\n",
	}
	data, err := draft.content()
	if err != nil || !bytes.Equal(data, original) {
		t.Fatalf("unchanged text = %q, %v", data, err)
	}
	draft.result += "第三行\n"
	data, err = draft.content()
	if err != nil || string(data) != "\ufefffirst\r\nsecond\r\n第三行\r\n" {
		t.Fatalf("edited text = %q, %v", data, err)
	}
	if _, err := editableText([]byte{0, 0xff}); err == nil {
		t.Fatal("binary data accepted as UTF-8 text")
	}
}

func TestMergeLocalWriteRejectsChangedDestination(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	writeConfig(t, path, `{"before":true}`)
	before, info, err := readLocalMergeFile(path)
	if err != nil {
		t.Fatal(err)
	}
	const externalEdit = `{"edit":true}`
	writeConfig(t, path, externalEdit)
	if err := writeLocalMergeFile(t.Context(), path, []byte(`{"merged":true}`), before, info); err == nil {
		t.Fatal("merge overwrote a change made after reading the target")
	}
	assertConfig(t, path, externalEdit)
}

type mergeTestHTTPClient func(*http.Request) (*http.Response, error)

func (f mergeTestHTTPClient) Do(req *http.Request) (*http.Response, error) { return f(req) }

func TestMergeRemoteWriteUsesPrecondition(t *testing.T) {
	for _, tc := range []struct {
		name, ifMatch, ifNoneMatch string
		previous                   *s3.GetObjectOutput
	}{
		{"create", "", "*", nil},
		{"update", `"original"`, "", &s3.GetObjectOutput{ETag: aws.String(`"original"`)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := s3.New(s3.Options{
				Region: "auto", BaseEndpoint: aws.String("https://s3.example.invalid"),
				UsePathStyle: true, Credentials: aws.AnonymousCredentials{},
				HTTPClient: mergeTestHTTPClient(func(req *http.Request) (*http.Response, error) {
					if req.Method != http.MethodPut || req.Header.Get("If-Match") != tc.ifMatch ||
						req.Header.Get("If-None-Match") != tc.ifNoneMatch {
						t.Errorf("unexpected write precondition: %s %v", req.Method, req.Header)
					}
					return &http.Response{
						StatusCode: http.StatusPreconditionFailed, Header: make(http.Header),
						Body: io.NopCloser(strings.NewReader("<Error><Code>PreconditionFailed</Code></Error>")),
					}, nil
				}),
			})
			m := mapping{Bucket: "configs", Key: "settings.json"}
			err := (rcloneClient{}).writeRemoteMergeFile(t.Context(), client, m, []byte("{}"), tc.previous)
			if err == nil || !strings.Contains(err.Error(), "远端文件已被更改") {
				t.Fatalf("conditional write error = %v", err)
			}
		})
	}
}
