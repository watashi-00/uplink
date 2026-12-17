package main

import (
	"testing"

	"uplink/internal/check"
)

func TestApplyTraceFlags(t *testing.T) {
	reset := func() {
		flagTrace = false
		flagNoTrace = false
	}
	defer reset()

	reset()
	opts := check.Options{Trace: false}
	if err := applyTraceFlags(&opts); err != nil || opts.Trace {
		t.Fatalf("default: opts.Trace = %v, err = %v", opts.Trace, err)
	}

	flagTrace = true
	opts = check.Options{Trace: false}
	if err := applyTraceFlags(&opts); err != nil || !opts.Trace {
		t.Fatalf("--trace: opts.Trace = %v, err = %v", opts.Trace, err)
	}

	flagTrace = false
	flagNoTrace = true
	opts = check.Options{Trace: true}
	if err := applyTraceFlags(&opts); err != nil || opts.Trace {
		t.Fatalf("--no-trace: opts.Trace = %v, err = %v", opts.Trace, err)
	}

	flagTrace = true
	flagNoTrace = true
	opts = check.Options{Trace: true}
	if err := applyTraceFlags(&opts); err == nil {
		t.Fatal("expected an error when --trace and --no-trace are combined")
	}
}
