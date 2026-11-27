package main

import (
	"os/exec"
	"syscall"
)

func hideConsole(cmd *exec.Cmd) {
	const createNoWindow = 0x08000000
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: createNoWindow}
}

func nullConfig() string { return "NUL" }
