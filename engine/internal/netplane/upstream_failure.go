package netplane

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"syscall"

	"dev.vilox/engine/internal/digest"
)

// Unknown error strings can contain URLs, header values or certificate data.
// Retain their hash and concrete types; only standard typed codes are exposed.
type upstreamErrorFact struct {
	Type    string `json:"type"`
	Code    string `json:"code,omitempty"`
	Number  int64  `json:"number,omitempty"`
	Timeout bool   `json:"timeout"`
	SHA256  string `json:"sha256"`
}

func upstreamErrors(err error) []upstreamErrorFact {
	if err == nil {
		return nil
	}
	fact := upstreamErrorFact{Type: fmt.Sprintf("%T", err), SHA256: digest.Hash([]byte(err.Error()))}
	switch err {
	case context.Canceled:
		fact.Code = "context_canceled"
	case context.DeadlineExceeded:
		fact.Code = "context_deadline_exceeded"
	case io.EOF:
		fact.Code = "eof"
	case io.ErrUnexpectedEOF:
		fact.Code = "unexpected_eof"
	case net.ErrClosed:
		fact.Code = "connection_closed"
	}
	if timeout, ok := err.(net.Error); ok {
		fact.Timeout = timeout.Timeout()
	}
	switch value := err.(type) {
	case syscall.Errno:
		fact.Code, fact.Number = "system_errno", int64(value)
	case tls.AlertError:
		fact.Code, fact.Number = "tls_alert", int64(value)
	case tls.RecordHeaderError:
		fact.Code = "tls_record_header_invalid"
	case *tls.CertificateVerificationError:
		fact.Code = "tls_certificate_verification_failed"
	case x509.UnknownAuthorityError:
		fact.Code = "x509_unknown_authority"
	case x509.HostnameError:
		fact.Code = "x509_hostname_mismatch"
	case x509.CertificateInvalidError:
		fact.Code, fact.Number = "x509_certificate_invalid", int64(value.Reason)
	case x509.SystemRootsError:
		fact.Code = "x509_system_roots_unavailable"
	}
	facts := []upstreamErrorFact{fact}
	if joined, ok := err.(interface{ Unwrap() []error }); ok {
		for _, cause := range joined.Unwrap() {
			facts = append(facts, upstreamErrors(cause)...)
		}
	} else if cause := errors.Unwrap(err); cause != nil {
		facts = append(facts, upstreamErrors(cause)...)
	}
	return facts
}

type upstreamStageError struct {
	Stage string              `json:"stage"`
	Error []upstreamErrorFact `json:"error"`
}

// These are observed callbacks at RoundTrip return, not producer-retirement
// proof. A transport's own retries can produce multiple connect/TLS results.
type upstreamTraceFacts struct {
	GetConn           int                  `json:"getConn"`
	ConnectStarted    int                  `json:"connectStarted"`
	ConnectCompleted  int                  `json:"connectCompleted"`
	TLSStarted        int                  `json:"tlsStarted"`
	TLSCompleted      int                  `json:"tlsCompleted"`
	GotConn           int                  `json:"gotConn"`
	ReusedConn        int                  `json:"reusedConn"`
	WroteHeaders      int                  `json:"wroteHeaders"`
	WroteRequest      int                  `json:"wroteRequest"`
	FirstResponseByte int                  `json:"firstResponseByte"`
	Errors            []upstreamStageError `json:"errors"`
}

func (trace *outgoingTrace) failureSnapshot() upstreamTraceFacts {
	trace.mu.Lock()
	defer trace.mu.Unlock()
	facts := trace.upstream
	facts.Errors = append([]upstreamStageError{}, facts.Errors...)
	return facts
}

func (record *flowCapture) upstreamFailed(err error) {
	data := map[string]any{
		"flowId": record.flow.FlowID, "sessionId": record.binding.Info.SessionID,
		"bindingId": record.binding.Info.BindingID, "deviceId": record.l.deviceID,
		"generation": record.binding.Info.Revision, "error": upstreamErrors(err),
		"trace": record.trace.failureSnapshot(), "contextError": upstreamErrors(record.ctx.Err()),
	}
	if facts := record.flow.TransportFacts; facts != nil {
		data["tunnelId"], data["nativeConnectionId"] = facts.TunnelID, facts.NativeConnectionID
		if facts.OriginalDestination != "" {
			data["originalDestination"] = facts.OriginalDestination
		}
		if facts.ApplicationEndpoint != "" {
			data["applicationEndpoint"] = facts.ApplicationEndpoint
		}
		if facts.DialDestination != "" {
			data["dialDestination"] = facts.DialDestination
		}
		if facts.DialAttemptDestination != "" {
			data["dialAttemptDestination"] = facts.DialAttemptDestination
		}
	}
	if err := record.n.DB.Append(context.Background(), record.l.workspaceID, "network.upstream_failure", record.binding.Info.BindingID, data); err != nil {
		record.publicationFailed(err)
	}
}
