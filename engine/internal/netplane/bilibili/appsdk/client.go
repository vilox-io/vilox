// Package appsdk owns interoperability with the existing kntr GoblinX SDK.
// Device routing, native-device ownership and durable requests belong to Engine.
package appsdk

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net"
	"sync"

	"dev.vilox/engine/internal/contracts"
)

const DevicePort = 19820
const MaxFrame = 10 << 20 // kntr FrameCodec.MAX_CARRY_SIZE / payload limit.

type Tool struct {
	Group       string          `json:"group"`
	Name        string          `json:"name"`
	Title       string          `json:"title"`
	Description string          `json:"description"`
	Parameters  json.RawMessage `json:"parameters"`
	ID          string          `json:"id"`
	Effect      string          `json:"effect"`
}

type Discovery struct {
	DeviceID   string `json:"device_id"`
	DeviceName string `json:"device_name"`
	Platform   string `json:"platform"`
	AppVersion string `json:"app_version"`
	Tools      []Tool `json:"tools"`
}

type Failure struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	RPCCode *int   `json:"rpcCode,omitempty"`
}

type Invocation struct {
	RequestID  string          `json:"requestId"`
	Settlement string          `json:"settlement"`
	Dispatched bool            `json:"dispatched"`
	Result     json.RawMessage `json:"result,omitempty"`
	Error      *Failure        `json:"error,omitempty"`
}

type Notification struct {
	Method string          `json:"method"`
	Params json.RawMessage `json:"params,omitempty"`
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
	discovery  *Discovery
	paired     bool
	Notify     func(Notification)
}

