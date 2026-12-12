package common

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	base "github.com/QuantumNous/new-api/common"
)

// ExportOutboundCapture writes one readable JSONL file for a request: metadata,
// request bodies and indexed SSE events with their observation times.
func ExportOutboundCapture(w io.Writer, sessionID, recordID string) error {
	if !safeCaptureName(sessionID) || !safeCaptureName(recordID) || strings.HasPrefix(recordID, ".") {
		return os.ErrNotExist
	}
	root, err := ensureCaptureRoot()
	if err != nil {
		return err
	}
	dir := filepath.Join(root, sessionID)
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return os.ErrNotExist
	}
	rawMeta, err := os.ReadFile(filepath.Join(dir, recordID+".json"))
	if err != nil {
		return os.ErrNotExist
	}
	var meta captureRecordMeta
	if json.Unmarshal(rawMeta, &meta) != nil || meta.ID != recordID {
		return os.ErrNotExist
	}

	bw := bufio.NewWriter(w)
	enc := json.NewEncoder(bw)
	emit := func(line map[string]any) error { return enc.Encode(line) }

	if err := emit(map[string]any{
		"type":        "record",
		"schema":      1,
		"session_id":  sessionID,
		"id":          meta.ID,
		"request_id":  meta.RequestID,
		"channel_id":  meta.ChannelID,
		"attempt":     meta.Attempt,
		"started_at":  meta.StartedAt,
		"finished_at": meta.FinishedAt,
		"state":       meta.State,
		"stop_reason": meta.StopReason,
		"bytes":       meta.Bytes,
		"failure":     meta.Failure,
		"timings":     meta.Timings,
	}); err != nil {
		return err
	}

	for _, direction := range []string{"inbound", "outbound"} {
		name := recordID + "." + direction + ".headers.json"
		data, readErr := os.ReadFile(filepath.Join(dir, name))
		line := map[string]any{"type": direction + "_headers", "file": name}
		var payload captureHeadersPayload
		if readErr != nil || base.Unmarshal(data, &payload) != nil {
			line["state"] = "unavailable"
		} else {
			line["state"] = "saved"
			line["method"] = payload.Method
			line["url"] = payload.URL
			line["host"] = payload.Host
			line["headers"] = payload.Headers
		}
		if err := emit(line); err != nil {
			return err
		}
	}

	for _, direction := range []string{"inbound", "outbound"} {
		name := recordID + "." + direction + ".body"
		data, readErr := os.ReadFile(filepath.Join(dir, name))
		line := map[string]any{"type": direction + "_body", "file": name}
		if readErr != nil {
			line["state"] = "unavailable"
		} else {
			line["state"] = "saved"
			line["bytes"] = len(data)
			line["content"] = string(data)
		}
		if err := emit(line); err != nil {
			return err
		}
	}

	if respName := recordID + ".response.body"; true {
		if data, readErr := os.ReadFile(filepath.Join(dir, respName)); readErr == nil {
			if err := emit(map[string]any{
				"type":    "response_body",
				"file":    respName,
				"state":   "saved",
				"bytes":   len(data),
				"content": string(data),
			}); err != nil {
				return err
			}
		}
	}

	for _, side := range []struct {
		name, stream, index string
	}{
		{"upstream_event", ".sse", ".sse.events"},
		{"downstream_event", ".downstream", ".downstream.events"},
	} {
		if err := exportCaptureEvents(emit, dir, recordID, side.name, side.stream, side.index); err != nil {
			return err
		}
	}
	return bw.Flush()
}

func exportCaptureEvents(emit func(map[string]any) error, dir, recordID, eventType, streamExt, indexExt string) error {
	streamName := recordID + streamExt
	streamPath := filepath.Join(dir, streamName)
	indexName := recordID + indexExt
	index, err := os.Open(filepath.Join(dir, indexName))
	if err != nil {
		data, readErr := os.ReadFile(streamPath)
		if readErr != nil {
			return emit(map[string]any{"type": eventType, "file": streamName, "state": "unavailable"})
		}
		return emit(map[string]any{
			"type": eventType, "file": streamName, "state": "raw",
			"bytes": len(data), "content": string(data),
		})
	}
	defer index.Close()

	stream, err := os.Open(streamPath)
	if err != nil {
		return emit(map[string]any{"type": eventType, "file": streamName, "state": "unavailable"})
	}
	defer stream.Close()

	var next int64
	scanner := bufio.NewScanner(index)
	for n := 1; scanner.Scan(); n++ {
		var offset, length, micros int64
		var kind string
		if _, err := fmt.Sscan(scanner.Text(), &offset, &length, &micros, &kind); err != nil ||
			offset != next || length <= 0 {
			return emit(map[string]any{
				"type": eventType, "file": streamName, "seq": n,
				"state": "capture_gap", "index_line": scanner.Text(),
			})
		}
		data := make([]byte, length)
		if _, err := stream.ReadAt(data, offset); err != nil {
			return emit(map[string]any{
				"type": eventType, "file": streamName, "seq": n,
				"state": "read_failed", "error": err.Error(),
			})
		}
		if err := emit(map[string]any{
			"type": eventType, "file": streamName, "seq": n,
			"offset_us": micros, "kind": kind, "content": string(data),
		}); err != nil {
			return err
		}
		next = offset + length
	}
	if err := scanner.Err(); err != nil {
		return emit(map[string]any{
			"type": eventType, "file": indexName, "state": "index_failed", "error": err.Error(),
		})
	}
	return nil
}
