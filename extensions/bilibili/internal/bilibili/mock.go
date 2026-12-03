package bilibili

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"strconv"

	"dev.vilox/engine/internal/contracts"
)

// ErrorMock produces the public generic Mock response shape without applying a
// rule or changing network state. The outer rich status agrees with grpc-status;
// its Any detail retains the original business code, including negative codes.
func (p *Protocol) ErrorMock(code int32) (contracts.NetworkMockResponse, error) {
	if code == 0 {
		return contracts.NetworkMockResponse{}, errors.New("BILIBILI_NONZERO_ERROR_CODE_REQUIRED")
	}
	status := 2
	switch code {
	case -509:
		status = 8
	case -503:
		status = 14
	}
	message := strconv.FormatInt(int64(code), 10)
	value, err := json.Marshal(map[string]any{
		"code": status, "message": message,
		"details": []any{map[string]any{
			"@type": "type.googleapis.com/bilibili.rpc.Status", "code": code, "message": message,
		}},
	})
	if err != nil {
		return contracts.NetworkMockResponse{}, err
	}
	details, err := p.Encode("bilibili.rpc.Status", value)
	if err != nil {
		return contracts.NetworkMockResponse{}, err
	}
	trailersOnly := true
	return contracts.NetworkMockResponse{
		Status: 200, Grpc: true, GrpcTrailersOnly: &trailersOnly,
		Headers: map[string][]string{
			"content-type": {"application/grpc"}, "bili-status-code": {message},
		},
		Trailers: map[string][]string{
			"grpc-status": {strconv.Itoa(status)}, "grpc-message": {message},
			"grpc-status-details-bin": {base64.StdEncoding.EncodeToString(details)},
		},
	}, nil
}
