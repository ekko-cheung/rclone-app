package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"
)

const maxTextMergeBytes = 512 << 10

type textMergeDraft struct {
	mapping   mapping
	direction direction
	fromNew   bool
	snapshot  mergeSnapshot
	source    string
	result    string
}

func (draft *textMergeDraft) appendSource() error {
	separator := ""
	if draft.result != "" && !strings.HasSuffix(draft.result, "\n") && !strings.HasPrefix(draft.source, "\n") {
		separator = "\n"
	}
	if len(draft.result)+len(separator)+len(draft.source) > maxTextMergeBytes {
		return errors.New("追加后的文本不能超过 512 KiB")
	}
	draft.result += separator + draft.source
	return nil
}

func (r rcloneClient) prepareTextMerge(ctx context.Context, m mapping, d direction, fromNew bool) (textMergeDraft, error) {
	if err := r.validateTransfer(m, d); err != nil {
		return textMergeDraft{}, err
	}
	snapshot, err := r.readMergeSnapshot(ctx, m, d)
	if err != nil {
		return textMergeDraft{}, err
	}
	source, target := snapshot.contents(d)
	sourceText, err := editableText(source)
	if err != nil {
		return textMergeDraft{}, fmt.Errorf("源文件：%w", err)
	}
	targetText, err := editableText(target)
	if err != nil {
		return textMergeDraft{}, fmt.Errorf("目标文件：%w", err)
	}
	if target == nil {
		targetText = sourceText
	}
	return textMergeDraft{
		mapping: m, direction: d, fromNew: fromNew, snapshot: snapshot,
		source: sourceText, result: targetText,
	}, nil
}

func (r rcloneClient) applyTextMerge(ctx context.Context, draft textMergeDraft) error {
	data, err := draft.content()
	if err != nil {
		return err
	}
	return r.writeMergeSnapshot(ctx, draft.mapping, draft.direction, draft.snapshot, data)
}

func editableText(data []byte) (string, error) {
	if len(data) > maxTextMergeBytes {
		return "", errors.New("文本不能超过 512 KiB")
	}
	if !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
		return "", errors.New("需要 UTF-8 纯文本")
	}
	text := strings.TrimPrefix(string(data), "\ufeff")
	return strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(text), nil
}

func (draft textMergeDraft) content() ([]byte, error) {
	source, original := draft.snapshot.contents(draft.direction)
	if original == nil {
		original = source
	}
	before, err := editableText(original)
	if err != nil {
		return nil, err
	}
	if draft.result == before {
		return original, nil
	}
	result := strings.ReplaceAll(draft.result, "\r\n", "\n")
	result = strings.ReplaceAll(result, "\r", "\n")
	stripped := bytes.ReplaceAll(original, []byte("\r\n"), nil)
	switch {
	case !bytes.ContainsAny(stripped, "\r\n") && bytes.Contains(original, []byte("\r\n")):
		result = strings.ReplaceAll(result, "\n", "\r\n")
	case bytes.ContainsRune(stripped, '\r') && !bytes.ContainsRune(stripped, '\n') &&
		!bytes.Contains(original, []byte("\r\n")):
		result = strings.ReplaceAll(result, "\n", "\r")
	}
	if bytes.HasPrefix(original, []byte("\ufeff")) {
		result = "\ufeff" + result
	}
	data := []byte(result)
	_, err = editableText(data)
	return data, err
}
