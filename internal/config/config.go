// Package config resolves CLI flags into check options.
package config

import (
	"fmt"
	"time"

	"uplink/internal/check"
)

// Profiles tune the depth of a run.
const (
	ProfileQuick    = "quick"
	ProfileStandard = "standard"
	ProfileFull     = "full"
)

// Build returns check options for a profile with optional overrides.
func Build(profile string, samples int, timeout time.Duration, downloadMB, uploadMB int64) (check.Options, error) {
	opts := check.Options{
		Samples:       20,
		Timeout:       5 * time.Second,
		DownloadBytes: 25 << 20,
		UploadBytes:   5 << 20,
		Domains:       check.DefaultDomains,
		Resolvers:     check.DefaultResolvers,
		Trace:         true,
	}

	switch profile {
	case ProfileQuick, "fast":
		opts.Samples = 8
		opts.Timeout = 4 * time.Second
		opts.DownloadBytes = 8 << 20
		opts.UploadBytes = 2 << 20
		opts.Domains = check.DefaultDomains[:4]
		opts.Resolvers = []string{"system", "1.1.1.1"}
		opts.Trace = false
	case ProfileFull:
		opts.Samples = 40
		opts.Timeout = 8 * time.Second
		opts.DownloadBytes = 75 << 20
		opts.UploadBytes = 10 << 20
		opts.Domains = check.DefaultDomains
		opts.Resolvers = []string{"system", "1.1.1.1", "8.8.8.8", "9.9.9.9", "208.67.222.222"}
	case ProfileStandard, "":
	default:
		return opts, fmt.Errorf("unknown profile %q (use quick, standard or full)", profile)
	}

	if samples > 0 {
		if samples < 2 {
			return opts, fmt.Errorf("--samples must be at least 2")
		}
		if samples > 200 {
			return opts, fmt.Errorf("--samples must be at most 200")
		}
		opts.Samples = samples
	}
	if timeout > 0 {
		if timeout < 200*time.Millisecond {
			return opts, fmt.Errorf("--timeout must be at least 200ms")
		}
		opts.Timeout = timeout
	}
	if downloadMB > 0 {
		if downloadMB > 500 {
			return opts, fmt.Errorf("--download-mb must be at most 500")
		}
		opts.DownloadBytes = downloadMB << 20
	}
	if uploadMB > 0 {
		if uploadMB > 200 {
			return opts, fmt.Errorf("--upload-mb must be at most 200")
		}
		opts.UploadBytes = uploadMB << 20
	}
	if profile == ProfileFull {
		opts.Full = true
	}
	return opts, nil
}
