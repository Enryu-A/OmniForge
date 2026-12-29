package applog

import "testing"

func TestBatch5_5_54_LogAfterCloseDropsWithoutRingAppendOrPanic(t *testing.T) {
	logger, err := New(Config{
		LogDir:       t.TempDir(),
		MinLevel:     LevelDebug,
		MaxSizeBytes: 1 << 20,
		RingCapacity: 100,
	})
	if err != nil {
		t.Fatal(err)
	}
	logger.Info("test", "before close", "")
	logger.mu.RLock()
	beforeCount := len(logger.ring)
	logger.mu.RUnlock()
	if beforeCount == 0 {
		t.Fatal("expected initial log entry before Close")
	}
	if err := logger.Close(); err != nil {
		t.Fatalf("Close failed: %v", err)
	}

	// Logging after Close must NOT panic and must NOT append to ring buffer.
	logger.Info("test", "after close 1", "")
	logger.Warn("test", "OF-0", "after close 2", "detail")
	logger.Log(LevelError, "test", "OF-1", "after close 3", "")

	logger.mu.RLock()
	afterCount := len(logger.ring)
	logger.mu.RUnlock()
	if afterCount != beforeCount {
		t.Fatalf("expected ring count to stay %d after Close, got %d", beforeCount, afterCount)
	}
}
