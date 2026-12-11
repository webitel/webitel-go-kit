// Code generated from semantic convention specification. DO NOT EDIT.

// Copyright (c) 2026 Webitel
// SPDX-License-Identifier: MIT

// Package grpcconv provides types and functionality for OpenTelemetry semantic
// conventions in the "webitel.grpc" namespace.
package grpcconv

import "go.opentelemetry.io/otel/attribute"

// ResolverUpdatedEvent is the "webitel.grpc.resolver.updated" event. This event
// represents a change of the endpoints a gRPC client resolved from service
// discovery.
type ResolverUpdatedEvent struct {
	attrs []attribute.KeyValue
}

// NewResolverUpdatedEvent returns a new ResolverUpdatedEvent.
//
// servicePeerName is the "service.peer.name" attribute. The name of the service
// the client resolves.
//
// resolverEndpointCount is the "webitel.grpc.resolver.endpoint.count" attribute.
// The number of endpoints in a resolver update.
func NewResolverUpdatedEvent(
	servicePeerName string,
	resolverEndpointCount int,
) ResolverUpdatedEvent {
	attrs := make([]attribute.KeyValue, 0, 2)
	attrs = append(attrs, attribute.String("service.peer.name", servicePeerName))
	attrs = append(attrs, attribute.Int("webitel.grpc.resolver.endpoint.count", resolverEndpointCount))
	return ResolverUpdatedEvent{attrs: attrs}
}

// EventName returns the semantic convention name of the event.
func (ResolverUpdatedEvent) EventName() string {
	return "webitel.grpc.resolver.updated"
}

// Attributes returns the attributes of the event.
func (e ResolverUpdatedEvent) Attributes() []attribute.KeyValue {
	return e.attrs
}
