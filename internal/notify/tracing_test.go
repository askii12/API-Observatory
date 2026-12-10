package notify

import (
	"context"
	"strings"
	"testing"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/askii12/api-observatory/internal/domain"
)

func spanAttr(span sdktrace.ReadOnlySpan, key attribute.Key) string {
	for _, kv := range span.Attributes() {
		if kv.Key == key {
			return kv.Value.Emit()
		}
	}
	return ""
}

func TestNotifierSpans(t *testing.T) {
	tests := []struct {
		name        string
		sendErr     error
		settleErr   error
		wantOutcome string
		wantStatus  codes.Code
		wantHTTP    string
	}{
		{name: "sent", wantOutcome: "sent", wantStatus: codes.Unset},
		{name: "retry", sendErr: &Error{StatusCode: 503, msg: "503"}, wantOutcome: "retry", wantStatus: codes.Unset, wantHTTP: "503"},
		{name: "given up", sendErr: &Error{StatusCode: 410, msg: "410"}, wantOutcome: "failed", wantStatus: codes.Error, wantHTTP: "410"},
		{name: "lease lost", settleErr: domain.ErrLeaseLost, wantOutcome: "sent", wantStatus: codes.Unset},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			recorder := tracetest.NewSpanRecorder()
			provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
			t.Cleanup(func() { _ = provider.Shutdown(context.Background()) })

			outbox := &fakeOutbox{
				batches: [][]domain.NotificationDelivery{{{
					ID: "n-1", Event: "opened", Attempts: 2, ChannelID: "c-1",
					ChannelURL: "https://hooks.example.com/?token=span-token", ChannelSecret: "span-secret-value",
					Incident: domain.Incident{ID: "i-1"},
				}}},
				settle: tt.settleErr,
			}
			n, _ := newTestNotifier(t, outbox, func(context.Context, domain.NotificationDelivery) error { return tt.sendErr })
			n.tracer = provider.Tracer("test")

			if _, err := n.processBatch(context.Background()); err != nil {
				t.Fatal(err)
			}

			spans := map[string]sdktrace.ReadOnlySpan{}
			for _, s := range recorder.Ended() {
				spans[s.Name()] = s
			}
			root, send := spans["deliver notification"], spans["send webhook"]
			if root == nil || send == nil {
				t.Fatalf("spans = %v", spans)
			}

			if send.Parent().SpanID() != root.SpanContext().SpanID() {
				t.Error("send webhook is not a child of deliver notification")
			}
			if root.Parent().IsValid() {
				t.Error("deliver notification is not a root span")
			}
			for key, want := range map[attribute.Key]string{
				"notification.id": "n-1", "notification.event": "opened", "notification.attempt": "3",
				"incident.id": "i-1", "channel.id": "c-1", "notification.outcome": tt.wantOutcome,
			} {
				if got := spanAttr(root, key); got != want {
					t.Errorf("%s = %q, want %q", key, got, want)
				}
			}
			if root.Status().Code != tt.wantStatus {
				t.Errorf("root status = %v, want %v", root.Status().Code, tt.wantStatus)
			}
			if got := spanAttr(send, "http.response.status_code"); got != tt.wantHTTP {
				t.Errorf("http.response.status_code = %q, want %q", got, tt.wantHTTP)
			}

			for _, s := range recorder.Ended() {
				for _, kv := range s.Attributes() {
					if v := kv.Value.Emit(); strings.Contains(v, "span-token") || strings.Contains(v, "span-secret") {
						t.Errorf("span %s attribute %s exposes the channel URL or secret", s.Name(), kv.Key)
					}
				}
			}
		})
	}
}
