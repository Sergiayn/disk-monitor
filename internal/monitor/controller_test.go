package monitor

import (
	"testing"
	"time"
)

func TestConfigValidate(t *testing.T) {
	valid := Config{
		OutPath:         "disk-activity.jsonl",
		BucketSize:      time.Second,
		FlushInterval:   30 * time.Second,
		FlushMaxRecords: 5000,
		Duration:        0,
	}
	if err := valid.Validate(); err != nil {
		t.Fatalf("expected valid config, got %v", err)
	}

	bad := valid
	bad.BucketSize = 0
	if err := bad.Validate(); err == nil {
		t.Fatalf("expected error for zero bucket size")
	}

	bad = valid
	bad.FlushInterval = -time.Second
	if err := bad.Validate(); err == nil {
		t.Fatalf("expected error for negative flush interval")
	}

	bad = valid
	bad.FlushMaxRecords = -1
	if err := bad.Validate(); err == nil {
		t.Fatalf("expected error for negative max records")
	}
}
