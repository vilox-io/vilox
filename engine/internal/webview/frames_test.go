package webview

import (
	"context"
	"encoding/json"
	"testing"
)

type missingScrollReceiptPage struct {
	*protocolDouble
	sends int
}

func (p *missingScrollReceiptPage) Call(ctx context.Context, method string, params map[string]any, mutation bool) (json.RawMessage, error) {
	if params["functionDeclaration"] == frameRenderedFunction {
		return json.RawMessage(`{"result":{"value":true}}`), nil
	}
	if mutation {
		p.sends++
		return json.RawMessage(`{"result":{"type":"undefined"}}`), nil
	}
	return p.protocolDouble.Call(ctx, method, params, false)
}

func TestFrameScrollWithoutSemanticReceiptRetainsDispatchedUncertainty(t *testing.T) {
	page := &missingScrollReceiptPage{protocolDouble: &protocolDouble{}}
	sent, err := scrollFrameChain(context.Background(), []frameBoundary{{page: page, document: "document", root: "root", host: "host", url: "https://fixture.invalid/"}})
	if err == nil || !sent || page.sends != 1 {
		t.Fatal("missing scroll result was treated as not dispatched or resent", sent, err, page.sends)
	}
}
