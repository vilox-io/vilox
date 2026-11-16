package harmony

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"log/slog"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
)

type sourceCarrierKey struct{}
type sourceCarrier struct {
	device        contracts.Device
	source        contracts.PreparationRecord
	plan          providers.NetworkCapturePlan
	authorization providers.NetworkCaptureSourceCarrierAuthorization
	agent         *providers.Agent
}

// These hashes identify the actual frozen installation, not this Engine build.
// Hello still uses the one current wire shape; no frozen schema is compiled.
func sourceCarrierArtifacts(source contracts.PreparationRecord) (string, string, string, error) {
	main, test := providers.BindingString(source, "artifactSnapshot"), providers.BindingString(source, "testArtifactSnapshot")
	for _, product := range []struct{ path, hash string }{{main, providers.Parameter(source, "artifactHash")}, {test, providers.Parameter(source, "testArtifactHash")}} {
		actual, err := providers.ArtifactHash(product.path)
		if err != nil || product.hash == "" || actual != product.hash {
			return "", "", "", errors.New("HARMONY_SOURCE_CARRIER_PRODUCT_CHANGED")
		}
	}
	var schemaHash string
	for _, path := range []string{main, test} {
		archive, err := zip.OpenReader(path)
		if err != nil {
			return "", "", "", err
		}
		var raw []byte
		for _, file := range archive.File {
			if file.Name != "resources/rawfile/schema.json" {
				continue
			}
			if raw != nil || file.UncompressedSize64 > 8<<20 {
				_ = archive.Close()
				return "", "", "", errors.New("HARMONY_SOURCE_CARRIER_PRODUCT_CHANGED")
			}
			reader, readErr := file.Open()
			if readErr == nil {
				raw, readErr = io.ReadAll(io.LimitReader(reader, (8<<20)+1))
				readErr = errors.Join(readErr, reader.Close())
			}
			if readErr != nil {
				_ = archive.Close()
				return "", "", "", readErr
			}
		}
		if err := archive.Close(); err != nil {
			return "", "", "", err
		}
		if len(raw) == 0 || len(raw) > 8<<20 {
			return "", "", "", errors.New("HARMONY_SOURCE_CARRIER_PRODUCT_CHANGED")
		}
		digest := sha256.Sum256(raw)
		actual := hex.EncodeToString(digest[:])
		if schemaHash != "" && schemaHash != actual {
			return "", "", "", errors.New("HARMONY_SOURCE_CARRIER_PRODUCT_CHANGED")
		}
		schemaHash = actual
	}
	return providers.Parameter(source, "artifactHash"), providers.Parameter(source, "testArtifactHash"), schemaHash, nil
}

