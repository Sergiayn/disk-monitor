package storage

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// JSONLWriter persists batches of BucketRecord to an unencrypted JSON Lines file.
// Each batch is serialized in memory and appended in a single write + fsync, with rollback on partial write.
type JSONLWriter struct {
	path string
}

// NewJSONLWriter prepares the target directory and repairs any truncated trailing line from a prior crash.
func NewJSONLWriter(path string) (*JSONLWriter, error) {
	if path == "" {
		return nil, errors.New("empty JSONL output path")
	}
	dir := filepath.Dir(path)
	if dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, fmt.Errorf("create log directory %q: %w", dir, err)
		}
	}

	w := &JSONLWriter{path: path}
	if err := w.ensureCleanTail(); err != nil {
		return nil, err
	}
	return w, nil
}

// Path returns the configured output file path.
func (w *JSONLWriter) Path() string {
	return w.path
}

// ensureCleanTail trims any incomplete trailing line left behind by an abrupt crash/power loss
// while keeping all previously committed JSONL lines intact.
func (w *JSONLWriter) ensureCleanTail() error {
	f, err := os.OpenFile(w.path, os.O_RDWR, 0o644)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("inspect existing log file %q: %w", w.path, err)
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		return fmt.Errorf("stat log file %q: %w", w.path, err)
	}
	size := info.Size()
	if size == 0 {
		return nil
	}

	// Check whether the file already ends with a newline.
	var lastByte [1]byte
	if _, err := f.ReadAt(lastByte[:], size-1); err != nil {
		return fmt.Errorf("read tail of %q: %w", w.path, err)
	}
	if lastByte[0] == '\n' {
		return nil
	}

	// Scan backwards in chunks to find the last committed newline and truncate the incomplete tail.
	const chunkSize = 4096
	pos := size
	buf := make([]byte, chunkSize)
	for pos > 0 {
		readLen := int64(chunkSize)
		if readLen > pos {
			readLen = pos
		}
		pos -= readLen
		if _, err := f.ReadAt(buf[:readLen], pos); err != nil {
			return fmt.Errorf("scan tail of %q: %w", w.path, err)
		}
		if idx := bytes.LastIndexByte(buf[:readLen], '\n'); idx >= 0 {
			truncateTo := pos + int64(idx) + 1
			if err := f.Truncate(truncateTo); err != nil {
				return fmt.Errorf("truncate incomplete tail of %q: %w", w.path, err)
			}
			return f.Sync()
		}
	}

	// Entire file had no newline (single truncated line).
	if err := f.Truncate(0); err != nil {
		return fmt.Errorf("truncate incomplete file %q: %w", w.path, err)
	}
	return f.Sync()
}

// WriteBatch serializes all records into one buffer, appends them in one write call, and fsyncs.
func (w *JSONLWriter) WriteBatch(records []BucketRecord) (int64, error) {
	if len(records) == 0 {
		return 0, nil
	}

	var payload bytes.Buffer
	payload.Grow(len(records) * 192)
	enc := json.NewEncoder(&payload)
	enc.SetEscapeHTML(false)
	for _, rec := range records {
		if err := enc.Encode(rec); err != nil {
			return 0, fmt.Errorf("marshal bucket record: %w", err)
		}
	}

	f, err := os.OpenFile(w.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return 0, fmt.Errorf("open log file %q: %w", w.path, err)
	}

	info, statErr := f.Stat()
	var origSize int64 = -1
	if statErr == nil {
		origSize = info.Size()
	}

	data := payload.Bytes()
	n, writeErr := f.Write(data)
	if writeErr != nil || n != len(data) {
		if origSize >= 0 {
			_ = f.Truncate(origSize)
		}
		_ = f.Close()
		if writeErr != nil {
			return 0, fmt.Errorf("append batch to %q: %w", w.path, writeErr)
		}
		return 0, fmt.Errorf("short write to %q (%d/%d bytes)", w.path, n, len(data))
	}

	if err := f.Sync(); err != nil {
		_ = f.Close()
		return int64(n), fmt.Errorf("sync log file %q: %w", w.path, err)
	}

	if err := f.Close(); err != nil {
		return int64(n), fmt.Errorf("close log file %q: %w", w.path, err)
	}

	return int64(n), nil
}

// ReadRecords reads all valid JSONL BucketRecord entries from an unencrypted log file.
func ReadRecords(path string) ([]BucketRecord, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	var records []BucketRecord
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	lineNo := 0
	for scanner.Scan() {
		lineNo++
		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) == 0 {
			continue
		}
		var rec BucketRecord
		if err := json.Unmarshal(line, &rec); err != nil {
			return records, fmt.Errorf("parse JSONL line %d in %q: %w", lineNo, path, err)
		}
		records = append(records, rec)
	}
	if err := scanner.Err(); err != nil {
		return records, err
	}
	return records, nil
}
