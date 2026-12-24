package otel

import (
	"context"
	"slices"
	"strings"

	"github.com/labstack/echo/v4"
	"go.opentelemetry.io/contrib/instrumentation/github.com/labstack/echo/otelecho" //nolint:staticcheck // the replacement (labstack/echo-opentelemetry) targets echo v5; switch with the echo v5 migration
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	semconv "go.opentelemetry.io/otel/semconv/v1.26.0"
	"go.opentelemetry.io/otel/trace"
)

var skipPaths = []string{"/"}

var clientAttributes = []attribute.Key{
	semconv.ClientAddressKey,
	semconv.NetworkPeerAddressKey,
	semconv.NetworkPeerPortKey,
	semconv.UserAgentOriginalKey,
}

func openTelemetrySkipper(c echo.Context) bool {
	// Match against the actual request URL because c.Path() returns the matched
	// route pattern — unregistered paths (e.g. health checks to "/") return empty.
	if slices.Contains(skipPaths, c.Request().URL.Path) {
		return true
	}

	ua := c.Request().UserAgent()
	return strings.Contains(ua, "GoogleStackdriverMonitoring")
}

// Middleware returns an Echo middleware that adds OpenTelemetry tracing
func Middleware(serviceName string) echo.MiddlewareFunc {
	tracing := otelecho.Middleware(serviceName,
		otelecho.WithSkipper(openTelemetrySkipper),
		otelecho.WithTracerProvider(clientlessProvider{otel.GetTracerProvider()}),
	)
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return tracing(routePath(next))
	}
}

// routePath overwrites the url.path that otelecho reads from the request with
// the route template, since a path parameter can be an auth subject.
func routePath(next echo.HandlerFunc) echo.HandlerFunc {
	return func(c echo.Context) error {
		trace.SpanFromContext(c.Request().Context()).SetAttributes(semconv.URLPath(c.Path()))
		return next(c)
	}
}

// clientlessProvider starts otelecho's spans without the client's address and
// user agent. otelecho always sets them and has no option to leave them out.
type clientlessProvider struct{ trace.TracerProvider }

func (p clientlessProvider) Tracer(name string, opts ...trace.TracerOption) trace.Tracer {
	return clientlessTracer{p.TracerProvider.Tracer(name, opts...)}
}

type clientlessTracer struct{ trace.Tracer }

// Start passes on only the span kind and attributes, the options otelecho uses.
func (t clientlessTracer) Start(ctx context.Context, name string, opts ...trace.SpanStartOption) (context.Context, trace.Span) {
	cfg := trace.NewSpanStartConfig(opts...)
	attrs := slices.DeleteFunc(cfg.Attributes(), func(kv attribute.KeyValue) bool {
		return slices.Contains(clientAttributes, kv.Key)
	})
	return t.Tracer.Start(ctx, name, trace.WithSpanKind(cfg.SpanKind()), trace.WithAttributes(attrs...))
}
