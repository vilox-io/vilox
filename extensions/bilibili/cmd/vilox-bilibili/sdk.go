package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"

	"dev.vilox/engine/extensions/bilibili/internal/bilibili/appsdk"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/extensions"
)

// serveSDK accepts only the authorized loopback route supplied by Engine.
func serveSDK(life context.Context, input io.Reader, output io.Writer) error {
	scanner := bufio.NewScanner(input)
	scanner.Buffer(make([]byte, 4096), contracts.RPCRequestBytes+1)
	encoder := json.NewEncoder(output)
	var client *appsdk.Client
	var session string
	var sessionManifestHash string
	var discovery appsdk.Discovery
	var paired bool
	defer func() {
		if client != nil {
			client.Close()
		}
	}()
	emit := func(response extensions.BridgeResponse) error {
		data, err := json.Marshal(response)
		if err != nil || len(data)+1 > contracts.RPCResponseBytes {
			return errors.New("APP_SDK_OUTPUT_TOO_LARGE")
		}
		return encoder.Encode(response)
	}
	for scanner.Scan() {
		var request extensions.BridgeRequest
		if err := parse(scanner.Bytes(), &request); err != nil {
			return err
		}
		if request.RequestID == "" {
			return errors.New("APP_SDK_REQUEST_ID_REQUIRED")
		}
		response := extensions.BridgeResponse{RequestID: request.RequestID, SessionID: session, Settlement: "not_dispatched"}
		fail := func(code string) { response.Error = &extensions.BridgeFailure{Code: code, Message: code} }
		ctx, cancel := context.WithCancel(life)
		if request.DeadlineAt != nil {
			cancel()
			ctx, cancel = context.WithDeadline(life, *request.DeadlineAt)
		}
		switch request.Operation {
		case "connect":
			if client != nil {
				fail("APP_SDK_SESSION_ALREADY_CONNECTED")
				break
			}
			var err error
			sessionManifestHash, err = sdkManifestHash()
			if err != nil {
				fail(err.Error())
				break
			}
			switch request.Mode {
			case "dial":
				client, err = appsdk.Dial(ctx, request.Address)
				if err == nil {
					var result appsdk.Invocation
					discovery, result = client.Discover(ctx, request.RequestID)
					if result.Error != nil {
						err = errors.New(result.Error.Code)
					}
				}
				paired = true
				if err == nil && request.ExpectedSDKDeviceID != "" && request.ExpectedSDKDeviceID != discovery.DeviceID {
					err = errors.New("APP_SDK_REGISTRATION_IDENTITY_MISMATCH")
				}
			case "accept":
				host, _, splitErr := net.SplitHostPort(request.Address)
				if splitErr != nil || net.ParseIP(host) == nil || !net.ParseIP(host).IsLoopback() {
					err = errors.New("APP_SDK_LOOPBACK_ROUTE_REQUIRED")
					break
				}
				var listener net.Listener
				listener, err = (&net.ListenConfig{}).Listen(ctx, "tcp", request.Address)
				if err != nil {
					err = errors.New("APP_SDK_ROUTE_LISTEN_FAILED")
					break
				}
				if emit(extensions.BridgeResponse{RequestID: request.RequestID, State: "listening", Address: listener.Addr().String()}) != nil {
					listener.Close()
					cancel()
					return errors.New("APP_SDK_OUTPUT_FAILED")
				}
				stop := context.AfterFunc(ctx, func() { listener.Close() })
				var connection net.Conn
				connection, err = listener.Accept()
				stop()
				listener.Close()
				if err == nil {
					client = appsdk.NewClient(connection)
					discovery, err = client.AcceptRegister(ctx, request.ExpectedSDKDeviceID)
				} else {
					err = errors.New("APP_SDK_ROUTE_ACCEPT_UNAVAILABLE")
				}
				paired = request.ExpectedSDKDeviceID != ""
			default:
				err = errors.New("APP_SDK_CONNECTION_MODE_INVALID")
			}
			if err != nil {
				if client != nil {
					client.Close()
					client = nil
				}
				fail(err.Error())
				break
			}
			var id [16]byte
			if _, err = rand.Read(id[:]); err != nil {
				client.Close()
				client = nil
				fail("APP_SDK_SESSION_ID_UNAVAILABLE")
				break
			}
			session = hex.EncodeToString(id[:])
			response.SessionID = session
			fillDiscovery(&response, discovery, paired)
			response.Identity["manifestHash"] = sessionManifestHash
		case "discover":
			if client == nil || request.SessionID != session {
				fail("APP_SDK_SESSION_NOT_CONNECTED")
				break
			}
			fillDiscovery(&response, discovery, paired)
			response.Identity["manifestHash"] = sessionManifestHash
		case "call", "lookup":
			response.SessionID = request.SessionID
			if request.Operation == "lookup" || client == nil || request.SessionID != session {
				response.Settlement, response.Dispatched = "unknown", true
			}
			if request.Operation == "lookup" {
				if request.ExpectedSDKDeviceID == "" {
					fail("APP_SDK_EXPECTED_DEVICE_ID_REQUIRED")
					break
				}
			}
			if request.SessionID == "" || request.Tool == "" {
				fail("APP_SDK_RECEIPT_IDENTITY_MISMATCH")
				break
			}
			var params map[string]any
			decoder := json.NewDecoder(bytes.NewReader(request.Params))
			decoder.UseNumber()
			if decoder.Decode(&params) != nil || params == nil || decoder.Decode(new(any)) != io.EOF {
				fail("APP_SDK_PARAMETERS_INVALID")
				break
			}
			manifestHash, err := sdkManifestHash()
			if err != nil {
				fail(err.Error())
				break
			}
			deviceID := request.ExpectedSDKDeviceID
			if request.Operation == "call" && request.SessionID == session {
				deviceID = discovery.DeviceID
				response.Identity = map[string]any{"deviceId": deviceID, "manifestHash": manifestHash}
				if manifestHash != sessionManifestHash || request.ExpectedSDKDeviceID != "" && request.ExpectedSDKDeviceID != deviceID {
					fail("APP_SDK_RECEIPT_IDENTITY_MISMATCH")
					break
				}
			}
			if deviceID == "" {
				fail("APP_SDK_SESSION_NOT_CONNECTED")
				break
			}
			journal, err := newSDKReceiptJournal(request, params, manifestHash, deviceID)
			if err != nil {
				fail(err.Error())
				break
			}
			if request.Operation == "lookup" || client == nil || request.SessionID != session {
				response, err = journal.lookup()
				if err != nil {
					fail(err.Error())
				}
				break
			}
			admission, saved, err := journal.admit()
			if saved != nil {
				response = *saved
			}
			if err != nil {
				fail(err.Error())
				break
			}
			if saved != nil {
				break
			}
			result := client.Invoke(ctx, request.RequestID, request.Tool, params)
			response.Settlement, response.Dispatched, response.Result = result.Settlement, result.Dispatched, result.Result
			if result.Error != nil {
				response.Error = &extensions.BridgeFailure{Code: result.Error.Code, Message: result.Error.Message, RPCCode: result.Error.RPCCode}
			}
			if result.Settlement == "unknown" {
				client.Close()
				client = nil
				response.State = "closed"
			}
			if err := admission.complete(response); err != nil {
				response = journal.unknown(deviceID)
			}
			admission.close()
		case "close":
			if client == nil || request.SessionID != session {
				fail("APP_SDK_SESSION_NOT_CONNECTED")
				break
			}
			client.Close()
			client = nil
			response.State = "closed"
		default:
			fail("APP_SDK_OPERATION_INVALID")
		}
		cancel()
		if err := emit(response); err != nil {
			return err
		}
	}
	return scanner.Err()
}
func fillDiscovery(response *extensions.BridgeResponse, discovery appsdk.Discovery, paired bool) {
	response.State = "connected"
	if !paired {
		response.State = "unpaired"
	}
	response.Identity = map[string]any{"deviceId": discovery.DeviceID, "deviceName": discovery.DeviceName, "platform": discovery.Platform, "appVersion": discovery.AppVersion}
	response.Tools = make([]extensions.DeviceTool, 0, len(discovery.Tools))
	for _, tool := range discovery.Tools {
		var schema map[string]any
		decoder := json.NewDecoder(bytes.NewReader(tool.Parameters))
		decoder.UseNumber()
		_ = decoder.Decode(&schema)
		response.Tools = append(response.Tools, extensions.DeviceTool{ID: tool.ID, Title: tool.Title, Description: tool.Description, Parameters: schema, Effect: tool.Effect})
	}
}
