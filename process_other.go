//go:build !windows

package main

import "os/exec"

const rcloneExecutableName = "rclone"

func hideConsole(*exec.Cmd) {}

func nullConfig() string { return "/dev/null" }
