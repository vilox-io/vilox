package providers

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os/exec"
	"testing"
	"time"
)

func TestObservedProcessDrainsOutputAndFencesObserverBeforeRetirement(t *testing.T) {
	m := NewProcesses()
	var stdout, stderr bytes.Buffer
	entered, release := make(chan error, 1), make(chan struct{})
	if err := m.StartObserved("owned", "/bin/sh", []string{"-c", "printf 'original stdout'; printf 'original stderr' >&2; exit 65"}, &stdout, &stderr, func(err error) error { entered <- err; <-release; return nil }); err != nil {
		t.Fatal(err)
	}
	var waitErr error
	select {
	case waitErr = <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("observer not invoked")
	}
	var exit *exec.ExitError
	if !errors.As(waitErr, &exit) || exit.ExitCode() != 65 || stdout.String() != "original stdout" || stderr.String() != "original stderr" {
		t.Fatal("Wait/output facts lost", waitErr, stdout.String(), stderr.String())
	}
	if err := m.CheckShutdown(); err == nil {
		t.Fatal("observer was not part of retirement")
	}
	m.mu.Lock()
	child := m.children["owned"]
	m.mu.Unlock()
	select {
	case <-child.Done:
		t.Fatal("Done published before observer")
	default:
	}
	stopped := make(chan error, 1)
	go func() { stopped <- m.StopAndWait(context.Background(), "owned") }()
	select {
	case err := <-stopped:
		t.Fatal("retirement passed pending observer", err)
	default:
	}
	close(release)
	select {
	case err := <-stopped:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("retirement failed")
	}
	if err := m.CheckShutdown(); err != nil {
		t.Fatal(err)
	}
}

func TestObservedProcessPublicationFailureCannotBecomeSuccessfulClosure(t *testing.T) {
	m := NewProcesses()
	failure := errors.New("original diagnostic sync failure")
	observed := make(chan struct{})
	if err := m.StartObserved("owned", "/bin/sh", []string{"-c", "exit 65"}, io.Discard, io.Discard, func(error) error { close(observed); return failure }); err != nil {
		t.Fatal(err)
	}
	<-observed
	if err := m.StopAndWait(context.Background(), "owned"); !errors.Is(err, failure) {
		t.Fatal("callback error swallowed", err)
	}
	if err := m.StopAndWait(context.Background(), "owned"); !errors.Is(err, failure) {
		t.Fatal("failed publication became absence", err)
	}
	if err := m.Start("owned", "/bin/sh", []string{"-c", "exit 0"}); err == nil {
		t.Fatal("unknown receipt owner overwritten")
	}
}
