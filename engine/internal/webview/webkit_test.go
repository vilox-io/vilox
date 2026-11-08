package webview

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"howett.net/plist"
)

type resourcesDouble struct {
	mu       sync.Mutex
	next     int
	closed   map[string]bool
	closeErr error
}

func (r *resourcesDouble) Prepare(context.Context, string, map[string]any) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.next++
	id := fmt.Sprint(r.next)
	r.closed[id] = false
	return id, nil
}
func (r *resourcesDouble) Closed(_ context.Context, id, _ string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.closed[id] = true
	return r.closeErr
}
func plistFrame(writer io.Writer, value any) error {
	body, err := plist.Marshal(value, plist.XMLFormat)
	if err != nil {
		return err
	}
	header := make([]byte, 4)
	binary.BigEndian.PutUint32(header, uint32(len(body)))
	if _, err := writer.Write(header); err != nil {
		return err
	}
	_, err = writer.Write(body)
	return err
}
func readPlist(reader io.Reader) (map[string]any, error) {
	var header [4]byte
	if _, err := io.ReadFull(reader, header[:]); err != nil {
		return nil, err
	}
	size := binary.BigEndian.Uint32(header[:])
	if size == 0 || size > maxProtocolBytes {
		return nil, fmt.Errorf("test message budget")
	}
	body := make([]byte, size)
	if _, err := io.ReadFull(reader, body); err != nil {
		return nil, err
	}
	var message map[string]any
	_, err := plist.Unmarshal(body, &message)
	return message, err
}

func inspectorDouble(bundle string, loseMutation bool, calls *atomic.Int64, commandHook ...func()) func(context.Context) (io.ReadWriteCloser, error) {
	return func(context.Context) (io.ReadWriteCloser, error) {
		client, server := net.Pipe()
		go func() {
			defer server.Close()
			rpc := func(selector string, argument map[string]any) error {
				return plistFrame(server, map[string]any{"__selector": selector, "__argument": argument})
			}
			data := func(value any) error {
				raw, _ := json.Marshal(value)
				return rpc("_rpc_applicationSentData:", map[string]any{"WIRApplicationIdentifierKey": "PID:10", "WIRMessageDataKey": raw})
			}
			for {
				message, err := readPlist(server)
				if err != nil {
					return
				}
				argument, _ := message["__argument"].(map[string]any)
				switch message["__selector"] {
				case "_rpc_reportIdentifier:":
				case "_rpc_getConnectedApplications:":
					if rpc("_rpc_reportConnectedApplicationList:", map[string]any{"WIRApplicationDictionaryKey": map[string]any{"PID:10": map[string]any{"WIRApplicationIdentifierKey": "PID:10", "WIRApplicationBundleIdentifierKey": bundle, "WIRIsApplicationActiveKey": uint64(2)}}}) != nil {
						return
					}
				case "_rpc_forwardGetListing:":
					if rpc("_rpc_applicationSentListing:", map[string]any{"WIRApplicationIdentifierKey": "PID:10", "WIRListingKey": map[string]any{"7": map[string]any{"WIRPageIdentifierKey": 7, "WIRTypeKey": "WIRTypeWebPage", "WIRURLKey": "https://fixture.invalid/", "WIRTitleKey": "fixture"}}}) != nil {
						return
					}
				case "_rpc_forwardSocketSetup:":
					if data(map[string]any{"method": "Target.targetCreated", "params": map[string]any{"targetInfo": map[string]any{"targetId": "target-page-7", "type": "page"}}}) != nil {
						return
					}
				case "_rpc_forwardSocketData:":
					calls.Add(1)
					raw, _ := argument["WIRSocketDataKey"].([]byte)
					var outer struct {
						ID     int `json:"id"`
						Params struct {
							Message  string `json:"message"`
							TargetID string `json:"targetId"`
						} `json:"params"`
					}
					if json.Unmarshal(raw, &outer) != nil || outer.Params.TargetID != "target-page-7" {
						return
					}
					var inner struct {
						ID     int    `json:"id"`
						Method string `json:"method"`
					}
					if json.Unmarshal([]byte(outer.Params.Message), &inner) != nil {
						return
					}
					for _, hook := range commandHook {
						hook()
					}
					if loseMutation {
						return
					}
					if data(map[string]any{"id": outer.ID, "result": map[string]any{}}) != nil {
						return
					}
					reply, _ := json.Marshal(map[string]any{"id": inner.ID, "result": map[string]any{"result": map[string]any{"value": "verified-value"}}})
					if data(map[string]any{"method": "Target.dispatchMessageFromTarget", "params": map[string]any{"targetId": "target-page-7", "message": string(reply)}}) != nil {
						return
					}
				default:
					return
				}
			}
		}()
		return client, nil
	}
}

