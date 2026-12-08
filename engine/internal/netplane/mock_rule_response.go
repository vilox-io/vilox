package netplane

import "github.com/vilox-io/vilox/engine/contracts"

func responseRule(parent Rule, response contracts.NetworkMockResponse) Rule {
	return Rule{ID: parent.ID, Method: parent.Method, Action: "mock", DelayMs: parent.DelayMs,
		Status: response.Status, Headers: response.Headers, Body: response.Body, BodyBase64: response.BodyBase64,
		MessageType: response.MessageType, SchemaSources: response.SchemaSources, SchemaRoots: response.SchemaRoots,
		SchemaDescriptorBase64: response.SchemaDescriptorBase64,
		Grpc:                   response.Grpc, Trailers: response.Trailers, GrpcTrailersOnly: response.GrpcTrailersOnly}
}
