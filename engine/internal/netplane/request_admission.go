package netplane

import (
	"context"
	"errors"
	"net/http"
	"sync"

	"dev.vilox/engine/internal/store"
)

var (
	errRequestAdmissionInvalid       = errors.New("NETWORK_REQUEST_ADMISSION_INVALID")
	errRequestAdmissionMismatch      = errors.New("NETWORK_REQUEST_ADMISSION_MISMATCH")
	errRequestPublicationUncommitted = errors.New("NETWORK_REQUEST_INITIAL_PUBLICATION_NOT_COMMITTED")
)

type requestAdmissionKey struct{}

// The parser owns domain and ordinal. Admission allocates the existing FlowID,
// but cannot select a binding or claim a durable publication.
type requestAdmissionTicket struct {
	http2ResolutionCommitted func()
	http2Resolution          func() (*http2AdmissionResolution, func(), error)
	admission                store.NetworkRequestAdmission
	done                     chan struct{}
	mu                       sync.Mutex
	settled                  bool
	result                   requestAdmissionResult
}

type requestAdmissionResult struct {
	Admission           store.NetworkRequestAdmission
	Source              store.NetworkFlowSource
	FirstPublicationSeq int64
	Err                 error
}

func admitRequestPublication(r *http.Request, domainID string, ordinal uint64) *http.Request {
	if previous := requestPublicationAdmission(r); previous != nil {
		facts := previous.facts()
		if facts.DomainID == domainID && facts.Ordinal == ordinal {
			return r
		}
		// A conflicting handoff cannot relabel an existing ticket. The returned
		// request carries its original identity and an explicit failed admission;
		// any already proven original commit remains an immutable fact.
		previous.fail(errRequestAdmissionMismatch)
		failed := &requestAdmissionTicket{admission: facts, done: make(chan struct{})}
		failed.fail(errRequestAdmissionMismatch)
		return r.WithContext(context.WithValue(r.Context(), requestAdmissionKey{}, failed))
	}
	ticket := &requestAdmissionTicket{
		admission: store.NetworkRequestAdmission{FlowID: store.ID("flow"), DomainID: domainID, Ordinal: ordinal},
		done:      make(chan struct{}),
	}
	if domainID == "" || ordinal == 0 {
		ticket.fail(errRequestAdmissionInvalid)
	}
	return r.WithContext(context.WithValue(r.Context(), requestAdmissionKey{}, ticket))
}

func requestPublicationAdmission(r *http.Request) *requestAdmissionTicket {
	ticket, _ := r.Context().Value(requestAdmissionKey{}).(*requestAdmissionTicket)
	return ticket
}

func (t *requestAdmissionTicket) facts() store.NetworkRequestAdmission { return t.admission }

func (t *requestAdmissionTicket) snapshot() (requestAdmissionResult, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	result := t.result
	// Do not let a consumer of the value snapshot mutate the source fact held
	// by the original publisher through its optional pointer.
	if admission := result.Source.Admission; admission != nil {
		copy := *admission
		result.Source.Admission = &copy
	}
	return result, t.settled
}

// Canceling a waiter never cancels or settles the original request publisher.
func (t *requestAdmissionTicket) wait(ctx context.Context) (requestAdmissionResult, error) {
	select {
	case <-t.done:
		result, _ := t.snapshot()
		return result, result.Err
	case <-ctx.Done():
		result, _ := t.snapshot()
		return result, ctx.Err()
	}
}

func (t *requestAdmissionTicket) settle(result requestAdmissionResult) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.settled {
		t.result, t.settled = result, true
		close(t.done)
	}
	return t.result.Err
}

func (t *requestAdmissionTicket) fail(err error) error {
	return t.settle(requestAdmissionResult{Admission: t.admission, Err: err})
}

func (t *requestAdmissionTicket) committed(receipt store.NetworkFlowStartReceipt, source store.NetworkFlowSource) error {
	if receipt.Flow.FlowID != t.admission.FlowID || source.FlowID != t.admission.FlowID ||
		source.BindingID != receipt.Flow.BindingID || source.Admission == nil || *source.Admission != t.admission {
		t.fail(errRequestAdmissionMismatch)
		return errRequestAdmissionMismatch
	}
	if t.http2ResolutionCommitted != nil {
		t.http2ResolutionCommitted()
		t.http2ResolutionCommitted = nil
	}
	return t.settle(requestAdmissionResult{Admission: t.admission, Source: source, FirstPublicationSeq: receipt.FirstPublicationSeq})
}
