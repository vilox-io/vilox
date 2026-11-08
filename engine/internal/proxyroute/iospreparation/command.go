package iospreparation

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os/exec"
	"path/filepath"
)

// Command invokes a prebuilt ProxyPreferences component by absolute path, without
// a shell, sudo, AppleScript or runtime compilation. Component packaging remains
// an explicit integration obligation. Nothing mutates merely by constructing it.
type Command struct {
	Executable   string
	transactions *commandTransactions
}

func NewCommand(executable, journalRoot string) Command {
	return Command{Executable: executable, transactions: &commandTransactions{root: journalRoot, active: map[string]*commandTransaction{}}}
}

func (c Command) invoke(ctx context.Context, op string, in, out any) error {
	if !filepath.IsAbs(c.Executable) {
		return ErrInvalid
	}
	var b []byte
	var err error
	if in != nil {
		b, err = json.Marshal(in)
		if err != nil {
			return err
		}
	}
	cmd := exec.CommandContext(ctx, c.Executable, op)
	cmd.Stdin = bytes.NewReader(b)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err = cmd.Run(); err != nil {
		return errors.Join(err, errors.New(stderr.String()))
	}
	dec := json.NewDecoder(&stdout)
	dec.DisallowUnknownFields()
	if err = dec.Decode(out); err != nil {
		return err
	}
	var trailing any
	if err = dec.Decode(&trailing); err != io.EOF {
		return errors.Join(ErrInvalid, err)
	}
	return nil
}
func (c Command) Read(ctx context.Context) (s Snapshot, e error) {
	if c.transactions != nil {
		if e = c.transactions.settle(ctx); e != nil {
			return
		}
	}
	e = c.invoke(ctx, "read", nil, &s)
	return
}
func (c Command) Swap(ctx context.Context, s Swap) (r SwapReceipt, e error) {
	request, err := boundComponentSwap(ctx, s)
	if err != nil {
		return SwapReceipt{Outcome: "rejected", Code: err.Error()}, nil
	}
	if c.transactions == nil {
		return r, errors.New("IOS_PROXY_TRANSACTION_COMPONENT_REQUIRED")
	}
	r, e = c.transactionSwap(ctx, request)
	return
}
func (c Command) SystemAuthorizationRequired() bool { return true }
func (c Command) QRCode(ctx context.Context, url string) ([]byte, error) {
	var v struct {
		PNG []byte `json:"png"`
	}
	e := c.invoke(ctx, "qr", map[string]string{"url": url}, &v)
	return v.PNG, e
}
