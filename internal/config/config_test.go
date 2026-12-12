package config

import (
	"testing"
	"time"
)

func TestPresets(t *testing.T) {
	quick, err := Build(ProfileQuick, 0, 0, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	standard, err := Build(ProfileStandard, 0, 0, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	full, err := Build(ProfileFull, 0, 0, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if !(quick.Samples < standard.Samples && standard.Samples < full.Samples) {
		t.Fatalf("samples should grow per profile: %d %d %d", quick.Samples, standard.Samples, full.Samples)
	}
	if !(quick.DownloadBytes < standard.DownloadBytes && standard.DownloadBytes < full.DownloadBytes) {
		t.Fatal("download size should grow per profile")
	}
	if quick.DownloadBytes != 8<<20 || standard.DownloadBytes != 25<<20 || full.DownloadBytes != 75<<20 {
		t.Fatal("unexpected download sizes")
	}
}

func TestOverrides(t *testing.T) {
	opts, err := Build(ProfileStandard, 42, 3*time.Second, 12, 3)
	if err != nil {
		t.Fatal(err)
	}
	if opts.Samples != 42 || opts.Timeout != 3*time.Second {
		t.Fatalf("unexpected options: %+v", opts)
	}
	if opts.DownloadBytes != 12<<20 || opts.UploadBytes != 3<<20 {
		t.Fatalf("unexpected byte sizes: %+v", opts)
	}
	if _, err := Build("bogus", 0, 0, 0, 0); err == nil {
		t.Fatal("expected error for unknown profile")
	}
	if _, err := Build(ProfileStandard, 1, 0, 0, 0); err == nil {
		t.Fatal("expected error for too few samples")
	}
	if _, err := Build(ProfileStandard, 0, 10*time.Millisecond, 0, 0); err == nil {
		t.Fatal("expected error for short timeout")
	}
	if _, err := Build(ProfileStandard, 0, 0, 999, 0); err == nil {
		t.Fatal("expected error for oversized download")
	}
}
