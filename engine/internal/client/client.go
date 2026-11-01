package client

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"dev.vilox/engine/internal/contracts"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"time"
)

func DefaultRoot() string {
	account, e := user.LookupId(strconv.Itoa(os.Getuid()))
	if e != nil {
		return ""
	}
	return filepath.Join(account.HomeDir, "Library", "Application Support", "dev.vilox.studio")
}
func RootID(root string) string {
	root, _ = filepath.Abs(root)
	b := sha256.Sum256([]byte(root))
	return hex.EncodeToString(b[:8])
}
func ClientID(root, kind string) string { return kind + "@" + RootID(root) }
func Socket(root string) string {
	return filepath.Join("/tmp", "dev.vilox.runtime-"+strconv.Itoa(os.Getuid()), RootID(root)+".sock")
}

func OperatorSocket(socket string) string { return socket + ".operator" }

type Client struct {
	Socket           string
	RestrictedSocket string
	Token            string
	HTTP             *http.Client
}

func (c *Client) Delegated(token string) *Client {
	if c.RestrictedSocket != "" {
		return New(c.RestrictedSocket, token)
	}
	child := New(c.Socket, token)
	child.HTTP = c.HTTP
	return child
}

// DispatchState describes only this client's RPC transport. Even an HTTP
// response does not establish whether a mutation reached native dispatch or
// settled: callers must inspect the original request and its durable records.
type DispatchState string

const (
	NotDispatched    DispatchState = "not_dispatched"
	DispatchUnknown  DispatchState = "unknown"
	ResponseReceived DispatchState = "response_received"
)

type RequestReference struct {
	Method      string        `json:"method"`
	WorkspaceID string        `json:"workspaceId"`
	RequestID   string        `json:"requestId,omitempty"`
	Mutates     bool          `json:"mutates"`
	Dispatch    DispatchState `json:"dispatch"`
}

// CallError retains the exact request.status locator and canonical public
// API error. It never contains the token, request body or raw transport error.
// Transport ambiguity is not permission to replay a mutation.
type CallError struct {
	Request    RequestReference   `json:"request"`
	APIError   contracts.APIError `json:"error"`
	HTTPStatus int                `json:"httpStatus,omitempty"`
	cause      error
}

func (e *CallError) Error() string {
	if e.APIError.Message == "" || e.APIError.Message == e.APIError.Code {
		return e.APIError.Code
	}
	return e.APIError.Code + ": " + e.APIError.Message
}

func (e *CallError) Unwrap() error { return e.cause }

func New(socket, token string) *Client {
	return &Client{Socket: socket, Token: token, HTTP: &http.Client{Transport: &http.Transport{Proxy: nil, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{Timeout: 3 * time.Second}).DialContext(ctx, "unix", socket)
	}}}}
}
func RequestID() string {
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		panic(err)
	}
	return strconv.FormatInt(time.Now().UnixMilli(), 10) + ":request_" + hex.EncodeToString(nonce[:])
}

// WithRPCBudget bounds an RPC through its complete response body, including
// byte-preserving browser forwarding. Methods with caller lifetime add no
// transport cutoff: model/attempt calls retain their caller's lifetime, and
// admitted App operations retain their Engine-owned absolute deadline. A local
// RPC timer must not discard an operation's still-pending completion receipt.
// Caller cancellation and event-stream lifetimes remain independent.
func WithRPCBudget(ctx context.Context, method string) (context.Context, context.CancelFunc) {
	if contracts.Methods[method].Lifetime == "caller" {
		return context.WithCancel(ctx)
	}
	budget := 2 * time.Minute
	if method == "device.prepare" || method == "device.resetExecution" {
		// A Harmony preparation may await two official package-install receipts,
		// each bounded at five minutes, plus native startup. The RPC transport
		// must not cancel these owned steps before their platform budgets expire.
		budget = 15 * time.Minute
	}
	return context.WithTimeout(ctx, budget)
}

