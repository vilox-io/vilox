// Package appsdk connects to the GoblinX SDK inside the app under test.
package appsdk

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net"
	"sync"
)

const DevicePort = 19820
const MaxFrame = 10 << 20

type Tool struct {
	Group       string          `json:"group"`
	Name        string          `json:"name"`
	Title       string          `json:"title"`
	Description string          `json:"description"`
	Parameters  json.RawMessage `json:"parameters"`
}

type Discovery struct {
	DeviceID   string `json:"device_id"`
	DeviceName string `json:"device_name"`
	Platform   string `json:"platform"`
	AppVersion string `json:"app_version"`
	Tools      []Tool `json:"tools"`
}

type RPCError struct {
	Code    int
	Message string
}

func (e *RPCError) Error() string {
	return e.Message
}

type message struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      *string         `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error,omitempty"`
}

type Client struct {
	connection io.ReadWriteCloser
	gate       chan struct{}
	closeOnce  sync.Once
}

func NewClient(connection io.ReadWriteCloser) *Client {
	return &Client{connection: connection, gate: make(chan struct{}, 1)}
}

func (c *Client) Close() error {
	var err error
	c.closeOnce.Do(func() { err = c.connection.Close() })
	return err
}

func ReadFrame(reader io.Reader) ([]byte, error) {
	var header [4]byte
	if _, err := io.ReadFull(reader, header[:]); err != nil {
		return nil, err
	}
	size := binary.BigEndian.Uint32(header[:])
	if size > MaxFrame {
		return nil, errors.New("APP_SDK_FRAME_TOO_LARGE")
	}
	body := make([]byte, int(size))
	_, err := io.ReadFull(reader, body)
	return body, err
}

func WriteFrame(writer io.Writer, body []byte) (int, error) {
	if len(body) > MaxFrame {
		return 0, errors.New("APP_SDK_FRAME_TOO_LARGE")
	}
	frame := make([]byte, 4+len(body))
	binary.BigEndian.PutUint32(frame, uint32(len(body)))
	copy(frame[4:], body)
	total := 0
	for total < len(frame) {
		n, err := writer.Write(frame[total:])
		total += n
		if err != nil {
			return total, err
		}
		if n == 0 {
			return total, io.ErrNoProgress
		}
	}
	return total, nil
}

func (c *Client) exchange(ctx context.Context, id, method string, params any) (json.RawMessage, error) {
	if id == "" {
		return nil, errors.New("APP_SDK_REQUEST_ID_REQUIRED")
	}
	select {
	case c.gate <- struct{}{}:
		defer func() { <-c.gate }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	encodedParams, err := json.Marshal(params)
	if err != nil {
		return nil, err
	}
	body, err := json.Marshal(message{JSONRPC: "2.0", ID: &id, Method: method, Params: encodedParams})
	if err != nil {
		return nil, err
	}
	stop := context.AfterFunc(ctx, func() { _ = c.Close() })
	defer stop()
	if _, err := WriteFrame(c.connection, body); err != nil {
		_ = c.Close()
		return nil, err
	}
	for {
		body, err := ReadFrame(c.connection)
		if err != nil {
			_ = c.Close()
			return nil, err
		}
		if len(body) == 0 {
			continue
		}
		var response message
		if json.Unmarshal(body, &response) != nil || response.JSONRPC != "2.0" {
			_ = c.Close()
			return nil, errors.New("APP_SDK_RESPONSE_INVALID")
		}
		if response.ID == nil && response.Method != "" {
			continue
		}
		if response.ID == nil || *response.ID != id || response.Method != "" || (response.Error == nil) == (len(response.Result) == 0) {
			_ = c.Close()
			return nil, errors.New("APP_SDK_RESPONSE_IDENTITY_MISMATCH")
		}
		if response.Error != nil {
			return nil, &RPCError{Code: response.Error.Code, Message: response.Error.Message}
		}
		return response.Result, nil
	}
}

func (c *Client) Discover(ctx context.Context, requestID string) (Discovery, error) {
	raw, err := c.exchange(ctx, requestID, "discover", map[string]any{})
	if err != nil {
		return Discovery{}, err
	}
	var discovery Discovery
	if json.Unmarshal(raw, &discovery) != nil || discovery.DeviceID == "" || discovery.Platform == "" || discovery.Tools == nil {
		return Discovery{}, errors.New("APP_SDK_DISCOVERY_INVALID")
	}
	return discovery, nil
}

func (c *Client) Invoke(ctx context.Context, requestID, toolID string, args map[string]any) (json.RawMessage, error) {
	if toolID == "" {
		return nil, errors.New("APP_SDK_TOOL_REQUIRED")
	}
	return c.exchange(ctx, requestID, "invoke", map[string]any{"tool": toolID, "args": args})
}

func Dial(ctx context.Context, address string) (*Client, error) {
	host, _, err := net.SplitHostPort(address)
	if err != nil || net.ParseIP(host) == nil || !net.ParseIP(host).IsLoopback() {
		return nil, errors.New("APP_SDK_LOOPBACK_ROUTE_REQUIRED")
	}
	connection, err := (&net.Dialer{}).DialContext(ctx, "tcp", address)
	if err != nil {
		return nil, err
	}
	return NewClient(connection), nil
}
