package app

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/99designs/gqlgen/graphql"
	"github.com/labstack/echo/v4"
	"github.com/reearth/reearth-accounts/server/internal/adapter"
	"github.com/reearth/reearth-accounts/server/pkg/applog"
	"github.com/reearth/reearthx/log"
	"github.com/vektah/gqlparser/v2/ast"
)

const (
	internalServiceHeader = "X-Internal-Service"
	maxCallerLabelLen     = 64
	maxRequestIDLen       = 64
	maxLoggedFields       = 32
)

// requestRecord collects what inner handlers learn about a request, so the
// request logger can write one entry when the request ends.
type requestRecord struct {
	caller string

	mu            sync.Mutex
	operation     string
	operationType string
	fields        []string
	// refused is a client call the auth middleware refused without handing
	// the request on, so the final context does not carry it.
	refused *adapter.ClientCall
}

type requestRecordKey struct{}

// RequestLogger writes one entry per request with its route or GraphQL
// operation, top-level fields, status, latency, viewer and calling service
// (ADR-0003 decision 9). It never logs the query string, variables, bodies,
// IP address or user agent. It also attaches a request-scoped logger carrying
// request_id to the request context; a caller-supplied ID that is not short
// and plain is replaced with a generated one.
func RequestLogger() echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			start := time.Now()
			req := c.Request()

			reqID := log.GetReqestID(c.Response(), req)
			if !plainRequestID(reqID) {
				reqID = newRequestID()
				c.Response().Header().Set(echo.HeaderXRequestID, reqID)
			}

			rec := &requestRecord{caller: callerLabel(req.Header.Get(internalServiceHeader))}
			ctx := applog.With(req.Context(), applog.RequestID(reqID))
			ctx = context.WithValue(ctx, requestRecordKey{}, rec)
			c.SetRequest(req.WithContext(ctx))

			if err := next(c); err != nil {
				c.Error(err)
			}

			// Inner middleware replaces the request, so read the final context:
			// it carries the authenticated viewer.
			finalCtx := c.Request().Context()
			applog.Info(ctx, "request", requestFields(c, finalCtx, rec, time.Since(start))...)
			return nil
		}
	}
}

func requestFields(c echo.Context, ctx context.Context, rec *requestRecord, latency time.Duration) []applog.Field {
	route := c.Path()
	if route == "" {
		route = "unmatched"
	}
	fields := []applog.Field{
		applog.Method(c.Request().Method),
		applog.Route(route),
		applog.Status(c.Response().Status),
		applog.LatencyMS(latency),
	}

	rec.mu.Lock()
	if rec.operation != "" {
		fields = append(fields, applog.Operation(rec.operation), applog.OperationType(rec.operationType))
	}
	if len(rec.fields) > 0 {
		fields = append(fields, applog.Fields(rec.fields))
	}
	refused := rec.refused
	rec.mu.Unlock()

	if u := adapter.User(ctx); u != nil {
		fields = append(fields, applog.ViewerID(u.ID().String()))
	}
	if rec.caller != "" {
		fields = append(fields, applog.Caller(rec.caller))
	}
	if cc := adapter.ClientCallOf(ctx); cc != nil {
		fields = append(fields, cc.LogFields()...)
	} else if refused != nil {
		fields = append(fields, refused.LogFields()...)
	} else if cid := callerClientID(adapter.GetAuthInfo(ctx)); cid != "" {
		fields = append(fields, applog.CallerClientID(cid))
	}
	return fields
}

// callerLabel keeps the caller-chosen X-Internal-Service value short and
// plain, since it is a label and proves nothing about the caller.
func callerLabel(v string) string {
	if len(v) > maxCallerLabelLen {
		v = v[:maxCallerLabelLen]
	}
	return strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_', r == '.':
			return r
		}
		return -1
	}, v)
}

// plainRequestID reports whether a caller-supplied request ID is short and plain enough to log.
func plainRequestID(v string) bool {
	if v == "" || len(v) > maxRequestIDLen {
		return false
	}
	for i := 0; i < len(v); i++ {
		switch c := v[i]; {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '-', c == '_', c == '.':
		default:
			return false
		}
	}
	return true
}

func newRequestID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func recordRefusedClientCall(ctx context.Context, cc *adapter.ClientCall) {
	if rec, ok := ctx.Value(requestRecordKey{}).(*requestRecord); ok {
		rec.mu.Lock()
		rec.refused = cc
		rec.mu.Unlock()
	}
}

func callerFrom(ctx context.Context) string {
	if rec, ok := ctx.Value(requestRecordKey{}).(*requestRecord); ok {
		return rec.caller
	}
	return ""
}

// recordGraphQLOperation is a gqlgen operation middleware that tells the
// request logger which operation and top-level fields a request ran.
func recordGraphQLOperation(ctx context.Context, next graphql.OperationHandler) graphql.ResponseHandler {
	rec, _ := ctx.Value(requestRecordKey{}).(*requestRecord)
	opCtx := graphql.GetOperationContext(ctx)
	if rec != nil && opCtx != nil && opCtx.Operation != nil {
		name := opCtx.OperationName
		if name == "" {
			name = "anonymous"
		}
		fields := topLevelFields(opCtx.Operation.SelectionSet, opCtx.Doc, nil)
		rec.mu.Lock()
		rec.operation = name
		rec.operationType = string(opCtx.Operation.Operation)
		rec.fields = fields
		rec.mu.Unlock()
	}
	return next(ctx)
}

// topLevelFields lists the schema field names an operation selects at its
// root, following fragments. Aliases are not logged; they are caller-chosen.
func topLevelFields(set ast.SelectionSet, doc *ast.QueryDocument, out []string) []string {
	for _, s := range set {
		if len(out) >= maxLoggedFields {
			return out
		}
		switch sel := s.(type) {
		case *ast.Field:
			if !slices.Contains(out, sel.Name) {
				out = append(out, sel.Name)
			}
		case *ast.InlineFragment:
			out = topLevelFields(sel.SelectionSet, doc, out)
		case *ast.FragmentSpread:
			if sel.Definition != nil {
				out = topLevelFields(sel.Definition.SelectionSet, doc, out)
			} else if doc != nil {
				if def := doc.Fragments.ForName(sel.Name); def != nil {
					out = topLevelFields(def.SelectionSet, doc, out)
				}
			}
		}
	}
	return out
}
