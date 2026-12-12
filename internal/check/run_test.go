package check

import (
	"context"
	"testing"
	"time"
)

func TestRunEmitsDoneWhenCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	var events []Event
	report := Run(ctx, Options{Timeout: time.Second}, func(ev Event) {
		events = append(events, ev)
	})

	if report == nil {
		t.Fatal("Run returned a nil report")
	}
	if len(events) == 0 {
		t.Fatal("Run emitted no events")
	}
	last := events[len(events)-1]
	if last.Type != EventDone {
		t.Fatalf("last event = %v, want EventDone", last.Type)
	}
	if last.Report != report {
		t.Fatal("done event did not carry the final report")
	}
	if report.Summary.Skip == 0 {
		t.Fatalf("canceled run should skip checks: %+v", report.Summary)
	}
	if report.FinishedAt.IsZero() || report.Summary.Grade == "" {
		t.Fatalf("report was not finalized: %+v", report)
	}
}

func TestDefinitionWeightsSumTo100(t *testing.T) {
	var total float64
	for _, def := range Definitions {
		total += def.Weight
	}
	if total != 100 {
		t.Fatalf("weighted checks sum to %v, want 100", total)
	}
}
