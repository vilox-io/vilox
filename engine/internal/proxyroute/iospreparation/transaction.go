package iospreparation

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
)

// The child holds the system AuthorizationRef and original values for one
// capture Session. Request cancellation abandons waiting, never the writer.
// Process death closes stdin, giving the child the same restoration path as an
// explicit close. Its durable journal is retained when restoration is unknown.
type commandTransactions struct {
	mu     sync.Mutex
	root   string
	active map[string]*commandTransaction
}
type commandTransaction struct {
	mu          sync.Mutex
	plan        Plan
	cmd         *exec.Cmd
	input       io.WriteCloser
	output      io.ReadCloser
	encode      *json.Encoder
	decode      *json.Decoder
	pending     chan struct{}
	receipt     SwapReceipt
	err         error
	closed      bool
	processDone chan struct{}
	processErr  error
}
type transactionMessage struct {
	Operation   string                `json:"operation"`
	JournalPath string                `json:"journalPath,omitempty"`
	Request     *componentSwapRequest `json:"request,omitempty"`
	Swap        *Swap                 `json:"swap,omitempty"`
	Target      string                `json:"target,omitempty"`
}

func (s *commandTransactions) settle(ctx context.Context) error {
	s.mu.Lock()
	active := make([]*commandTransaction, 0, len(s.active))
	for _, tx := range s.active {
		active = append(active, tx)
	}
	s.mu.Unlock()
	for _, tx := range active {
		tx.mu.Lock()
		pending := tx.pending
		tx.mu.Unlock()
		if pending != nil {
			select {
			case <-pending:
			case <-ctx.Done():
				return ctx.Err()
			}
		}
	}
	return nil
}

func (c Command) HasSessionAuthorization(p Plan) bool {
	if c.transactions == nil {
		return false
	}
	c.transactions.mu.Lock()
	tx := c.transactions.active[p.ID]
	c.transactions.mu.Unlock()
	if tx == nil {
		return false
	}
	tx.mu.Lock()
	defer tx.mu.Unlock()
	return !tx.closed && tx.plan.Hash == p.Hash && tx.err == nil
}

func (c Command) transactionSwap(ctx context.Context, request componentSwapRequest) (SwapReceipt, error) {
	var p Plan
	if err := json.Unmarshal(request.Authorization.Plan, &p); err != nil {
		return SwapReceipt{}, err
	}
	p.Hash = request.Authorization.PlanHash
	s := c.transactions
	s.mu.Lock()
	tx := s.active[p.ID]
	initial := tx == nil
	if initial {
		if request.Authorization.Operation != SystemApply || !request.Authorization.AllowInteraction || !filepath.IsAbs(s.root) {
			s.mu.Unlock()
			return SwapReceipt{}, ErrSystemAuthorizationRequired
		}
		// No CommandContext: Engine cancellation must not kill a dispatched write.
		cmd := exec.Command(c.Executable, "transaction")
		input, err := cmd.StdinPipe()
		if err != nil {
			s.mu.Unlock()
			return SwapReceipt{}, err
		}
		output, childOutput, err := os.Pipe()
		if err != nil {
			input.Close()
			s.mu.Unlock()
			return SwapReceipt{}, err
		}
		cmd.Stdout = childOutput
		if err = cmd.Start(); err != nil {
			input.Close()
			output.Close()
			childOutput.Close()
			s.mu.Unlock()
			return SwapReceipt{}, err
		}
		childOutput.Close()
		tx = &commandTransaction{plan: p, cmd: cmd, input: input, output: output, encode: json.NewEncoder(input), decode: json.NewDecoder(output), processDone: make(chan struct{})}
		go func() {
			err := cmd.Wait()
			tx.mu.Lock()
			tx.processErr = err
			tx.closed = true
			if tx.pending == nil {
				tx.output.Close()
			}
			close(tx.processDone)
			tx.mu.Unlock()
		}()
		s.active[p.ID] = tx
	}
	s.mu.Unlock()
	op := "apply"
	if request.Authorization.Operation == SystemRestore {
		op = "close"
	}
	message := transactionMessage{Operation: op, Request: &request}
	if initial {
		message.JournalPath = filepath.Join(s.root, p.ID+".transaction.json")
	}
	return tx.exchange(ctx, message)
}

func (tx *commandTransaction) exchange(ctx context.Context, message transactionMessage) (SwapReceipt, error) {
	tx.mu.Lock()
	if tx.pending != nil || tx.closed {
		tx.mu.Unlock()
		return SwapReceipt{}, ErrUnknown
	}
	if err := tx.encode.Encode(message); err != nil {
		tx.err = err
		tx.closed = true
		tx.input.Close()
		tx.mu.Unlock()
		return SwapReceipt{}, err
	}
	done := make(chan struct{})
	tx.pending = done
	go func() {
		var receipt SwapReceipt
		err := tx.decode.Decode(&receipt)
		finished := message.Operation == "close" || message.Operation == "apply" && receipt.Outcome != "applied"
		if finished {
			closeErr := tx.input.Close()
			if errors.Is(closeErr, os.ErrClosed) {
				closeErr = nil
			}
			<-tx.processDone
			tx.mu.Lock()
			processErr := tx.processErr
			tx.mu.Unlock()
			err = errors.Join(err, closeErr, processErr)
		}
		tx.mu.Lock()
		tx.receipt, tx.err = receipt, err
		tx.pending = nil
		if finished || err != nil {
			tx.closed = true
			tx.input.Close()
			tx.output.Close()
		}
		close(done)
		tx.mu.Unlock()
	}()
	tx.mu.Unlock()
	select {
	case <-ctx.Done():
		return SwapReceipt{}, ctx.Err()
	case <-done:
		tx.mu.Lock()
		defer tx.mu.Unlock()
		return tx.receipt, tx.err
	}
}

// SetSessionEndpoint consumes the already held Session authority. The component
// validates host, services, all unchanged proxy keys, and the original snapshot.
func (c Command) SetSessionEndpoint(ctx context.Context, p Plan, change Swap, target string) (SwapReceipt, error) {
	if !c.HasSessionAuthorization(p) {
		return SwapReceipt{}, ErrSystemAuthorizationRequired
	}
	c.transactions.mu.Lock()
	tx := c.transactions.active[p.ID]
	c.transactions.mu.Unlock()
	op := "switch"
	if target == "" {
		op = "detach"
	}
	return tx.exchange(ctx, transactionMessage{Operation: op, Swap: &change, Target: target})
}