func TestWebKitUsesSelectedAppPageAndSingleSendProtocol(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	resources := &resourcesDouble{closed: map[string]bool{}}
	var calls atomic.Int64
	verify := func(context.Context) (WebKitOwner, error) {
		return WebKitOwner{Native: Owner{App: "dev.vilox.demo", ProcessID: "10", Proof: "native-app-executable"}, ApplicationIdentifier: "dev.vilox.demo"}, nil
	}
	browser, err := NewWebKitBrowser(ctx, "dev.vilox.demo", inspectorDouble("dev.vilox.demo", false, &calls), verify, resources)
	if err != nil {
		t.Fatal(err)
	}
	targets, err := browser.Targets(ctx)
	if err != nil || len(targets.Targets) != 1 || targets.Targets[0].TargetID != "PID:10/7" {
		t.Fatal(targets, err)
	}
	page, err := browser.Attach(ctx, targets, targets.Targets[0].TargetID)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := page.Call(ctx, "Runtime.evaluate", map[string]any{"expression": "document"}, false)
	if err != nil {
		t.Fatal(err)
	}
	var value string
	if err := remoteValue(raw, &value); err != nil || value != "verified-value" || calls.Load() != 1 {
		t.Fatal(string(raw), err, calls.Load())
	}
	if err := page.Close(); err != nil {
		t.Fatal(err)
	}
	if len(browser.pages) != 0 {
		t.Fatal("retired inspector page retained by run browser")
	}
	if _, err := browser.Verify(ctx); err != nil {
		t.Fatal("retiring a page closed its run inspector", err)
	}
	if err := browser.Close(); err != nil {
		t.Fatal(err)
	}
	resources.mu.Lock()
	defer resources.mu.Unlock()
	for id, closed := range resources.closed {
		if !closed {
			t.Fatalf("inspector producer %s did not close", id)
		}
	}
}

