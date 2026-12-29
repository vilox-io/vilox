package client

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"
)

// EventChannelError is the Engine's refusal of an event subscription. Auth and
// request errors are permanent; a draining Engine or a handover in progress is
// transient and is retried within a bounded window.
type EventChannelError struct {
	Status int
}

func (e *EventChannelError) Error() string {
	return fmt.Sprintf("EVENT_CHANNEL_REJECTED: %d", e.Status)
}

func (e *EventChannelError) Retryable() bool {
	switch e.Status {
	case 408, 425, 429, 500, 502, 503, 504:
		return true
	}
	return false
}

const (
	// A single disconnect gets a fresh retry budget. A stream that has served
	// at least one complete SSE block resets the budget, so a long-lived CLI
	// subscription survives repeated handovers without retaining an unbounded
	// reconnect loop after a permanently stopped Engine.
	maxEventReconnectAttempts = 6
	eventReconnectDelay       = 250 * time.Millisecond
	eventReconnectMaxDelay    = 4 * time.Second
)

var errEventOutput = errors.New("EVENT_STREAM_OUTPUT")

// FollowEvents consumes the Engine's SSE channel until ctx ends, reconnecting
// after a handover with the last complete event ID. The server explicitly
// signals an expired cursor before resuming at the retained window.
// Reconnection is bounded: a disconnect that never delivers a
// complete event gives up after maxEventReconnectAttempts with exponential
// backoff. This is not a background health loop; it only runs while the caller
// keeps the subscription open.
func (c *Client) FollowEvents(ctx context.Context, query, lastID string, output io.Writer) error {
	failures := 0
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		response, err := c.OpenEvents(ctx, query, lastID)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if !eventRetryable(err) {
				return err
			}
			if failures >= maxEventReconnectAttempts {
				return fmt.Errorf("EVENT_STREAM_LOST: event channel did not return after %d reconnect attempts: %w", maxEventReconnectAttempts, err)
			}
			if waitErr := waitEventReconnect(ctx, failures); waitErr != nil {
				return waitErr
			}
			failures++
			continue
		}
		nextID, progressed, readErr := copyEventStream(ctx, response.Body, output, lastID)
		_ = response.Body.Close()
		lastID = nextID
		if errors.Is(readErr, errEventOutput) {
			return readErr
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if progressed {
			failures = 0
		} else {
			if failures >= maxEventReconnectAttempts {
				if readErr == nil {
					readErr = io.EOF
				}
				return fmt.Errorf("EVENT_STREAM_LOST: event channel closed without a complete event after %d reconnect attempts: %w", maxEventReconnectAttempts, readErr)
			}
		}
		if waitErr := waitEventReconnect(ctx, failures); waitErr != nil {
			return waitErr
		}
		if !progressed {
			failures++
		}
	}
}

func eventRetryable(err error) bool {
	var channel *EventChannelError
	if errors.As(err, &channel) {
		return channel.Retryable()
	}
	return !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded)
}

func waitEventReconnect(ctx context.Context, failures int) error {
	delay := eventReconnectDelay
	for i := 0; i < failures && delay < eventReconnectMaxDelay; i++ {
		delay *= 2
		if delay > eventReconnectMaxDelay {
			delay = eventReconnectMaxDelay
		}
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// copyEventStream forwards complete SSE blocks and advances lastID only when
// the terminating blank line has been written. A connection ending mid-event
// therefore resumes from the previous committed sequence, not the incomplete
// one. progressed is true only after a complete block reaches output, which is
// the fact that earns a fresh reconnect budget.
func copyEventStream(ctx context.Context, body io.Reader, output io.Writer, lastID string) (string, bool, error) {
	reader := bufio.NewReaderSize(body, 64*1024)
	lines := make([]string, 0, 8)
	pendingID := ""
	hasID := false
	progressed := false

	flush := func() error {
		if len(lines) == 0 {
			return nil
		}
		for _, line := range lines {
			if _, err := fmt.Fprintln(output, line); err != nil {
				return fmt.Errorf("%w: %v", errEventOutput, err)
			}
		}
		if _, err := fmt.Fprintln(output); err != nil {
			return fmt.Errorf("%w: %v", errEventOutput, err)
		}
		if hasID {
			lastID = pendingID
		}
		lines = lines[:0]
		pendingID = ""
		hasID = false
		progressed = true
		return nil
	}

	for {
		if err := ctx.Err(); err != nil {
			return lastID, progressed, err
		}
		text, err := reader.ReadString('\n')
		if len(text) > 0 {
			line := strings.TrimSuffix(text, "\n")
			line = strings.TrimSuffix(line, "\r")
			if line == "" {
				if flushErr := flush(); flushErr != nil {
					return lastID, progressed, flushErr
				}
			} else {
				lines = append(lines, line)
				if strings.HasPrefix(line, "id:") {
					pendingID = strings.TrimSpace(line[len("id:"):])
					hasID = true
				}
			}
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				if len(lines) > 0 {
					return lastID, progressed, io.ErrUnexpectedEOF
				}
				return lastID, progressed, io.EOF
			}
			return lastID, progressed, err
		}
	}
}
