package postgres

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/askii12/api-observatory/internal/domain"
)

func TestMonitorTagsStorage(t *testing.T) {
	db, monitors := setupIntegrationDB(t)
	ctx := context.Background()

	a := createAlertingMonitor(t, monitors, true, 1, 1)
	b := createAlertingMonitor(t, monitors, true, 1, 1)
	c := createAlertingMonitor(t, monitors, true, 1, 1)
	if got, err := monitors.GetByID(ctx, a.ID); err != nil || got.Tags == nil || len(got.Tags) != 0 || got.StatusGroup != nil {
		t.Fatalf("defaults = %#v %v, %v", got.Tags, got.StatusGroup, err)
	}

	group := "API"
	a.Tags, a.StatusGroup, a.Public = []string{"env:prod", "team:payments"}, &group, true
	b.Tags = []string{"env:prod"}
	for _, m := range []*domain.Monitor{a, b} {
		if err := monitors.Update(ctx, m); err != nil {
			t.Fatal(err)
		}
	}
	if !slices.Equal(a.Tags, []string{"env:prod", "team:payments"}) || a.StatusGroup == nil || *a.StatusGroup != "API" {
		t.Errorf("updated = %v %v", a.Tags, a.StatusGroup)
	}

	ids := func(tags []string) []string {
		list, err := monitors.List(ctx, tags)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, m := range list {
			out = append(out, m.ID)
		}
		slices.Sort(out)
		return out
	}
	sorted := func(v ...string) []string { slices.Sort(v); return v }
	if got := ids(nil); !slices.Equal(got, sorted(a.ID, b.ID, c.ID)) {
		t.Errorf("no filter = %v", got)
	}
	if got := ids([]string{"env:prod"}); !slices.Equal(got, sorted(a.ID, b.ID)) {
		t.Errorf("env:prod = %v", got)
	}
	if got := ids([]string{"env:prod", "team:payments"}); !slices.Equal(got, []string{a.ID}) {
		t.Errorf("both = %v", got)
	}
	if got := ids([]string{"missing"}); len(got) != 0 {
		t.Errorf("missing = %v", got)
	}

	tags, err := monitors.ListTags(ctx)
	if err != nil || !slices.Equal(tags, []domain.TagCount{{Tag: "env:prod", Monitors: 2}, {Tag: "team:payments", Monitors: 1}}) {
		t.Errorf("tags = %+v, %v", tags, err)
	}

	// The status page gets the group of public monitors.
	public, err := NewStatusRepository(db).PublicMonitors(ctx, time.Now().AddDate(0, 0, -1), time.Now())
	if err != nil || len(public) != 1 || public[0].Group == nil || *public[0].Group != "API" {
		t.Errorf("public = %+v, %v", public, err)
	}

	tooMany := *b
	tooMany.Tags = make([]string, 11)
	for i := range tooMany.Tags {
		tooMany.Tags[i] = string(rune('a' + i))
	}
	if err := monitors.Update(ctx, &tooMany); err == nil {
		t.Error("11 tags accepted by the database")
	}
}
