package domain

import (
	"testing"
	"time"
)

func TestNotificationRetryDelay(t *testing.T) {
	want := []time.Duration{
		30 * time.Second, time.Minute, 5 * time.Minute, 15 * time.Minute,
		time.Hour, time.Hour, time.Hour, time.Hour, time.Hour,
	}

	var total time.Duration
	for i, wantDelay := range want {
		attempts := i + 1
		delay, ok := NotificationRetryDelay(attempts)
		if !ok || delay != wantDelay {
			t.Errorf("after %d attempts: delay = %v, %v; want %v, true", attempts, delay, ok, wantDelay)
		}
		total += delay
	}

	if _, ok := NotificationRetryDelay(MaxNotificationAttempts); ok {
		t.Errorf("after %d attempts a retry is still offered", MaxNotificationAttempts)
	}
	if _, ok := NotificationRetryDelay(0); ok {
		t.Error("a retry is offered before any attempt")
	}
	if total < 5*time.Hour || total > 6*time.Hour {
		t.Errorf("retries span %v, want 5–6 hours (ADR-0004 schedule)", total)
	}
}

func TestPermanentDeliveryFailure(t *testing.T) {
	for status, want := range map[int]bool{
		200: false, 301: false, 400: true, 401: true, 404: true, 410: true,
		408: false, 429: false, 499: true, 500: false, 503: false,
	} {
		if got := PermanentDeliveryFailure(status); got != want {
			t.Errorf("PermanentDeliveryFailure(%d) = %v, want %v", status, got, want)
		}
	}
}
