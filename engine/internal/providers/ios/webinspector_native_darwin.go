//go:build darwin && cgo

package ios

import (
	"bytes"
	"context"
	"dev.vilox/engine/internal/processgroup"
	"errors"
	"io"
	"os"
	"os/exec"
	"sync"
	"syscall"
	"time"
)

const nativeInspectorReady = "IOS_WEBINSPECTOR_NATIVE_READY\n"

type inspectorDiagnostics struct {
	mu    sync.Mutex
	ready chan struct{}
	once  sync.Once
	tail  []byte
	data  []byte
}

func (d *inspectorDiagnostics) Write(p []byte) (int, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	record := append(d.tail, p...)
	if bytes.Contains(record, []byte(nativeInspectorReady)) {
		d.once.Do(func() { close(d.ready) })
	}
	if len(record) > len(nativeInspectorReady) {
		record = record[len(record)-len(nativeInspectorReady):]
	}
	d.tail = bytes.Clone(record)
	if remaining := 4096 - len(d.data); remaining > 0 {
		if remaining > len(p) {
			remaining = len(p)
		}
		d.data = append(d.data, p[:remaining]...)
	}
	return len(p), nil
}
func (d *inspectorDiagnostics) failure() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	// Only this helper's fixed error records cross the provider boundary.
	for _, line := range bytes.Split(d.data, []byte{'\n'}) {
		if bytes.HasPrefix(line, []byte("IOS_WEBINSPECTOR_NATIVE_")) && string(line)+"\n" != nativeInspectorReady {
			return errors.New(string(line))
		}
	}
	return errors.New("IOS_WEBINSPECTOR_NATIVE_HELPER_EXITED")
}

type nativeInspectorConnection struct {
	input      io.WriteCloser
	output     *os.File
	cancel     context.CancelFunc
	done       chan struct{}
	once       sync.Once
	retirement error
}

func (c *nativeInspectorConnection) Read(p []byte) (int, error)  { return c.output.Read(p) }
func (c *nativeInspectorConnection) Write(p []byte) (int, error) { return c.input.Write(p) }
func (c *nativeInspectorConnection) Close() error {
	c.once.Do(func() {
		c.input.Close()
		c.output.Close()
		c.cancel()
		<-c.done
	})
	return c.retirement
}

func openNativeInspector(ctx context.Context, udid, helper string) (io.ReadWriteCloser, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if helper == "" {
		return nil, errors.New("IOS_WEBINSPECTOR_NATIVE_HELPER_NOT_CONFIGURED")
	}
	// The launcher injects the helper from the verified immutable payload.
	// It owns all blocking NSXPC calls; Engine cancellation retires that exact
	// process group, rather than leaving an uninterruptible native goroutine.
	life, cancel := context.WithCancel(context.Background())
	cmd := exec.CommandContext(life, helper, "--udid", udid)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.Cancel = func() error { return processgroup.Signal(cmd.Process.Pid, syscall.SIGTERM) }
	cmd.WaitDelay = 250 * time.Millisecond
	input, err := cmd.StdinPipe()
	if err != nil {
		cancel()
		return nil, err
	}
	output, writer, err := os.Pipe()
	if err != nil {
		input.Close()
		cancel()
		return nil, err
	}
	cmd.Stdout = writer
	diagnostics := &inspectorDiagnostics{ready: make(chan struct{})}
	cmd.Stderr = diagnostics
	if err = cmd.Start(); err != nil {
		writer.Close()
		output.Close()
		input.Close()
		cancel()
		return nil, errors.Join(errors.New("IOS_WEBINSPECTOR_NATIVE_HELPER_START_FAILED"), err)
	}
	writer.Close()
	connection := &nativeInspectorConnection{input: input, output: output, cancel: cancel, done: make(chan struct{})}
	go func() {
		cmd.Wait()
		connection.retirement = processgroup.Retire(cmd.Process.Pid, cmd.ProcessState)
		close(connection.done)
	}()
	select {
	case <-ctx.Done():
		return nil, errors.Join(ctx.Err(), connection.Close())
	case <-connection.done:
		return nil, errors.Join(diagnostics.failure(), connection.Close())
	case <-diagnostics.ready:
		if err = ctx.Err(); err != nil {
			return nil, errors.Join(err, connection.Close())
		}
		return &pairedInspectorConnection{ReadWriteCloser: connection}, nil
	}
}