func (c *Client) Call(ctx context.Context, method, workspace string, params map[string]any) (json.RawMessage, error) {
	ctx, cancel := WithRPCBudget(ctx, method)
	defer cancel()
	id := ""
	info := contracts.Methods[method]
	if info.Mutates {
		id = RequestID()
	}
	reference := RequestReference{Method: method, WorkspaceID: workspace, RequestID: id, Mutates: info.Mutates, Dispatch: NotDispatched}
	failure := func(code, message string, status int) *CallError {
		return &CallError{Request: reference, APIError: contracts.APIError{Code: code, Message: message}, HTTPStatus: status, cause: ctx.Err()}
	}
	req := contracts.APIRequest{Method: method, WorkspaceID: workspace, RequestID: id, Params: params}
	raw, e := json.Marshal(req)
	if e != nil {
		return nil, failure("STUDIO_REQUEST_INVALID", "The RPC request could not be encoded.", 0)
	}
	r, e := http.NewRequestWithContext(ctx, http.MethodPost, "http://vilox/rpc", bytes.NewReader(raw))
	if e != nil {
		return nil, failure("STUDIO_REQUEST_INVALID", "The RPC request could not be created.", 0)
	}
	if c.Token != "" {
		r.Header.Set("Authorization", "Bearer "+c.Token)
	}
	r.Header.Set("Content-Type", "application/json")
	if ctx.Err() != nil {
		return nil, failure("STUDIO_REQUEST_CANCELLED", "The RPC request was cancelled before transport dispatch.", 0)
	}
	if c.HTTP == nil {
		return nil, failure("STUDIO_UNREACHABLE", "The RPC transport is unavailable.", 0)
	}
	// Redirects can replay POST bodies (307/308). This canonical local RPC
	// endpoint never redirects; preserve that response instead of resending.
	transport := *c.HTTP
	transport.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	reference.Dispatch = DispatchUnknown
	resp, e := transport.Do(r)
	if e != nil {
		return nil, failure("STUDIO_UNREACHABLE", "The RPC transport did not return a confirmed response; the operation result is unknown.", 0)
	}
	reference.Dispatch = ResponseReceived
	defer resp.Body.Close()
	body, e := io.ReadAll(io.LimitReader(resp.Body, contracts.RPCResponseBytes+1))
	if e != nil || len(body) > contracts.RPCResponseBytes {
		return nil, failure("STUDIO_RESPONSE_INVALID", "The RPC response was incomplete or exceeded its byte budget; the operation result is unknown.", resp.StatusCode)
	}
	var result struct {
		Result json.RawMessage     `json:"result"`
		Error  *contracts.APIError `json:"error"`
		AsOf   string              `json:"asOf"`
	}
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	decoder.DisallowUnknownFields()
	if e = decoder.Decode(&result); e != nil || decoder.Decode(new(any)) != io.EOF ||
		result.Error != nil && result.Error.Code == "" || result.Error == nil && len(result.Result) == 0 && result.AsOf == "" {
		return nil, failure("STUDIO_RESPONSE_INVALID", "The RPC response was not a canonical result; the operation result is unknown.", resp.StatusCode)
	}
	if result.Error != nil {
		return nil, &CallError{Request: reference, APIError: *result.Error, HTTPStatus: resp.StatusCode}
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, failure("STUDIO_HTTP_ERROR", "The RPC endpoint returned a non-success HTTP response without a canonical API error; the operation result is unknown.", resp.StatusCode)
	}
	return result.Result, nil
}

// OpenEvents owns an open stream until its caller closes the body or cancels ctx.
// RPC's total request budget must never become the lifetime of an event channel.
func (c *Client) OpenEvents(ctx context.Context, query, lastID string) (*http.Response, error) {
	values, err := url.ParseQuery(query)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://vilox/events?"+values.Encode(), nil)
	if err != nil {
		return nil, err
	}
	if c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}
	if lastID != "" {
		req.Header.Set("Last-Event-ID", lastID)
	}
	transport := c.HTTP.Transport
	if configured, ok := transport.(*http.Transport); ok {
		owned := configured.Clone()
		owned.ResponseHeaderTimeout = 2 * time.Minute
		owned.DisableKeepAlives = true
		defer owned.CloseIdleConnections()
		transport = owned
	}
	stream := &http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	response, err := stream.Do(req)
	if err != nil {
		return nil, err
	}
	if response.StatusCode != http.StatusOK {
		response.Body.Close()
		return nil, fmt.Errorf("EVENT_CHANNEL_REJECTED: %d", response.StatusCode)
	}
	return response, nil
}