func NewClient(connection io.ReadWriteCloser) *Client {
	return &Client{connection: connection, gate: make(chan struct{}, 1), paired: true}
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

// exchange never retries. Once any frame byte was written, a missing matching
// reply cannot establish whether the original tool executed.
func (c *Client) exchange(ctx context.Context, id, method string, params any) Invocation {
	result := Invocation{RequestID: id, Settlement: "not_dispatched"}
	if id == "" {
		return failed(result, "APP_SDK_REQUEST_ID_REQUIRED")
	}
	select {
	case c.gate <- struct{}{}:
		defer func() { <-c.gate }()
	case <-ctx.Done():
		return failed(result, "APP_SDK_CANCELLED")
	}
	if ctx.Err() != nil {
		return failed(result, "APP_SDK_CANCELLED")
	}
	encodedParams, err := json.Marshal(params)
	if err != nil {
		return failed(result, "APP_SDK_PARAMETERS_INVALID")
	}
	body, err := json.Marshal(message{JSONRPC: "2.0", ID: &id, Method: method, Params: encodedParams})
	if err != nil {
		return failed(result, "APP_SDK_PARAMETERS_INVALID")
	}
	stop := context.AfterFunc(ctx, func() { _ = c.Close() })
	defer stop()
	written, err := WriteFrame(c.connection, body)
	result.Dispatched = written != 0
	if result.Dispatched {
		result.Settlement = "unknown"
	}
	if err != nil {
		_ = c.Close()
		return failed(result, "APP_SDK_WRITE_FAILED")
	}
	for {
		body, err := ReadFrame(c.connection)
		if err != nil {
			_ = c.Close()
			code := "APP_SDK_RESPONSE_UNCONFIRMED"
			if ctx.Err() != nil {
				code = "APP_SDK_CANCELLED"
			}
			return failed(result, code)
		}
		if len(body) == 0 {
			continue // Existing FrameCodec treats an empty frame as a keepalive.
		}
		var response message
		if json.Unmarshal(body, &response) != nil || response.JSONRPC != "2.0" {
			_ = c.Close()
			return failed(result, "APP_SDK_RESPONSE_INVALID")
		}
		if response.ID == nil && response.Method != "" {
			if c.Notify != nil {
				c.Notify(Notification{Method: response.Method, Params: response.Params})
			}
			continue
		}
		if response.ID == nil || *response.ID != id || response.Method != "" || (response.Error == nil) == (len(response.Result) == 0) {
			_ = c.Close()
			return failed(result, "APP_SDK_RESPONSE_IDENTITY_MISMATCH")
		}
		result.Settlement = "completed"
		if response.Error != nil {
			result.Error = &Failure{Code: "APP_SDK_RPC_ERROR", Message: response.Error.Message, RPCCode: &response.Error.Code}
		} else {
			result.Result = response.Result
		}
		return result
	}
}

func failed(result Invocation, code string) Invocation {
	result.Error = &Failure{Code: code, Message: code}
	return result
}

func parseDiscovery(data []byte) (Discovery, error) {
	var result Discovery
	if json.Unmarshal(data, &result) != nil || result.DeviceID == "" || result.Platform == "" || result.Tools == nil {
		return result, errors.New("APP_SDK_DISCOVERY_INVALID")
	}
	seen := map[string]bool{}
	for index := range result.Tools {
		tool := &result.Tools[index]
		if tool.Name == "" || len(tool.Parameters) == 0 {
			return result, errors.New("APP_SDK_DISCOVERY_INVALID")
		}
		tool.ID = tool.Name
		if tool.Group != "" {
			tool.ID = tool.Group + "." + tool.Name
		}
		if seen[tool.ID] {
			return result, errors.New("APP_SDK_DISCOVERY_DUPLICATE_TOOL")
		}
		seen[tool.ID] = true
		var schema map[string]any
		if json.Unmarshal(tool.Parameters, &schema) != nil || schema == nil {
			return result, errors.New("APP_SDK_DISCOVERY_INVALID")
		}
		tool.Effect = toolEffect(tool.ID)
	}
	return result, nil
}

func (c *Client) Discover(ctx context.Context, requestID string) (Discovery, Invocation) {
	invocation := c.exchange(ctx, requestID, "discover", map[string]any{})
	if invocation.Error != nil {
		return Discovery{}, invocation
	}
	discovery, err := parseDiscovery(invocation.Result)
	if err != nil {
		return Discovery{}, failed(invocation, err.Error())
	}
	c.discovery = &discovery
	return discovery, invocation
}

// AcceptRegister handles the simulator's existing unsolicited register frame.
// SDK device_id is a BUVID in current kntr, not the host's native device UUID.
func (c *Client) AcceptRegister(ctx context.Context, expectedSDKDeviceID string) (Discovery, error) {
	stop := context.AfterFunc(ctx, func() { _ = c.Close() })
	defer stop()
	body, err := ReadFrame(c.connection)
	if err != nil {
		_ = c.Close()
		return Discovery{}, errors.New("APP_SDK_REGISTRATION_UNCONFIRMED")
	}
	var notification message
	if json.Unmarshal(body, &notification) != nil || notification.JSONRPC != "2.0" || notification.Method != "register" || notification.ID != nil {
		_ = c.Close()
		return Discovery{}, errors.New("APP_SDK_REGISTRATION_INVALID")
	}
	discovery, err := parseDiscovery(notification.Params)
	if err != nil || expectedSDKDeviceID != "" && expectedSDKDeviceID != discovery.DeviceID {
		_ = c.Close()
		return Discovery{}, errors.New("APP_SDK_REGISTRATION_IDENTITY_MISMATCH")
	}
	c.discovery, c.paired = &discovery, expectedSDKDeviceID != ""
	return discovery, nil
}

func (c *Client) Invoke(ctx context.Context, requestID, toolID string, params map[string]any) Invocation {
	result := Invocation{RequestID: requestID, Settlement: "not_dispatched"}
	if !c.paired {
		return failed(result, "APP_SDK_PAIRING_REQUIRED")
	}
	if c.discovery == nil {
		return failed(result, "APP_SDK_DISCOVERY_REQUIRED")
	}
	for _, tool := range c.discovery.Tools {
		if tool.ID != toolID {
			continue
		}
		var schema map[string]any
		decoder := json.NewDecoder(bytes.NewReader(tool.Parameters))
		decoder.UseNumber()
		if decoder.Decode(&schema) != nil || contracts.ValidateJSONSchema(schema, params) != nil {
			return failed(result, "APP_SDK_PARAMETERS_INVALID")
		}
		return c.exchange(ctx, requestID, "invoke", map[string]any{"tool": toolID, "args": params})
	}
	return failed(result, "APP_SDK_TOOL_NOT_DISCOVERED")
}

// Effect is extension-owned metadata established from the supplied SDK tools.
// Unknown and mixed read/write tools require mutation authorization upstream.
func toolEffect(id string) string {
	switch id {
	case "account.status", "clipboard.read", "database.list", "database.tables", "dd.dump", "dd.get", "dd.keys", "dd.explain", "device.info", "general.timezone", "general.teenager_mode", "player.status", "sandbox.list", "sandbox.read_file", "ui.view_tree", "ui.view_tree_screenshot", "webview.list", "webview.resolve_tap_target":
		return "read"
	case "account.login", "account.logout", "clipboard.write", "dd.mock", "dd.mock_clear", "general.report_log", "player.seek", "router.navigate", "sandbox.delete_file", "webview.click", "webview.input":
		return "write"
	default:
		return "unknown"
	}
}

func Dial(ctx context.Context, address string) (*Client, error) {
	host, _, err := net.SplitHostPort(address)
	if err != nil || net.ParseIP(host) == nil || !net.ParseIP(host).IsLoopback() {
		return nil, errors.New("APP_SDK_LOOPBACK_ROUTE_REQUIRED")
	}
	connection, err := (&net.Dialer{}).DialContext(ctx, "tcp", address)
	if err != nil {
		return nil, errors.New("APP_SDK_ROUTE_CONNECT_FAILED")
	}
	return NewClient(connection), nil
}
