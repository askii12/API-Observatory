package domain

import "testing"

func TestEvaluateProbe(t *testing.T) {
	rule := AlertRule{Enabled: true, FailureThreshold: 3, RecoveryThreshold: 2}

	tests := []struct {
		name         string
		rule         AlertRule
		counters     AlertCounters
		incidentOpen bool
		status       ProbeStatus
		wantCounters AlertCounters
		want         IncidentTransition
	}{
		{
			name:         "failure below threshold",
			rule:         rule,
			counters:     AlertCounters{ConsecutiveFailures: 1},
			status:       ProbeStatusFailure,
			wantCounters: AlertCounters{ConsecutiveFailures: 2},
		},
		{
			name:         "failure reaching threshold opens",
			rule:         rule,
			counters:     AlertCounters{ConsecutiveFailures: 2},
			status:       ProbeStatusFailure,
			wantCounters: AlertCounters{ConsecutiveFailures: 3},
			want:         IncidentOpened,
		},
		{
			name:         "failure resets the success streak",
			rule:         rule,
			counters:     AlertCounters{ConsecutiveSuccesses: 5},
			status:       ProbeStatusFailure,
			wantCounters: AlertCounters{ConsecutiveFailures: 1},
		},
		{
			name:         "further failures do not reopen",
			rule:         rule,
			counters:     AlertCounters{ConsecutiveFailures: 7},
			incidentOpen: true,
			status:       ProbeStatusFailure,
			wantCounters: AlertCounters{ConsecutiveFailures: 8},
		},
		{
			name:         "alerts disabled never open",
			rule:         AlertRule{FailureThreshold: 1, RecoveryThreshold: 1},
			counters:     AlertCounters{ConsecutiveFailures: 10},
			status:       ProbeStatusFailure,
			wantCounters: AlertCounters{ConsecutiveFailures: 11},
		},
		{
			name:         "enabling alerts mid-outage opens on the next failure",
			rule:         rule,
			counters:     AlertCounters{ConsecutiveFailures: 10},
			status:       ProbeStatusFailure,
			wantCounters: AlertCounters{ConsecutiveFailures: 11},
			want:         IncidentOpened,
		},
		{
			name:         "success below recovery threshold",
			rule:         rule,
			counters:     AlertCounters{ConsecutiveFailures: 4},
			incidentOpen: true,
			status:       ProbeStatusSuccess,
			wantCounters: AlertCounters{ConsecutiveSuccesses: 1},
		},
		{
			name:         "success reaching recovery threshold resolves",
			rule:         rule,
			counters:     AlertCounters{ConsecutiveSuccesses: 1},
			incidentOpen: true,
			status:       ProbeStatusSuccess,
			wantCounters: AlertCounters{ConsecutiveSuccesses: 2},
			want:         IncidentResolved,
		},
		{
			name:         "recovery resolves even with alerts disabled",
			rule:         AlertRule{FailureThreshold: 3, RecoveryThreshold: 1},
			incidentOpen: true,
			status:       ProbeStatusSuccess,
			wantCounters: AlertCounters{ConsecutiveSuccesses: 1},
			want:         IncidentResolved,
		},
		{
			name:         "success without incident changes nothing",
			rule:         rule,
			counters:     AlertCounters{ConsecutiveSuccesses: 9},
			status:       ProbeStatusSuccess,
			wantCounters: AlertCounters{ConsecutiveSuccesses: 10},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			counters, transition := EvaluateProbe(tt.rule, tt.counters, tt.incidentOpen, tt.status)

			if counters != tt.wantCounters {
				t.Errorf("counters = %+v, want %+v", counters, tt.wantCounters)
			}
			if transition != tt.want {
				t.Errorf("transition = %q, want %q", transition, tt.want)
			}
		})
	}
}

// A flapping endpoint (fail, fail, ok, fail, fail, ok, ...) never reaches
// three consecutive failures, so it never opens an incident: the reason for
// counting consecutive results.
func TestEvaluateProbeIgnoresFlapping(t *testing.T) {
	rule := AlertRule{Enabled: true, FailureThreshold: 3, RecoveryThreshold: 1}
	var counters AlertCounters

	for i := range 30 {
		status := ProbeStatusFailure
		if i%3 == 2 {
			status = ProbeStatusSuccess
		}

		var transition IncidentTransition
		counters, transition = EvaluateProbe(rule, counters, false, status)
		if transition != IncidentUnchanged {
			t.Fatalf("probe %d: transition = %q, want none", i, transition)
		}
	}
}
