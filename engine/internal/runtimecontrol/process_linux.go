package runtimecontrol

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
)

func startManaged(ctx context.Context, _ string, root, binary string, args []string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	log, err := os.OpenFile(filepath.Join(root, "engine.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer log.Close()
	command := exec.Command(binary, args...)
	command.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	command.Stdout, command.Stderr, command.Dir = log, log, root
	if err = command.Start(); err != nil {
		return err
	}
	go command.Wait()
	return nil
}
