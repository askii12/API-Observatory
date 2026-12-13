package domain

import "testing"

func TestValidLocation(t *testing.T) {
	for name, want := range map[string]bool{
		"default": true, "eu-west": true, "us-east-1": true, "a": true, "a1": true,
		"": false, "EU": false, "-eu": false, "eu-": false, "eu_west": false, "eu west": false,
		"abcdefghijklmnopqrstuvwxyz012345": true, "abcdefghijklmnopqrstuvwxyz0123456": false,
	} {
		if got := ValidLocation(name); got != want {
			t.Errorf("ValidLocation(%q) = %v, want %v", name, got, want)
		}
	}
}

func TestEvaluateLocations(t *testing.T) {
	for _, c := range []struct {
		open         bool
		down, active int
		want         IncidentTransition
	}{
		{false, 1, 1, IncidentOpened},
		{true, 0, 1, IncidentResolved},
		{false, 1, 2, IncidentUnchanged}, // half is not a majority
		{false, 2, 2, IncidentOpened},
		{false, 1, 3, IncidentUnchanged},
		{false, 2, 3, IncidentOpened},
		{true, 2, 3, IncidentUnchanged},
		{true, 1, 3, IncidentResolved},
		{true, 2, 4, IncidentResolved},
		{false, 0, 0, IncidentUnchanged},
	} {
		if got := EvaluateLocations(c.open, c.down, c.active); got != c.want {
			t.Errorf("open %v, %d of %d down: %s, want %s", c.open, c.down, c.active, got, c.want)
		}
	}
}

func TestDescribeDown(t *testing.T) {
	refused := "connection refused"
	if got := DescribeDown([]string{"default"}, 1, &refused); got != &refused {
		t.Errorf("one location: %v, want the probe error unchanged", got)
	}
	if got := DescribeDown([]string{"eu-west", "us-east"}, 3, &refused); got == nil || *got != "down in eu-west, us-east (2 of 3): connection refused" {
		t.Errorf("three locations: %v", got)
	}
	if got := DescribeDown([]string{"eu-west"}, 2, nil); got == nil || *got != "down in eu-west (1 of 2)" {
		t.Errorf("no probe error: %v", got)
	}
}