func TestWebKitPinnedNativeOwnerDetectsAReconnectedSamePID(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	resources := &resourcesDouble{closed: map[string]bool{}}
	var calls atomic.Int64
	pinned := WebKitOwner{Native: Owner{App: "dev.vilox.demo", ProcessID: "10", ProcessStart: "original-process", Proof: "installed-executable"}, ApplicationIdentifier: "dev.vilox.demo"}
	browser, err := NewWebKitBrowser(ctx, pinned.Native.App, inspectorDouble(pinned.Native.App, false, &calls), func(context.Context) (WebKitOwner, error) { return pinned, nil }, resources)
	if err != nil {
		t.Fatal(err)
	}
	defer browser.Close()
	before, err := browser.Verify(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, message := range []map[string]any{
		{"__selector": "_rpc_applicationDisconnected:", "__argument": map[string]any{"WIRApplicationIdentifierKey": "PID:10"}},
		{"__selector": "_rpc_applicationConnected:", "__argument": map[string]any{"WIRApplicationIdentifierKey": "PID:10", "WIRApplicationBundleIdentifierKey": pinned.ApplicationIdentifier, "WIRIsApplicationActiveKey": uint64(2)}},
	} {
		if err := browser.wire.receive(message); err != nil {
			t.Fatal(err)
		}
	}
	after, err := browser.Verify(ctx)
	if err != nil || after.ProcessID != before.ProcessID || after.Proof == before.Proof {
		t.Fatal("same numeric PID reused the previous inspector owner", before, after, err)
	}
}

func TestInspectorClosureProofFailureCannotBeErasedByRepeatedClose(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	var calls atomic.Int64
	resources := &resourcesDouble{closed: map[string]bool{}, closeErr: errors.New("closure commit failed")}
	wire, err := openInspectorWire(ctx, "dev.vilox.demo", inspectorDouble("dev.vilox.demo", false, &calls), resources)
	if err != nil {
		t.Fatal(err)
	}
	if wire.close() == nil || wire.close() == nil {
		t.Fatal("uncommitted inspector proof became successful")
	}
}

func TestWebKitLostMutationReplyIsUnknownAndIsNotResent(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	resources := &resourcesDouble{closed: map[string]bool{}}
	var calls atomic.Int64
	browser, err := NewWebKitBrowser(ctx, "dev.vilox.demo", inspectorDouble("dev.vilox.demo", true, &calls), func(context.Context) (WebKitOwner, error) {
		return WebKitOwner{Native: Owner{App: "dev.vilox.demo", ProcessID: "10", ProcessStart: "100", Proof: "native"}, ApplicationIdentifier: "dev.vilox.demo"}, nil
	}, resources)
	if err != nil {
		t.Fatal(err)
	}
	defer browser.Close()
	inventory, err := browser.Targets(ctx)
	if err != nil {
		t.Fatal(err)
	}
	page, err := browser.Attach(ctx, inventory, "PID:10/7")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := page.Call(ctx, "Runtime.callFunctionOn", nil, true); err == nil || !WasSent(err) {
		t.Fatal("lost mutation became certain", err)
	}
	if _, err := page.Call(ctx, "Runtime.callFunctionOn", nil, true); err == nil || WasSent(err) || calls.Load() != 1 {
		t.Fatal("mutation repeated", err, calls.Load())
	}
}

func TestWebKitCannotReadCrossAppTargetsOrData(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	var calls atomic.Int64
	if browser, err := NewWebKitBrowser(ctx, "dev.vilox.demo", inspectorDouble("other.app", false, &calls), func(context.Context) (WebKitOwner, error) {
		return WebKitOwner{Native: Owner{App: "dev.vilox.demo", ProcessID: "10", ProcessStart: "100", Proof: "native"}, ApplicationIdentifier: "dev.vilox.demo"}, nil
	}, &resourcesDouble{closed: map[string]bool{}}); err == nil {
		browser.Close()
		t.Fatal("other bundle was selected by PID/name")
	}
	wire := &inspectorWire{apps: map[string]inspectorApp{}, pages: map[string]map[string]inspectorPage{}, listing: map[string]uint64{}, changed: make(chan struct{}), messages: make(chan json.RawMessage, 1), selectedApp: "PID:10"}
	raw, _ := json.Marshal(map[string]any{"method": "Target.targetCreated", "params": map[string]any{}})
	err := wire.receive(map[string]any{"__selector": "_rpc_applicationSentData:", "__argument": map[string]any{"WIRApplicationIdentifierKey": "PID:999", "WIRMessageDataKey": raw}})
	if err == nil || len(wire.messages) != 0 {
		t.Fatal("cross-App protocol data was published", err)
	}
}

func TestWebKitAdmittedMutationDrainsMatchingReplyAfterCancellation(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	resources := &resourcesDouble{closed: map[string]bool{}}
	var calls atomic.Int64
	dial := inspectorDouble("dev.vilox.demo", false, &calls, func() { cancel() })
	browser, err := NewWebKitBrowser(ctx, "dev.vilox.demo", dial, func(context.Context) (WebKitOwner, error) {
		return WebKitOwner{Native: Owner{App: "dev.vilox.demo", ProcessID: "10", Proof: "native-app-executable"}, ApplicationIdentifier: "dev.vilox.demo"}, nil
	}, resources)
	if err != nil {
		t.Fatal(err)
	}
	defer browser.Close()
	targets, err := browser.Targets(ctx)
	if err != nil {
		t.Fatal(err)
	}
	page, err := browser.Attach(ctx, targets, targets.Targets[0].TargetID)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := page.Call(ctx, "Runtime.callFunctionOn", nil, true)
	var value string
	if err != nil || remoteValue(raw, &value) != nil || value != "verified-value" || calls.Load() != 1 {
		t.Fatal("actual WebKit completion lost", string(raw), err, calls.Load())
	}
	if _, err := page.Call(ctx, "Runtime.callFunctionOn", nil, true); err == nil || WasSent(err) || calls.Load() != 1 {
		t.Fatal("cancelled caller admitted another WebKit mutation", err, calls.Load())
	}
}

type inspectorFlushDouble struct {
	bytes.Buffer
	flushes int
	failure error
}

func (*inspectorFlushDouble) Close() error { return nil }
func (c *inspectorFlushDouble) FlushMessage() error {
	c.flushes++
	return c.failure
}

func TestInspectorSendCompletesThePlatformMessageBoundary(t *testing.T) {
	failure := errors.New("controlled service flush failure")
	for _, flushErr := range []error{nil, failure} {
		connection := &inspectorFlushDouble{failure: flushErr}
		wire := &inspectorWire{conn: connection, identifier: "connection"}
		err := wire.send("_rpc_forwardSocketData:", map[string]any{"WIRSocketDataKey": []byte(`{"id":1,"method":"Runtime.evaluate"}`)})
		if !errors.Is(err, flushErr) || connection.flushes != 1 {
			t.Fatal("message completion was skipped or its failure swallowed", err, connection.flushes)
		}
		stream := bytes.NewReader(connection.Bytes())
		message, err := readPlist(stream)
		if err != nil || message["__selector"] != "_rpc_forwardSocketData:" || stream.Len() != 0 {
			t.Fatal("one send dispatched more than the original inspector command", err, stream.Len())
		}
	}
}
