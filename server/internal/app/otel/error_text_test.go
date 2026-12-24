package otel

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/exaring/otelpgx"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/labstack/echo/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/contrib/instrumentation/google.golang.org/grpc/otelgrpc"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	otelcodes "go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
	collector "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	commonpb "go.opentelemetry.io/proto/otlp/common/v1"
	tracepb "go.opentelemetry.io/proto/otlp/trace/v1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/emptypb"
)

const quotedValue = "made.up@example.test"

type fakeCollector struct {
	collector.UnimplementedTraceServiceServer
	mu    sync.Mutex
	spans []*tracepb.Span
}

func (c *fakeCollector) Export(_ context.Context, req *collector.ExportTraceServiceRequest) (*collector.ExportTraceServiceResponse, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, rs := range req.ResourceSpans {
		for _, ss := range rs.ScopeSpans {
			c.spans = append(c.spans, ss.Spans...)
		}
	}
	return &collector.ExportTraceServiceResponse{}, nil
}

func serveGRPC(t *testing.T, srv *grpc.Server) string {
	t.Helper()
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	go func() { _ = srv.Serve(lis) }()
	t.Cleanup(srv.Stop)
	return lis.Addr().String()
}

// exportedSpans runs record under the provider the server uses and returns the
// spans that reach the collector.
func exportedSpans(t *testing.T, record func(ctx context.Context)) map[string]*tracepb.Span {
	t.Helper()
	prevProvider, prevPropagator := otel.GetTracerProvider(), otel.GetTextMapPropagator()
	t.Cleanup(func() {
		otel.SetTracerProvider(prevProvider)
		otel.SetTextMapPropagator(prevPropagator)
	})

	c := &fakeCollector{}
	srv := grpc.NewServer()
	collector.RegisterTraceServiceServer(srv, c)

	ctx := context.Background()
	tp, err := InitTracer(ctx, &Config{
		Enabled:            true,
		Endpoint:           serveGRPC(t, srv),
		ExporterType:       ExporterTypeOTLP,
		Insecure:           true,
		MaxExportBatchSize: 512,
		BatchTimeout:       time.Second,
		MaxQueueSize:       2048,
		SamplingRatio:      1,
		ServiceName:        OtelAccountsServiceName,
	})
	require.NoError(t, err)
	record(ctx)
	require.NoError(t, tp.Shutdown(ctx))

	c.mu.Lock()
	defer c.mu.Unlock()
	spans := map[string]*tracepb.Span{}
	for _, s := range c.spans {
		spans[s.Name] = s
	}
	return spans
}

func attrsOf(s interface{ GetAttributes() []*commonpb.KeyValue }) map[string]string {
	attrs := map[string]string{}
	for _, kv := range s.GetAttributes() {
		attrs[kv.Key] = kv.Value.GetStringValue()
	}
	return attrs
}

