package worker

import (
	"context"
	"errors"
	"testing"

	"github.com/askii12/api-observatory/internal/domain"
)

type fakeProbeEngine struct {
	checkFn func(
		ctx context.Context,
		monitor domain.Monitor,
	) domain.ProbeResult
}

func (f *fakeProbeEngine) Check(
	ctx context.Context,
	monitor domain.Monitor,
) domain.ProbeResult {
	return f.checkFn(ctx, monitor)
}

type fakeProbeResultRepository struct {
	createFn func(
		ctx context.Context,
		result domain.ProbeResult,
	) error

	// change is returned by Record when createFn succeeds.
	change domain.IncidentChange
}

func (f *fakeProbeResultRepository) Record(
	ctx context.Context,
	result domain.ProbeResult,
) (domain.IncidentChange, error) {
	if err := f.createFn(ctx, result); err != nil {
		return domain.IncidentChange{}, err
	}
	return f.change, nil
}

func TestNewProbeHandler(t *testing.T) {
	engine := &fakeProbeEngine{
		checkFn: func(context.Context, domain.Monitor) domain.ProbeResult {
			return domain.ProbeResult{}
		},
	}

	repository := &fakeProbeResultRepository{
		createFn: func(context.Context, domain.ProbeResult) error {
			return nil
		},
	}

	t.Run("creates handler with valid dependencies", func(t *testing.T) {
		handler, err := NewProbeHandler(engine, repository, domain.DefaultLocation, nil)

		if err != nil {
			t.Fatalf("NewProbeHandler() error = %v", err)
		}

		if handler == nil {
			t.Fatal("NewProbeHandler() returned nil")
		}
	})

	t.Run("rejects nil engine", func(t *testing.T) {
		_, err := NewProbeHandler(nil, repository, domain.DefaultLocation, nil)

		if err == nil {
			t.Fatal("expected error for nil engine")
		}
	})

	t.Run("rejects nil repository", func(t *testing.T) {
		_, err := NewProbeHandler(engine, nil, domain.DefaultLocation, nil)

		if err == nil {
			t.Fatal("expected error for nil repository")
		}
	})
}

func TestProbeHandlerSavesSuccessfulResult(t *testing.T) {
	monitor := domain.Monitor{
		ID:  "monitor-123",
		URL: "https://example.com",
	}

	expectedResult := domain.ProbeResult{
		MonitorID: monitor.ID,
		Status:    domain.ProbeStatusSuccess,
		LatencyMs: 42,
	}

	var savedResult domain.ProbeResult

	engine := &fakeProbeEngine{
		checkFn: func(
			ctx context.Context,
			gotMonitor domain.Monitor,
		) domain.ProbeResult {
			if gotMonitor.ID != monitor.ID {
				t.Errorf("monitor ID = %q, want %q", gotMonitor.ID, monitor.ID)
			}

			return expectedResult
		},
	}

	repository := &fakeProbeResultRepository{
		createFn: func(
			ctx context.Context,
			result domain.ProbeResult,
		) error {
			savedResult = result
			return nil
		},
	}

	handler, err := NewProbeHandler(engine, repository, domain.DefaultLocation, nil)
	if err != nil {
		t.Fatalf("NewProbeHandler() error = %v", err)
	}

	if err := handler.Handle(context.Background(), monitor); err != nil {
		t.Fatalf("Handle() error = %v", err)
	}

	if savedResult.Status != domain.ProbeStatusSuccess {
		t.Errorf(
			"saved status = %q, want %q",
			savedResult.Status,
			domain.ProbeStatusSuccess,
		)
	}

	if savedResult.MonitorID != monitor.ID {
		t.Errorf(
			"saved monitor ID = %q, want %q",
			savedResult.MonitorID,
			monitor.ID,
		)
	}
}

func TestProbeHandlerSavesFailedResult(t *testing.T) {
	monitor := domain.Monitor{ID: "monitor-456"}

	expectedResult := domain.ProbeResult{
		MonitorID:    monitor.ID,
		Status:       domain.ProbeStatusFailure,
		ErrorMessage: stringPointer("connection refused"),
	}

	var saved bool

	engine := &fakeProbeEngine{
		checkFn: func(context.Context, domain.Monitor) domain.ProbeResult {
			return expectedResult
		},
	}

	repository := &fakeProbeResultRepository{
		createFn: func(
			context.Context,
			domain.ProbeResult,
		) error {
			saved = true
			return nil
		},
	}

	handler, err := NewProbeHandler(engine, repository, domain.DefaultLocation, nil)
	if err != nil {
		t.Fatalf("NewProbeHandler() error = %v", err)
	}

	if err := handler.Handle(context.Background(), monitor); err != nil {
		t.Fatalf("Handle() error = %v", err)
	}

	if !saved {
		t.Fatal("failed probe result was not saved")
	}
}

