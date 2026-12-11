// Code generated from semantic convention specification. DO NOT EDIT.

// Copyright (c) 2026 Webitel
// SPDX-License-Identifier: MIT

// Package transportconv provides types and functionality for OpenTelemetry semantic
// conventions in the "webitel.transport" namespace.
package transportconv

import "go.opentelemetry.io/otel/attribute"

// ErrorTypeAttr is a value of the "error.type" attribute. Describes a class of
// error the operation ended with.
type ErrorTypeAttr string

var (
	// ErrorTypeOther is a fallback error value to be used when the instrumentation
	// doesn't define a custom value.
	ErrorTypeOther ErrorTypeAttr = "_OTHER"
)

// ProxyReloadFailedEvent is the "webitel.transport.proxy.reload.failed" event.
// This event represents a failed reread of the proxy settings file of a client.
type ProxyReloadFailedEvent struct {
	attrs []attribute.KeyValue
}

// NewProxyReloadFailedEvent returns a new ProxyReloadFailedEvent.
//
// errorType is the "error.type" attribute. Describes a class of error the
// operation ended with.
//
// filePath is the "file.path" attribute. The path of the proxy settings file.
func NewProxyReloadFailedEvent(
	errorType ErrorTypeAttr,
	filePath string,
) ProxyReloadFailedEvent {
	attrs := make([]attribute.KeyValue, 0, 2)
	attrs = append(attrs, attribute.String("error.type", string(errorType)))
	attrs = append(attrs, attribute.String("file.path", filePath))
	return ProxyReloadFailedEvent{attrs: attrs}
}

// EventName returns the semantic convention name of the event.
func (ProxyReloadFailedEvent) EventName() string {
	return "webitel.transport.proxy.reload.failed"
}

// Attributes returns the attributes of the event.
func (e ProxyReloadFailedEvent) Attributes() []attribute.KeyValue {
	return e.attrs
}

// ProxyUpdatedEvent is the "webitel.transport.proxy.updated" event. This event
// represents changed proxy settings that a client read from its proxy settings
// file and applied.
type ProxyUpdatedEvent struct {
	attrs []attribute.KeyValue
}

// NewProxyUpdatedEvent returns a new ProxyUpdatedEvent.
//
// filePath is the "file.path" attribute. The path of the proxy settings file.
func NewProxyUpdatedEvent(
	filePath string,
) ProxyUpdatedEvent {
	attrs := make([]attribute.KeyValue, 0, 1)
	attrs = append(attrs, attribute.String("file.path", filePath))
	return ProxyUpdatedEvent{attrs: attrs}
}

// EventName returns the semantic convention name of the event.
func (ProxyUpdatedEvent) EventName() string {
	return "webitel.transport.proxy.updated"
}

// Attributes returns the attributes of the event.
func (e ProxyUpdatedEvent) Attributes() []attribute.KeyValue {
	return e.attrs
}

// TLSReloadFailedEvent is the "webitel.transport.tls.reload.failed" event. This
// event represents a failed reload of a TLS certificate, private key or CA file
// of a gRPC or HTTP server or client.
type TLSReloadFailedEvent struct {
	attrs []attribute.KeyValue
}

// NewTLSReloadFailedEvent returns a new TLSReloadFailedEvent.
//
// errorType is the "error.type" attribute. Describes a class of error the
// operation ended with.
//
// filePath is the "file.path" attribute. The path of the file that could not be
// loaded.
func NewTLSReloadFailedEvent(
	errorType ErrorTypeAttr,
	filePath string,
) TLSReloadFailedEvent {
	attrs := make([]attribute.KeyValue, 0, 2)
	attrs = append(attrs, attribute.String("error.type", string(errorType)))
	attrs = append(attrs, attribute.String("file.path", filePath))
	return TLSReloadFailedEvent{attrs: attrs}
}

// EventName returns the semantic convention name of the event.
func (TLSReloadFailedEvent) EventName() string {
	return "webitel.transport.tls.reload.failed"
}

// Attributes returns the attributes of the event.
func (e TLSReloadFailedEvent) Attributes() []attribute.KeyValue {
	return e.attrs
}
