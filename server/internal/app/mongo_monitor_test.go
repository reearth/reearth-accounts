package app

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/event"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

func TestMongoMonitors_FailedCommandSpanHasNoServerText(t *testing.T) {
	exp := tracetest.NewInMemoryExporter()
	prev := otel.GetTracerProvider()
	otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSyncer(exp)))
	t.Cleanup(func() { otel.SetTracerProvider(prev) })

	const email = "made.up@example.test"
	const serverText = `(DuplicateKey) E11000 duplicate key error collection: test.user index: user_email dup key: { email: "` + email + `" }`
	command, err := bson.Marshal(bson.D{
		{Key: "findAndModify", Value: "user"},
		{Key: "update", Value: bson.M{"$setOnInsert": bson.M{"email": email}}},
	})
	require.NoError(t, err)

	var seenByNext string
	next := &event.CommandMonitor{Failed: func(_ context.Context, evt *event.CommandFailedEvent) { seenByNext = evt.Failure }}
	monitor := chainMongoMonitors(otelMongoMonitor(), next)

	ctx := context.Background()
	monitor.Started(ctx, &event.CommandStartedEvent{Command: command, CommandName: "findAndModify", DatabaseName: "test", RequestID: 1, ConnectionID: "localhost:27017[-1]"})
	monitor.Failed(ctx, &event.CommandFailedEvent{
		CommandFinishedEvent: event.CommandFinishedEvent{CommandName: "findAndModify", RequestID: 1, ConnectionID: "localhost:27017[-1]"},
		Failure:              serverText,
	})

	assert.Equal(t, serverText, seenByNext, "other monitors must still get the server's text")

	spans := exp.GetSpans()
	require.Len(t, spans, 1)
	assert.Equal(t, "user.findAndModify", spans[0].Name)
	assert.Equal(t, sdktrace.Status{Code: codes.Error, Description: "MongoDB command failed"}, spans[0].Status)
	assert.Empty(t, spans[0].Events)
	for _, kv := range spans[0].Attributes {
		assert.NotContains(t, kv.Value.String(), email, string(kv.Key))
	}
}
