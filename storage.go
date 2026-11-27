package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/egoist/mygo"
)

type connection struct {
	Account string
	KeyID   string
	Secret  string
}

const credentialName = "cloudflare-r2"

var credentialStore = mygo.Secrets.Service("app.r2configsync.desktop")

func loadConnection() (connection, error) {
	var c connection
	data, err := credentialStore.Get(credentialName)
	if errors.Is(err, mygo.ErrSecretNotFound) {
		return c, nil
	}
	if err != nil {
		return c, err
	}
	if err := json.Unmarshal(data, &c); err != nil {
		return connection{}, errors.New("无法读取已保存的 R2 凭据，请重新填写")
	}
	return c, c.validate()
}

func saveConnection(c connection) error {
	data, err := json.Marshal(c)
	if err != nil {
		return err
	}
	return credentialStore.Set(credentialName, data)
}

type savedState struct {
	Executable string    `json:"rclone_executable,omitempty"`
	Mappings   []mapping `json:"mappings,omitempty"`
}

type mapping struct {
	Account string    `json:"account"`
	Bucket  string    `json:"bucket"`
	Key     string    `json:"key"`
	Folder  bool      `json:"folder"`
	Local   string    `json:"local"`
	Mode    mergeMode `json:"merge_mode,omitempty"`
}

func (m *mapping) UnmarshalJSON(data []byte) error {
	type plainMapping mapping
	var saved struct {
		plainMapping
		LegacyMerge bool `json:"merge"`
	}
	if err := json.Unmarshal(data, &saved); err != nil {
		return err
	}
	*m = mapping(saved.plainMapping)
	if m.Mode == overwrite && saved.LegacyMerge {
		m.Mode = mergeJSONMode
	}
	return nil
}

func (m mapping) same(other mapping) bool {
	localMatches := m.Local == other.Local
	if runtime.GOOS != "darwin" {
		localMatches = strings.EqualFold(m.Local, other.Local)
	}
	return m.Account == other.Account && m.Bucket == other.Bucket &&
		m.Key == other.Key && m.Folder == other.Folder && localMatches
}

func (m mapping) remoteLabel() string {
	label := m.Bucket + "/" + m.Key
	if m.Folder && m.Key != "" {
		label += "/"
	}
	return label
}

func loadState(path string) (savedState, error) {
	var s savedState
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return s, err
	}
	if err := json.Unmarshal(data, &s); err != nil {
		return savedState{}, fmt.Errorf("读取快捷列表和设置：%w", err)
	}
	return s, nil
}

func saveState(path string, s savedState) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, "settings-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	encoder := json.NewEncoder(f)
	encoder.SetIndent("", "  ")
	writeErr := encoder.Encode(s)
	if writeErr == nil {
		writeErr = f.Sync()
	}
	if err := errors.Join(writeErr, f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}