func TestInitTracer_ExportsNoErrorText(t *testing.T) {
	errQuoting := errors.New("no account for " + quotedValue)

	tests := []struct {
		name          string
		record        func(t *testing.T, ctx context.Context)
		span          string
		wantStatus    tracepb.Status_StatusCode
		wantAttrs     map[string]string
		wantException string
	}{
		{
			name: "panic value",
			record: func(t *testing.T, ctx context.Context) {
				assert.PanicsWithError(t, errQuoting.Error(), func() {
					_, span := otel.Tracer("test").Start(ctx, "op")
					defer span.End(trace.WithStackTrace(true))
					panic(errQuoting)
				})
			},
			span:          "op",
			wantException: "*errors.errorString",
		},
		{
			name: "RecordError",
			record: func(_ *testing.T, ctx context.Context) {
				_, span := otel.Tracer("test").Start(ctx, "op")
				span.SetAttributes(attribute.String("kept", "value"))
				span.RecordError(errQuoting, trace.WithStackTrace(true))
				span.End()
			},
			span:          "op",
			wantAttrs:     map[string]string{"kept": "value"},
			wantException: "*errors.errorString",
		},
		{
			name: "status message attribute",
			record: func(_ *testing.T, ctx context.Context) {
				_, span := otel.Tracer("test").Start(ctx, "op")
				span.SetAttributes(attribute.String("status.message", errQuoting.Error()), attribute.String("kept", "value"))
				span.End()
			},
			span:      "op",
			wantAttrs: map[string]string{"kept": "value"},
		},
		{
			name: "SetStatus",
			record: func(_ *testing.T, ctx context.Context) {
				_, span := otel.Tracer("test").Start(ctx, "op")
				span.SetStatus(otelcodes.Error, errQuoting.Error())
				span.End()
			},
			span:       "op",
			wantStatus: tracepb.Status_STATUS_CODE_ERROR,
		},
		{
			name: "PostgreSQL error",
			record: func(_ *testing.T, ctx context.Context) {
				tracer := otelpgx.NewTracer()
				ctx, parent := otel.Tracer("test").Start(ctx, "request")
				defer parent.End()
				ctx = tracer.TraceQueryStart(ctx, nil, pgx.TraceQueryStartData{SQL: "SELECT 1"})
				tracer.TraceQueryEnd(ctx, nil, pgx.TraceQueryEndData{Err: &pgconn.PgError{
					Severity: "ERROR", Code: "22P02", Message: "invalid input syntax: " + quotedValue,
				}})
			},
			span:          "SELECT",
			wantStatus:    tracepb.Status_STATUS_CODE_ERROR,
			wantAttrs:     map[string]string{"pgx.sql_state": "22P02"},
			wantException: "*pgconn.PgError",
		},
		{
			name: "gRPC error",
			record: func(t *testing.T, ctx context.Context) {
				addr := serveGRPC(t, grpc.NewServer(grpc.UnknownServiceHandler(func(_ any, stream grpc.ServerStream) error {
					// If the call ends before the client has sent its message,
					// grpc-go reports success to the client's stats handler.
					if err := stream.RecvMsg(&emptypb.Empty{}); err != nil {
						return err
					}
					return status.Error(codes.InvalidArgument, errQuoting.Error())
				})))
				conn, err := grpc.NewClient(addr,
					grpc.WithTransportCredentials(insecure.NewCredentials()),
					grpc.WithStatsHandler(otelgrpc.NewClientHandler()))
				require.NoError(t, err)
				defer func() { _ = conn.Close() }()
				err = conn.Invoke(ctx, "/test.Service/Check", &emptypb.Empty{}, &emptypb.Empty{})
				assert.Equal(t, codes.InvalidArgument, status.Code(err))
			},
			span:       "test.Service/Check",
			wantStatus: tracepb.Status_STATUS_CODE_ERROR,
			wantAttrs:  map[string]string{"rpc.response.status_code": "INVALID_ARGUMENT"},
		},
		{
			name: "HTTP handler error",
			record: func(t *testing.T, _ context.Context) {
				e := echo.New()
				e.Use(Middleware("test"))
				e.GET("/fail", func(echo.Context) error { return errQuoting })
				rec := httptest.NewRecorder()
				e.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/fail", nil))
				assert.Equal(t, http.StatusInternalServerError, rec.Code)
			},
			span:       "GET /fail",
			wantStatus: tracepb.Status_STATUS_CODE_ERROR,
			wantAttrs:  map[string]string{"http.route": "/fail"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			spans := exportedSpans(t, func(ctx context.Context) { tt.record(t, ctx) })
			span := spans[tt.span]
			require.NotNil(t, span, "exported spans: %v", spans)

			assert.NotContains(t, span.String(), quotedValue)
			assert.Equal(t, tt.wantStatus, span.GetStatus().GetCode())
			assert.Subset(t, attrsOf(span), tt.wantAttrs)

			if tt.wantException == "" {
				assert.Empty(t, span.Events)
				return
			}
			require.Len(t, span.Events, 1)
			assert.Equal(t, "exception", span.Events[0].Name)
			exception := attrsOf(span.Events[0])
			assert.Equal(t, tt.wantException, exception["exception.type"])
			assert.NotContains(t, exception, "exception.message")
		})
	}
}
