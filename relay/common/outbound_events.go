package common

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"
)

type captureEventIndex struct {
	file        *os.File
	origin      time.Time
	start, end  int64
	count       int
	lineHasData bool
	linePrefix  int
	frameData   bool
	pendingCR   bool
	boundary    time.Time
	last        time.Time
}

func newCaptureEventIndex(dir, name string, origin time.Time) *captureEventIndex {
	file, err := os.OpenFile(filepath.Join(dir, name+".events"), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return nil
	}
	return &captureEventIndex{file: file, origin: origin}
}

func (e *captureEventIndex) observe(data []byte, text string, now time.Time) {
	if e == nil || e.file == nil || len(data)+len(text) == 0 {
		return
	}
	e.last = now
	for i := range len(data) + len(text) {
		var b byte
		if i < len(data) {
			b = data[i]
		} else {
			b = text[i-len(data)]
		}
		if e.pendingCR {
			e.pendingCR = false
			if b == '\n' {
				e.end++
			}
			if !e.boundary.IsZero() {
				at := e.boundary
				if b == '\n' {
					at = now
				}
				e.emit(at, true)
				e.boundary = time.Time{}
				if e.file == nil {
					return
				}
			}
			if b == '\n' {
				continue
			}
		}
		e.end++
		switch b {
		case '\r', '\n':
			if e.linePrefix == len("data") {
				e.frameData = true
			}
			e.linePrefix = 0
			e.pendingCR = b == '\r'
			if !e.lineHasData {
				if e.pendingCR {
					e.boundary = now
				} else {
					e.emit(now, true)
					if e.file == nil {
						return
					}
				}
			}
			e.lineHasData = false
		default:
			e.lineHasData = true
			if e.linePrefix >= 0 {
				if e.linePrefix < len("data") && b == "data"[e.linePrefix] {
					e.linePrefix++
				} else {
					e.frameData = e.frameData || (e.linePrefix == len("data") && b == ':')
					e.linePrefix = -1
				}
			}
		}
	}
}

func (e *captureEventIndex) emit(at time.Time, complete bool) {
	kind := "control"
	if !complete {
		kind = "partial"
	} else if e.frameData {
		kind = "data"
	}
	if _, err := fmt.Fprintf(e.file, "%d %d %d %s\n", e.start, e.end-e.start, at.Sub(e.origin).Microseconds(), kind); err != nil {
		_ = e.file.Close()
		e.file = nil
		return
	}
	e.start = e.end
	e.frameData = false
	e.count++
}

func (e *captureEventIndex) finish() string {
	if e == nil {
		return "unavailable"
	}
	if e.file == nil {
		return "failed"
	}
	if !e.boundary.IsZero() {
		e.emit(e.boundary, true)
	} else if e.start < e.end {
		e.emit(e.last, false)
	}
	if e.file == nil {
		return "failed"
	}
	err := e.file.Close()
	e.file = nil
	if err != nil {
		return "failed"
	}
	if e.count == 0 {
		return "unavailable"
	}
	return "saved"
}

func WriteCaptureEvents(w io.Writer, index, stream *os.File, size, limit int64) {
	scanner := bufio.NewScanner(index)
	var next int64
	for n := 1; scanner.Scan(); n++ {
		var offset, length, micros int64
		var kind string
		if _, err := fmt.Sscan(scanner.Text(), &offset, &length, &micros, &kind); err != nil || offset != next || length <= 0 || length > size-offset {
			return
		}
		label := fmt.Sprintf("--- #%d | outbound %+d us | %s ---\n", n, micros, kind)
		if limit >= 0 {
			if limit <= int64(len(label)) {
				return
			}
			limit -= int64(len(label))
		}
		if _, err := io.WriteString(w, label); err != nil {
			return
		}
		count := length
		if limit >= 0 {
			count = min(count, limit)
			limit -= count
		}
		if _, err := io.Copy(w, io.NewSectionReader(stream, offset, count)); err != nil || count != length || limit == 0 {
			return
		}
		next += length
	}
}