func (p *Provider) WithNetworkCaptureSourceCarrier(ctx context.Context, d contracts.Device, source contracts.PreparationRecord, plan providers.NetworkCapturePlan, authorization providers.NetworkCaptureSourceCarrierAuthorization, authenticated func(providers.NetworkCaptureSourceCarrierObservation) error, call func(context.Context) error) (receipt providers.NetworkCaptureSourceCarrierReceipt, resultErr error) {
	receipt.CarrierID, receipt.Closed = authorization.CarrierID, true
	if authorization.CarrierID == "" || authorization.RequestID == "" || authorization.FenceRequestID == "" ||
		authorization.Owner != plan.Owner || authorization.PlanHash != plan.PlanHash || plan.Platform != "harmony" ||
		source.PreparationID != d.PreparationID || source.DeviceID != d.DeviceID || source.State != "completed" ||
		authorization.Owner.PreparationID != source.PreparationID || authorization.SourceResourceID != source.PreparationID+":harmony_native_process" ||
		!d.Fenced || d.Presence.Status != "present" || d.SessionID == "" || d.BootIdentity == "" ||
		providers.BindingString(source, "configurationPreparationId") != source.PreparationID || authenticated == nil || call == nil {
		return receipt, errors.New("HARMONY_SOURCE_CARRIER_AUTHORITY_REQUIRED")
	}
	if err := nativeForwardBinding(d, source); err != nil {
		return receipt, err
	}
	if err := p.validateOwnedNativeSource(ctx, source, d); err != nil {
		return receipt, err
	}
	if err := confirmedNativeSourceStartup(source); err != nil {
		return receipt, err
	}
	foundSource := false
	for _, resource := range source.Resources {
		if resource.Kind != "harmony_native_process" {
			continue
		}
		if foundSource || resource.ResourceID != authorization.SourceResourceID || resource.OwnerID != source.PreparationID ||
			resource.DeviceID != d.DeviceID || resource.Status != "pending" && resource.Status != "unresolved" {
			return receipt, errors.New("HARMONY_SOURCE_CARRIER_SOURCE_CHANGED")
		}
		foundSource = true
	}
	if !foundSource {
		return receipt, errors.New("HARMONY_SOURCE_CARRIER_SOURCE_CHANGED")
	}
	sourceHash := providers.BindingString(source, "harmonyEditorSourceHash")
	if !uiTestHash.MatchString(sourceHash) {
		return receipt, errors.New("HARMONY_SOURCE_CARRIER_PRODUCT_CHANGED")
	}
	mainHash, testHash, schemaHash, err := sourceCarrierArtifacts(source)
	if err != nil {
		return receipt, err
	}
	// The original pending native_forward resource owns this tuple, including a
	// restoration. This private Agent neither registers nor takes that ownership.
	port := providers.BindingInt(source, "forwardPort")
	if err := p.restoreForwardMapping(ctx, d, port, "tcp:37191"); err != nil {
		return receipt, err
	}
	agent, err := providers.NewAgent(providers.BindingString(source, "endpoint"))
	if err != nil {
		return receipt, err
	}
	receipt.AgentCreated, receipt.Closed = true, false
	defer func() {
		closing, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		closeErr := agent.Close(closing)
		receipt.Closed = closeErr == nil
		resultErr = errors.Join(resultErr, closeErr)
	}()
	if err := p.verifyOwnedNativeSourceHello(ctx, source, d, agent); err != nil {
		attributes := []any{"deviceId", d.DeviceID, "preparationId", source.PreparationID,
			"carrierId", authorization.CarrierID, "sessionId", d.SessionID,
			"endpoint", agent.BaseURL, "causes", providers.FailureCauses(err)}
		var transport *providers.TransportError
		if errors.As(err, &transport) {
			attributes = append(attributes, "transportWritten", transport.Written)
		}
		slog.WarnContext(ctx, "Harmony owned capture source hello failed", attributes...)
		return receipt, err
	}
	observation := providers.NetworkCaptureSourceCarrierObservation{CarrierID: authorization.CarrierID,
		PreparationID: source.PreparationID, DeviceID: d.DeviceID, SessionID: d.SessionID, BootIdentity: d.BootIdentity,
		Endpoint: providers.BindingString(source, "endpoint"), ForwardPort: port, ArtifactHash: mainHash,
		TestArtifactHash: testHash, NativeSchemaHash: schemaHash, NativeSourceHash: sourceHash}
	receipt.Observation = &observation
	if err := authenticated(observation); err != nil {
		return receipt, err
	}
	scope := &sourceCarrier{device: d, source: source, plan: plan, authorization: authorization, agent: agent}
	return receipt, call(context.WithValue(ctx, sourceCarrierKey{}, scope))
}

func (p *Provider) callSourceCarrier(ctx context.Context, scope *sourceCarrier, d contracts.Device, owner contracts.NativeNetworkCaptureOwner, method string, request, result any, admit func() error) error {
	if !sameCaptureCleanupDevice(d, scope.device) || owner != scope.authorization.Owner || scope.plan.Owner != owner {
		return errors.New("HARMONY_SOURCE_CARRIER_IDENTITY_CHANGED")
	}
	switch method {
	case "fence":
		q, ok := request.(contracts.NativeNetworkCaptureSourceFenceRequest)
		if !ok || q.RequestID != scope.authorization.FenceRequestID || q.PlanHash != scope.authorization.PlanHash || q.ControllerPreparationID != scope.source.PreparationID || admit == nil {
			return errors.New("HARMONY_SOURCE_CARRIER_METHOD_DENIED")
		}
	case "status":
		q, ok := request.(contracts.NativeNetworkCaptureStatusRequest)
		if !ok || q.RequestID != scope.authorization.FenceRequestID || admit != nil {
			return errors.New("HARMONY_SOURCE_CARRIER_METHOD_DENIED")
		}
	case "events":
		if _, ok := request.(contracts.NativeNetworkCaptureEventsRequest); !ok || admit != nil {
			return errors.New("HARMONY_SOURCE_CARRIER_METHOD_DENIED")
		}
	default:
		return errors.New("HARMONY_SOURCE_CARRIER_METHOD_DENIED")
	}
	if err := p.verifyOwnedNativeSourceHello(ctx, scope.source, scope.device, scope.agent); err != nil {
		return err
	}
	if admit != nil {
		if err := admit(); err != nil {
			return err
		}
	}
	err := scope.agent.Call(ctx, "network-capture/"+method, request, result)
	return errors.Join(err, p.verifyOwnedNativeSourceHello(ctx, scope.source, scope.device, scope.agent))
}