func TestProbeHandlerFillsMissingMonitorID(t *testing.T) {
	monitor := domain.Monitor{ID: "monitor-789"}

	var savedResult domain.ProbeResult

	engine := &fakeProbeEngine{
		checkFn: func(context.Context, domain.Monitor) domain.ProbeResult {
			return domain.ProbeResult{
				Status: domain.ProbeStatusSuccess,
			}
		},
	}

	repository := &fakeProbeResultRepository{
		createFn: func(
			_ context.Context,
			result domain.ProbeResult,
		) error {
			savedResult = result
			return nil
		},
	}

	handler, err := NewProbeHandler(engine, repository, domain.DefaultLocation, nil)
	if err != nil {
		t.Fatalf("NewProbeHandler() error = %v", err)
	}

	if err := handler.Handle(context.Background(), monitor); err != nil {
		t.Fatalf("Handle() error = %v", err)
	}

	if savedResult.MonitorID != monitor.ID {
		t.Errorf(
			"saved monitor ID = %q, want %q",
			savedResult.MonitorID,
			monitor.ID,
		)
	}
}

func TestProbeHandlerReturnsRepositoryError(t *testing.T) {
	expectedErr := errors.New("database unavailable")

	engine := &fakeProbeEngine{
		checkFn: func(context.Context, domain.Monitor) domain.ProbeResult {
			return domain.ProbeResult{
				Status: domain.ProbeStatusSuccess,
			}
		},
	}

	repository := &fakeProbeResultRepository{
		createFn: func(context.Context, domain.ProbeResult) error {
			return expectedErr
		},
	}

	handler, err := NewProbeHandler(engine, repository, domain.DefaultLocation, nil)
	if err != nil {
		t.Fatalf("NewProbeHandler() error = %v", err)
	}

	err = handler.Handle(
		context.Background(),
		domain.Monitor{ID: "monitor-999"},
	)

	if !errors.Is(err, expectedErr) {
		t.Fatalf("Handle() error = %v, want wrapped %v", err, expectedErr)
	}
}

func stringPointer(value string) *string {
	return &value
}

func TestProbeHandlerLogsIncidentChanges(t *testing.T) {
	tests := []struct {
		name    string
		change  domain.IncidentChange
		wantMsg string
	}{
		{name: "opened", change: domain.IncidentChange{Transition: domain.IncidentOpened, IncidentID: "incident-1"}, wantMsg: "incident opened"},
		{name: "resolved", change: domain.IncidentChange{Transition: domain.IncidentResolved, IncidentID: "incident-1"}, wantMsg: "incident resolved"},
		{name: "unchanged", change: domain.IncidentChange{}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			engine := &fakeProbeEngine{
				checkFn: func(context.Context, domain.Monitor) domain.ProbeResult {
					return domain.ProbeResult{Status: domain.ProbeStatusFailure}
				},
			}
			results := &fakeProbeResultRepository{
				createFn: func(context.Context, domain.ProbeResult) error { return nil },
				change:   tt.change,
			}

			handler, err := NewProbeHandler(engine, results, domain.DefaultLocation, nil)
			if err != nil {
				t.Fatalf("NewProbeHandler() error = %v", err)
			}
			logger, logs := newTestLogger()
			handler.logger = logger

			if err := handler.Handle(context.Background(), domain.Monitor{ID: "monitor-1", Name: "API"}); err != nil {
				t.Fatalf("Handle() error = %v", err)
			}

			records := logs()
			if tt.wantMsg == "" {
				if len(records) != 0 {
					t.Errorf("records = %v, want none", records)
				}
				return
			}
			if len(records) != 1 {
				t.Fatalf("records = %d, want 1", len(records))
			}
			record := records[0]
			if record["msg"] != tt.wantMsg || record["incident_id"] != "incident-1" ||
				record["monitor_id"] != "monitor-1" || record["monitor_name"] != "API" {
				t.Errorf("record = %v", record)
			}
		})
	}
}
