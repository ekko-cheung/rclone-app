package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"reflect"
	"slices"
	"strings"
	"unicode/utf8"
)

const maxMergeBytes = 4 << 20

// A nil destination represents a missing file. Unchanged files keep their original bytes.
func mergeJSON(source, destination []byte) ([]byte, error) {
	src, err := decodeJSONObject(source)
	if err != nil {
		return nil, fmt.Errorf("源文件：%w", err)
	}
	if destination == nil {
		return source, nil
	}
	dst, err := decodeJSONObject(destination)
	if err != nil {
		return nil, fmt.Errorf("目标文件：%w", err)
	}
	changed, err := mergeJSONObjects(dst, src, "")
	if err != nil {
		return nil, err
	}
	if !changed {
		return destination, nil
	}
	var result bytes.Buffer
	encoder := json.NewEncoder(&result)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(dst); err != nil {
		return nil, err
	}
	if result.Len() > maxMergeBytes {
		return nil, errors.New("合并后的文件超过 4 MiB")
	}
	return result.Bytes(), nil
}

func decodeJSONObject(data []byte) (map[string]any, error) {
	if !utf8.Valid(data) || !json.Valid(data) {
		return nil, errors.New("需要有效的 UTF-8 JSON")
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	value, err := readJSONValue(decoder, 0)
	if err != nil {
		return nil, err
	}
	object, ok := value.(map[string]any)
	if !ok {
		return nil, errors.New("JSON 顶层必须是对象")
	}
	return object, nil
}

// json.Valid has already checked the syntax. Walk the tokens to reject duplicate keys
// and preserve exact numbers, including those outside float64's precision or range.
func readJSONValue(decoder *json.Decoder, depth int) (any, error) {
	if depth > 128 {
		return nil, errors.New("JSON 嵌套超过 128 层")
	}
	token, err := decoder.Token()
	if err != nil {
		return nil, err
	}
	switch token {
	case json.Delim('{'):
		object := make(map[string]any)
		for decoder.More() {
			token, err := decoder.Token()
			if err != nil {
				return nil, err
			}
			key := token.(string)
			if _, exists := object[key]; exists {
				return nil, fmt.Errorf("JSON 有重复键 %q", key)
			}
			value, err := readJSONValue(decoder, depth+1)
			if err != nil {
				return nil, err
			}
			object[key] = value
		}
		_, err = decoder.Token()
		return object, err
	case json.Delim('['):
		items := make([]any, 0)
		for decoder.More() {
			value, err := readJSONValue(decoder, depth+1)
			if err != nil {
				return nil, err
			}
			items = append(items, value)
		}
		_, err = decoder.Token()
		return items, err
	default:
		return token, nil
	}
}

func mergeJSONObjects(dst, src map[string]any, path string) (bool, error) {
	changed := false
	for _, key := range slices.Sorted(maps.Keys(src)) {
		incoming := src[key]
		existing, found := dst[key]
		if !found {
			dst[key] = incoming
			changed = true
			continue
		}
		keyPath := path + "/" + strings.ReplaceAll(strings.ReplaceAll(key, "~", "~0"), "/", "~1")
		sourceObject, sourceOK := incoming.(map[string]any)
		targetObject, targetOK := existing.(map[string]any)
		if sourceOK && targetOK {
			nestedChanged, err := mergeJSONObjects(targetObject, sourceObject, keyPath)
			if err != nil {
				return false, err
			}
			changed = changed || nestedChanged
		} else if !reflect.DeepEqual(incoming, existing) {
			return false, fmt.Errorf("JSON 合并冲突：%q 在两端的值不同", keyPath)
		}
	}
	return changed, nil
}

func readMergeContent(r io.Reader) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, maxMergeBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxMergeBytes {
		return nil, errors.New("合并文件不能超过 4 MiB")
	}
	return data, nil
}
