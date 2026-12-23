package otel

import (
	"context"
	"slices"

	"go.opentelemetry.io/otel/attribute"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	semconv "go.opentelemetry.io/otel/semconv/v1.21.0"
)

// errorTextKeys are the attributes in which the SDK and the instrumentation
// libraries put the text of an error or a panic.
var errorTextKeys = []attribute.Key{
	semconv.ExceptionMessageKey,
	semconv.ExceptionStacktraceKey,
	"echo.error",     // otelecho
	"status.message", // cloud.google.com/go/auth
}

// errorTextFilter exports spans without the text of errors and panics, because
// that text can quote a value (ADR-0003 decision 10). It works on export, so it
// covers every library that writes to a span. Status codes and error types stay.
type errorTextFilter struct{ sdktrace.SpanExporter }

func (f errorTextFilter) ExportSpans(ctx context.Context, spans []sdktrace.ReadOnlySpan) error {
	filtered := make([]sdktrace.ReadOnlySpan, len(spans))
	for i, s := range spans {
		filtered[i] = spanWithoutErrorText{s}
	}
	return f.SpanExporter.ExportSpans(ctx, filtered)
}

type spanWithoutErrorText struct{ sdktrace.ReadOnlySpan }

func (s spanWithoutErrorText) Status() sdktrace.Status {
	return sdktrace.Status{Code: s.ReadOnlySpan.Status().Code}
}

func (s spanWithoutErrorText) Attributes() []attribute.KeyValue {
	return withoutErrorText(s.ReadOnlySpan.Attributes())
}

func (s spanWithoutErrorText) Events() []sdktrace.Event {
	events := slices.Clone(s.ReadOnlySpan.Events())
	for i := range events {
		events[i].Attributes = withoutErrorText(events[i].Attributes)
	}
	return events
}

func withoutErrorText(attrs []attribute.KeyValue) []attribute.KeyValue {
	return slices.DeleteFunc(slices.Clone(attrs), func(kv attribute.KeyValue) bool {
		return slices.Contains(errorTextKeys, kv.Key)
	})
}
