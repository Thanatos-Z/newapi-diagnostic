package common

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	base "github.com/QuantumNous/new-api/common"

	"github.com/gin-gonic/gin"
)

type requestCaptureKey struct{}
type gatewayEntryKey struct{}

func MarkGatewayEntry(c *gin.Context) {
	c.Request = c.Request.WithContext(context.WithValue(c.Request.Context(), gatewayEntryKey{}, time.Now()))
}

func FinishRequestCapture(c *gin.Context) {
	CaptureFromContext(c.Request.Context()).finishDownstream(time.Now())
}

func (r *RequestCapture) finishDownstream(handlerEnd time.Time) {
	if r == nil {
		return
	}
	r.mu.Lock()
	if r.recordID == "" {
		r.mu.Unlock()
		return
	}
	file := r.recordID + ".json"
	r.recordID = ""
	defer r.session.releaseWriter()
	if r.downstreamFile != nil {
		if err := r.downstreamFile.Close(); err != nil {
			r.downstreamCaptureFailed = true
		}
		r.downstreamFile = nil
		r.downstreamEventState = r.downstreamEvents.finish()
	}
	r.mu.Unlock()
	raw, err := os.ReadFile(filepath.Join(r.session.dir, file))
	var meta captureRecordMeta
	if err != nil || base.Unmarshal(raw, &meta) != nil || meta.Timings == nil {
		return
	}
	if !r.gatewayEntry.IsZero() && !handlerEnd.IsZero() {
		meta.Timings["gateway_to_handler_end_ms"] = handlerEnd.Sub(r.gatewayEntry).Milliseconds()
	}
	maps.Copy(meta.Timings, r.downstreamFields(r.outboundStart))
	if err := writeCaptureJSON(r.session.dir, file, meta); err != nil {
		base.SysError("unable to finalize gateway capture timing")
	}
}

type captureHeadersPayload struct {
	Method  string      `json:"method,omitempty"`
	URL     string      `json:"url,omitempty"`
	Host    string      `json:"host,omitempty"`
	Headers http.Header `json:"headers"`
}

type RequestCapture struct {
	session                                 *captureSession
	recordID                                string
	inboundBytes                            int64
	inboundReader, outboundReader           func() (io.ReadCloser, error)
	inboundHeaders, outboundHeaders         *captureHeadersPayload
	gatewayEntry, routeReady, outboundStart time.Time
	downstreamFile                          *os.File
	downstreamEvents                        *captureEventIndex
	downstreamEventState                    string
	downstreamCaptureFailed                 bool
	downstreamContentAvailable              bool
	mu                                      sync.Mutex
	downstreamFirst, downstreamLast         time.Time
	downstreamBytes                         int64
	downstreamFailed                        bool
}

func CaptureFromContext(ctx context.Context) *RequestCapture {
	capture, _ := ctx.Value(requestCaptureKey{}).(*RequestCapture)
	return capture
}

func CaptureInbound(c *gin.Context, channelID int, storage base.BodyStorage) {
	var capture *RequestCapture
	if session := activeCapture(channelID); session != nil {
		entry, _ := c.Request.Context().Value(gatewayEntryKey{}).(time.Time)
		capture = &RequestCapture{session: session, inboundBytes: storage.Size(), gatewayEntry: entry, routeReady: time.Now()}
		if session.meta.RequestBodies {
			capture.inboundReader = storage.NewReader
		}
		if session.meta.RequestHeaders {
			capture.inboundHeaders = &captureHeadersPayload{
				Method:  c.Request.Method,
				URL:     c.Request.URL.RequestURI(),
				Host:    c.Request.Host,
				Headers: c.Request.Header.Clone(),
			}
		}
	}
	previous := CaptureFromContext(c.Request.Context())
	if previous != nil {
		previous.finishDownstream(time.Time{})
	}
	if capture != nil || previous != nil {
		c.Request = c.Request.WithContext(context.WithValue(c.Request.Context(), requestCaptureKey{}, capture))
	}
}

func (r *RequestCapture) ObserveDownstream(n int, err error, bytes []byte, text string) {
	if r == nil {
		return
	}
	now := time.Now()
	r.mu.Lock()
	defer r.mu.Unlock()
	if err != nil {
		r.downstreamFailed = true
	}
	if n == 0 {
		return
	}
	if r.downstreamFirst.IsZero() {
		r.downstreamFirst = now
	}
	r.downstreamLast = now
	r.downstreamBytes += int64(n)
	if r.downstreamFile == nil || r.downstreamCaptureFailed || captureInactiveReason(r.session) != "" {
		return
	}
	var writeErr error
	var written int
	if bytes != nil {
		written, writeErr = r.downstreamFile.Write(bytes[:n])
		r.downstreamEvents.observe(bytes[:written], "", now)
	} else {
		written, writeErr = r.downstreamFile.WriteString(text[:n])
		r.downstreamEvents.observe(nil, text[:written], now)
	}
	r.downstreamCaptureFailed = writeErr != nil
	r.downstreamContentAvailable = r.downstreamContentAvailable || writeErr == nil
}

func (r *RequestCapture) downstreamFields(outboundStart time.Time) map[string]any {
	r.mu.Lock()
	defer r.mu.Unlock()
	fields := map[string]any{
		"inbound_request_bytes":   r.inboundBytes,
		"downstream_bytes":        r.downstreamBytes,
		"downstream_write_failed": r.downstreamFailed,
	}
	if !r.gatewayEntry.IsZero() {
		fields["gateway_to_route_ready_ms"] = r.routeReady.Sub(r.gatewayEntry).Milliseconds()
		fields["gateway_to_outbound_ms"] = outboundStart.Sub(r.gatewayEntry).Milliseconds()
	}
	if r.downstreamEventState != "" {
		fields["downstream_event_capture"] = r.downstreamEventState
	}
	if r.downstreamContentAvailable {
		fields["downstream_content_available"] = true
	}
	if r.downstreamCaptureFailed {
		fields["downstream_capture_failed"] = true
	}
	if !r.downstreamFirst.IsZero() {
		fields["downstream_first_write_ms"] = r.downstreamFirst.Sub(outboundStart).Milliseconds()
		fields["downstream_last_write_ms"] = r.downstreamLast.Sub(outboundStart).Milliseconds()
	}
	return fields
}

const (
	outboundCaptureMaxMinutes = 40
	captureDefaultDir         = "/sse-captures"
	captureSessionFile        = "session.json"
)

type captureSessionMeta struct {
	ID             string                 `json:"id"`
	RequestBodies  bool                   `json:"request_bodies,omitempty"`
	RequestHeaders bool                   `json:"request_headers,omitempty"`
	PacketCapture  *PacketCaptureSettings `json:"packet_capture,omitempty"`
	Owner         int                    `json:"owner"`
	ChannelID     int                    `json:"channel_id"`
	StartedAt     time.Time              `json:"started_at"`
	EndsAt        time.Time              `json:"ends_at"`
	EndedAt       *time.Time             `json:"ended_at,omitempty"`
	State         string                 `json:"state"`
	EndReason     string                 `json:"end_reason,omitempty"`
}

type captureRecordMeta struct {
	ID         string         `json:"id"`
	SessionID  string         `json:"session_id"`
	RequestID  string         `json:"request_id"`
	ChannelID  int            `json:"channel_id"`
	Attempt    int            `json:"attempt"`
	StartedAt  time.Time      `json:"started_at"`
	FinishedAt *time.Time     `json:"finished_at,omitempty"`
	State      string         `json:"state"`
	StopReason string         `json:"stop_reason,omitempty"`
	Bytes      int64          `json:"bytes"`
	Failure    string         `json:"failure,omitempty"`
	Timings    map[string]any `json:"timings"`
}

type captureSession struct {
	meta    captureSessionMeta
	dir     string
	packets *sessionPacketCapture
}

type outboundCapture struct {
	events     *captureEventIndex
	session    *captureSession
	meta       captureRecordMeta
	path       string
	file       *os.File
	mu         sync.Mutex
	closed     bool
	bytes      int64
	writeErr   error
	stopReason string
}

type CaptureActiveSession struct {
	SessionID string    `json:"session_id"`
	ChannelID int       `json:"channel_id"`
	StartedAt time.Time `json:"started_at"`
	EndsAt    time.Time `json:"ends_at"`
}

type CaptureSessionSummary struct {
	ID                 string                 `json:"id"`
	ChannelID          int                    `json:"channel_id"`
	StartedAt          time.Time              `json:"started_at"`
	EndsAt             time.Time              `json:"ends_at"`
	EndedAt            *time.Time             `json:"ended_at,omitempty"`
	State              string                 `json:"state"`
	EndReason          string                 `json:"end_reason,omitempty"`
	RequestCount       int                    `json:"request_count"`
	Bytes              int64                  `json:"bytes"`
	PacketCapture      *PacketCaptureSettings `json:"packet_capture,omitempty"`
	PacketCaptureState string                 `json:"packet_capture_state,omitempty"`
	KeyLogState        string                 `json:"tls_key_log_state,omitempty"`
}

type CaptureRecord struct {
	ID         string         `json:"id"`
	RequestID  string         `json:"request_id"`
	ChannelID  int            `json:"channel_id"`
	Attempt    int            `json:"attempt"`
	StartedAt  time.Time      `json:"started_at"`
	FinishedAt *time.Time     `json:"finished_at,omitempty"`
	State      string         `json:"state"`
	StopReason string         `json:"stop_reason,omitempty"`
	Bytes      int64          `json:"bytes"`
	Failure    string         `json:"failure,omitempty"`
	Timings    map[string]any `json:"timings"`
}

type CaptureStorage struct {
	UsedBytes      int64 `json:"used_bytes"`
	AvailableBytes int64 `json:"available_bytes"`
	TotalBytes     int64 `json:"total_bytes"`
}

type CaptureStatus struct {
	Active     *CaptureActiveSession   `json:"active"`
	Sessions   []CaptureSessionSummary `json:"sessions"`
	Storage    CaptureStorage          `json:"storage"`
	MaxMinutes int                     `json:"max_minutes"`
}

var captureState struct {
	sync.Mutex
	session *captureSession
	writers map[string]int
}

var captureMetadataMu sync.Mutex
var ErrCaptureSessionBusy = errors.New("capture session still active or writing")

func (s *captureSession) releaseWriter() {
	captureState.Lock()
	defer captureState.Unlock()
	id := s.meta.ID
	captureState.writers[id]--
	if captureState.writers[id] == 0 {
		delete(captureState.writers, id)
	}
}

func DeleteOutboundCaptureSession(id string) error {
	if !safeCaptureName(id) || strings.HasPrefix(id, ".") {
		return os.ErrNotExist
	}
	root, err := ensureCaptureRoot()
	if err != nil {
		return err
	}
	captureState.Lock()
	defer captureState.Unlock()
	expireActiveCaptureLocked(time.Now())
	if (captureState.session != nil && captureState.session.meta.ID == id) || captureState.writers[id] != 0 || !captureMetadataMu.TryLock() {
		return ErrCaptureSessionBusy
	}
	defer captureMetadataMu.Unlock()
	rootDir, err := os.OpenRoot(root)
	if err != nil {
		return err
	}
	defer rootDir.Close()
	info, err := rootDir.Lstat(id)
	if err != nil || !info.IsDir() {
		return os.ErrNotExist
	}
	marker := filepath.Join(id, captureSessionFile)
	info, err = rootDir.Lstat(marker)
	if err != nil || !info.Mode().IsRegular() {
		return os.ErrNotExist
	}
	raw, err := rootDir.ReadFile(marker)
	var meta captureSessionMeta
	if err != nil || base.Unmarshal(raw, &meta) != nil || meta.ID != id {
		return os.ErrNotExist
	}
	return rootDir.RemoveAll(id)
}

func captureRoot() string {
	if dir := os.Getenv("NEWAPI_DIAG_CAPTURE_DIR"); dir != "" {
		return dir
	}
	return captureDefaultDir
}

func MaxOutboundCaptureMinutes() int { return outboundCaptureMaxMinutes }

func ensureCaptureRoot() (string, error) {
	root := captureRoot()
	if err := os.MkdirAll(root, 0700); err != nil {
		return "", err
	}
	info, err := os.Lstat(root)
	if err != nil {
		return "", err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return "", fmt.Errorf("capture path is not a directory")
	}
	if err := os.Chmod(root, 0700); err != nil {
		return "", err
	}
	return root, nil
}

func safeCaptureName(name string) bool {
	return name != "" && name != "." && name != ".." && filepath.Base(name) == name &&
		!strings.ContainsAny(name, `/\`) && !strings.ContainsRune(name, 0)
}

func writeCaptureJSON(dir, name string, value any) error {
	captureMetadataMu.Lock()
	defer captureMetadataMu.Unlock()
	raw, err := base.Marshal(value)
	if err != nil {
		return err
	}
	temp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	tempName := temp.Name()
	ok := false
	defer func() {
		_ = temp.Close()
		if !ok {
			_ = os.Remove(tempName)
		}
	}()
	if err := temp.Chmod(0600); err != nil {
		return err
	}
	if _, err := temp.Write(raw); err != nil {
		return err
	}
	if err := temp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tempName, filepath.Join(dir, name)); err != nil {
		return err
	}
	ok = true
	return nil
}

func readCaptureSession(dir string) (captureSessionMeta, error) {
	var meta captureSessionMeta
	raw, err := os.ReadFile(filepath.Join(dir, captureSessionFile))
	if err != nil {
		return meta, err
	}
	if err := base.Unmarshal(raw, &meta); err != nil {
		return meta, err
	}
	return meta, nil
}

func sessionSummary(meta captureSessionMeta, dir string, activeID string, activePackets *sessionPacketCapture, now time.Time) CaptureSessionSummary {
	state := meta.State
	if state == "" {
		state = "interrupted"
	}
	if state == "active" {
		switch {
		case activeID == meta.ID:
		case now.After(meta.EndsAt):
			state = "expired"
		default:
			state = "interrupted"
		}
	}
	count, bytes := 0, int64(0)
	if entries, err := os.ReadDir(dir); err == nil {
		for _, entry := range entries {
			if entry.IsDir() {
				continue
			}
			if strings.HasSuffix(entry.Name(), ".http.json") {
				count++
				continue
			}
			if !strings.HasSuffix(entry.Name(), ".sse") {
				continue
			}
			count++
			if info, err := entry.Info(); err == nil {
				bytes += info.Size()
			}
		}
	}
	packetState := ""
	keyLogState := ""
	if meta.PacketCapture != nil {
		var packets *sessionPacketCapture
		if activeID == meta.ID {
			packets = activePackets
		}
		packetState = packetCaptureStatus(dir, packets)
		if info, err := os.Lstat(filepath.Join(dir, tlsKeyLogFile)); err == nil && info.Mode().IsRegular() {
			keyLogState = "ready"
		} else {
			keyLogState = "unavailable"
		}
	}
	return CaptureSessionSummary{
		ID: meta.ID, ChannelID: meta.ChannelID, StartedAt: meta.StartedAt, EndsAt: meta.EndsAt,
		EndedAt: meta.EndedAt, State: state, EndReason: meta.EndReason,
		RequestCount: count, Bytes: bytes,
		PacketCapture: meta.PacketCapture, PacketCaptureState: packetState, KeyLogState: keyLogState,
	}
}

func expireActiveCaptureLocked(now time.Time) *captureSession {
	s := captureState.session
	if s == nil || now.Before(s.meta.EndsAt) {
		return nil
	}
	captureState.session = nil
	s.packets.stop()
	stopTLSKeyLog()
	ended := now
	s.meta.State = "expired"
	s.meta.EndReason = "duration"
	s.meta.EndedAt = &ended
	_ = writeCaptureJSON(s.dir, captureSessionFile, s.meta)
	return s
}

func StartOutboundCapture(owner, channel int, duration time.Duration, requestBodies, requestHeaders bool, packets *PacketCaptureSettings) error {
	if channel <= 0 || duration <= 0 || duration > time.Duration(outboundCaptureMaxMinutes)*time.Minute {
		return errors.New("invalid capture settings")
	}
	var packetFilter []string
	if packets != nil {
		var err error
		packetFilter, err = packets.filter()
		if err != nil {
			return err
		}
	}
	root, err := ensureCaptureRoot()
	if err != nil {
		return err
	}
	now := time.Now()
	captureState.Lock()
	defer captureState.Unlock()
	if old := captureState.session; old != nil {
		captureState.session = nil
		ended := now
		old.meta.State = "stopped"
		old.packets.stop()
		stopTLSKeyLog()
		old.meta.EndReason = "replaced"
		old.meta.EndedAt = &ended
		_ = writeCaptureJSON(old.dir, captureSessionFile, old.meta)
	}
	id := now.Format("20060102-150405.000000")
	dir := filepath.Join(root, id)
	for suffix := 2; ; suffix++ {
		err = os.Mkdir(dir, 0700)
		if err == nil {
			break
		}
		if !os.IsExist(err) {
			return err
		}
		id = now.Format("20060102-150405.000000") + "-" + strconv.Itoa(suffix)
		dir = filepath.Join(root, id)
	}
	meta := captureSessionMeta{
		ID: id, Owner: owner, ChannelID: channel, StartedAt: now,
		EndsAt: now.Add(duration), State: "active", RequestBodies: requestBodies, RequestHeaders: requestHeaders, PacketCapture: packets,
	}
	if err := writeCaptureJSON(dir, captureSessionFile, meta); err != nil {
		_ = os.Remove(dir)
		return err
	}
	s := &captureSession{meta: meta, dir: dir}
	if packets != nil {
		s.packets, err = startSessionPacketCapture(dir, meta.EndsAt, packetFilter)
		if err != nil {
			_ = os.Remove(filepath.Join(dir, packetCaptureFile))
			_ = os.Remove(filepath.Join(dir, captureSessionFile))
			_ = os.Remove(dir)
			return err
		}
		if err := startTLSKeyLog(filepath.Join(dir, tlsKeyLogFile)); err != nil {
			s.packets.stop()
			_ = os.Remove(filepath.Join(dir, packetCaptureFile))
			_ = os.Remove(filepath.Join(dir, captureSessionFile))
			_ = os.Remove(dir)
			return err
		}
	}
	captureState.session = s
	return nil
}

func StopOutboundCapture() error {
	now := time.Now()
	captureState.Lock()
	defer captureState.Unlock()
	s := captureState.session
	captureState.session = nil
	if s == nil {
		return nil
	}
	s.packets.stop()
	stopTLSKeyLog()
	s.meta.State = "stopped"
	s.meta.EndReason = "manual"
	s.meta.EndedAt = &now
	return writeCaptureJSON(s.dir, captureSessionFile, s.meta)
}

func activeCapture(channel int) *captureSession {
	now := time.Now()
	captureState.Lock()
	defer captureState.Unlock()
	if expireActiveCaptureLocked(now) != nil {
		return nil
	}
	s := captureState.session
	if s == nil || s.meta.ChannelID != channel || !now.Before(s.meta.EndsAt) {
		return nil
	}
	return s
}

func captureInactiveReason(s *captureSession) string {
	now := time.Now()
	captureState.Lock()
	defer captureState.Unlock()
	if captureState.session != s {
		return "stopped"
	}
	if !now.Before(s.meta.EndsAt) {
		return "expired"
	}
	return ""
}

func OutboundCaptureStatus() (CaptureStatus, error) {
	root, err := ensureCaptureRoot()
	if err != nil {
		return CaptureStatus{}, err
	}
	now := time.Now()
	captureState.Lock()
	expireActiveCaptureLocked(now)
	var active *CaptureActiveSession
	var activeID string
	var activePackets *sessionPacketCapture
	if s := captureState.session; s != nil {
		activeID = s.meta.ID
		activePackets = s.packets
		active = &CaptureActiveSession{
			SessionID: s.meta.ID, ChannelID: s.meta.ChannelID,
			StartedAt: s.meta.StartedAt, EndsAt: s.meta.EndsAt,
		}
	}
	captureState.Unlock()

	sessions := make([]CaptureSessionSummary, 0)
	entries, err := os.ReadDir(root)
	if err != nil {
		return CaptureStatus{}, err
	}
	for _, entry := range entries {
		if !entry.IsDir() || !safeCaptureName(entry.Name()) {
			continue
		}
		dir := filepath.Join(root, entry.Name())
		meta, err := readCaptureSession(dir)
		if err != nil || meta.ID != entry.Name() {
			continue
		}
		sessions = append(sessions, sessionSummary(meta, dir, activeID, activePackets, now))
	}
	slices.SortFunc(sessions, func(a, b CaptureSessionSummary) int { return b.StartedAt.Compare(a.StartedAt) })
	status := CaptureStatus{
		Active: active, Sessions: sessions, Storage: captureStorageUsage(root),
		MaxMinutes: outboundCaptureMaxMinutes,
	}
	return status, nil
}

func captureStorageUsage(root string) CaptureStorage {
	usage := CaptureStorage{}
	var stat syscall.Statfs_t
	if err := syscall.Statfs(root, &stat); err == nil {
		block := uint64(stat.Bsize)
		usage.TotalBytes = int64(stat.Blocks * block)
		usage.AvailableBytes = int64(stat.Bavail * block)
		usage.UsedBytes = usage.TotalBytes - int64(stat.Bfree*block)
	}
	return usage
}

func OutboundCaptureRecords(sessionID string) ([]CaptureRecord, error) {
	if !safeCaptureName(sessionID) {
		return nil, os.ErrNotExist
	}
	root, err := ensureCaptureRoot()
	if err != nil {
		return nil, err
	}
	dir := filepath.Join(root, sessionID)
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return nil, os.ErrNotExist
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	captureState.Lock()
	activeID := ""
	if s := captureState.session; s != nil && now.Before(s.meta.EndsAt) {
		activeID = s.meta.ID
	}
	captureState.Unlock()
	records := make([]CaptureRecord, 0)
	seen := make(map[string]bool)
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") || entry.Name() == captureSessionFile {
			continue
		}
		var meta captureRecordMeta
		raw, err := os.ReadFile(filepath.Join(dir, entry.Name()))
		if err != nil || base.Unmarshal(raw, &meta) != nil || meta.ID == "" {
			continue
		}
		seen[meta.ID] = true
		records = append(records, captureRecordView(meta, sessionID, activeID, now))
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".sse") {
			continue
		}
		id := strings.TrimSuffix(entry.Name(), ".sse")
		if seen[id] {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			continue
		}
		records = append(records, captureRecordView(captureRecordMeta{
			ID: id, SessionID: sessionID, State: "interrupted", Bytes: info.Size(),
		}, sessionID, activeID, now))
	}
	slices.SortFunc(records, func(a, b CaptureRecord) int { return b.StartedAt.Compare(a.StartedAt) })
	return records, nil
}

func captureRecordView(meta captureRecordMeta, sessionID, activeID string, now time.Time) CaptureRecord {
	state := meta.State
	if state == "" {
		state = "interrupted"
	}
	if state == "capturing" && activeID != sessionID {
		state = "interrupted"
	}
	return CaptureRecord{
		ID: meta.ID, RequestID: meta.RequestID, ChannelID: meta.ChannelID, Attempt: meta.Attempt,
		StartedAt: meta.StartedAt, FinishedAt: meta.FinishedAt, State: state,
		StopReason: meta.StopReason, Bytes: meta.Bytes, Failure: meta.Failure, Timings: meta.Timings,
	}
}

func OpenOutboundCapture(sessionID, recordID, direction string) (*os.File, os.FileInfo, error) {
	if !safeCaptureName(sessionID) || !safeCaptureName(recordID) || strings.HasPrefix(recordID, ".") {
		return nil, nil, os.ErrNotExist
	}
	root, err := ensureCaptureRoot()
	if err != nil {
		return nil, nil, err
	}
	dir := filepath.Join(root, sessionID)
	dirInfo, err := os.Lstat(dir)
	if err != nil || !dirInfo.IsDir() || dirInfo.Mode()&os.ModeSymlink != 0 {
		return nil, nil, os.ErrNotExist
	}
	var extension string
	switch direction {
	case "", "upstream":
		extension = ".sse"
	case "downstream":
		extension = ".downstream"
	case "upstream-events":
		extension = ".sse.events"
	case "downstream-events":
		extension = ".downstream.events"
	case "inbound", "outbound":
		extension = "." + direction + ".body"
	case "inbound-headers":
		extension = ".inbound.headers.json"
	case "outbound-headers":
		extension = ".outbound.headers.json"
	case "response":
		extension = ".response.body"
	case "packets":
		if recordID != "upstream" {
			return nil, nil, os.ErrNotExist
		}
		extension = ".pcap"
	case "keys":
		if recordID != "upstream" {
			return nil, nil, os.ErrNotExist
		}
		extension = ".tls.keys"
	default:
		return nil, nil, os.ErrNotExist
	}
	path := filepath.Join(dir, recordID+extension)
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return nil, nil, os.ErrNotExist
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, nil, err
	}
	return file, info, nil
}

func sanitizeRequestID(id string) string {
	var b strings.Builder
	for _, r := range id {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '.' || r == '_' || r == '-' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
		if b.Len() >= 96 {
			break
		}
	}
	if b.Len() == 0 {
		return "unknown"
	}
	return b.String()
}

func uniqueCaptureFile(dir, base string) (*os.File, string, error) {
	for suffix := 1; ; suffix++ {
		name := base
		if suffix > 1 {
			name = base + "-" + strconv.Itoa(suffix)
		}
		path := filepath.Join(dir, name+".sse")
		file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err == nil {
			return file, name, nil
		}
		if !os.IsExist(err) {
			return nil, "", err
		}
	}
}

func (c *outboundCapture) writeObserved(p []byte, observed time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return
	}
	if c.stopReason == "" {
		c.stopReason = captureInactiveReason(c.session)
	}
	if c.stopReason != "" || c.writeErr != nil {
		return
	}
	n, err := c.file.Write(p)
	c.events.observe(p[:n], "", observed)
	c.bytes += int64(n)
	if err != nil {
		c.writeErr = err
	}
}

type outboundCaptureReader struct {
	source  io.Reader
	capture *outboundCapture
}

func (r *outboundCaptureReader) Read(p []byte) (int, error) {
	n, err := r.source.Read(p)
	if n > 0 {
		r.capture.writeObserved(p[:n], time.Now())
	}
	return n, err
}

type captureBodyReader struct {
	io.Reader
	session *captureSession
}

func (r captureBodyReader) Read(p []byte) (int, error) {
	if captureInactiveReason(r.session) != "" {
		return 0, context.Canceled
	}
	return r.Reader.Read(p)
}

func storeCaptureBody(session *captureSession, filename string, open func() (io.ReadCloser, error)) string {
	if open == nil {
		return "unsupported"
	}
	if captureInactiveReason(session) != "" {
		return "stopped"
	}
	body, err := open()
	if err != nil {
		return "unavailable"
	}
	defer body.Close()
	file, err := os.CreateTemp(session.dir, ".body-*")
	if err != nil {
		return "failed"
	}
	defer os.Remove(file.Name())
	_, copyErr := io.Copy(file, captureBodyReader{Reader: body, session: session})
	closeErr := file.Close()
	if errors.Is(copyErr, context.Canceled) || captureInactiveReason(session) != "" {
		return "stopped"
	}
	if copyErr != nil || closeErr != nil || os.Rename(file.Name(), filepath.Join(session.dir, filename)) != nil {
		return "failed"
	}
	return "saved"
}

func storeCaptureHeaders(session *captureSession, filename string, payload *captureHeadersPayload) string {
	if payload == nil {
		return "unavailable"
	}
	if captureInactiveReason(session) != "" {
		return "stopped"
	}
	if err := writeCaptureJSON(session.dir, filename, payload); err != nil {
		return "failed"
	}
	return "saved"
}

func CaptureOutboundSSE(resp *http.Response) (io.Reader, func(*StreamStatus)) {
	if resp.Request == nil {
		return resp.Body, nil
	}
	t, ok := resp.Request.Context().Value(timingKey{}).(*OutboundTiming)
	media, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if !ok || media != "text/event-stream" || t.capture == nil {
		return resp.Body, nil
	}
	session := t.capture
	captureState.Lock()
	if captureState.session != session || !time.Now().Before(session.meta.EndsAt) {
		captureState.Unlock()
		return resp.Body, nil
	}
	if captureState.writers == nil {
		captureState.writers = make(map[string]int)
	}
	captureState.writers[session.meta.ID]++
	captureState.Unlock()
	started := time.Now()
	requestID := t.requestID()
	baseName := started.Format("20060102-150405.000000") + "-" + sanitizeRequestID(requestID)
	if requestID == "" {
		baseName += "-attempt-" + strconv.Itoa(t.attempt())
	}
	file, name, err := uniqueCaptureFile(session.dir, baseName)
	if err != nil {
		defer session.releaseWriter()
		t.finishCaptureMetadata(nil, "", "open")
		return resp.Body, nil
	}
	meta := captureRecordMeta{
		ID: name, SessionID: session.meta.ID, RequestID: requestID, ChannelID: session.meta.ChannelID,
		Attempt: t.attempt(), StartedAt: started, State: "capturing",
	}
	if t.request != nil {
		captureState.Lock()
		captureState.writers[session.meta.ID]++
		captureState.Unlock()
		if session.meta.RequestBodies {
			t.request.outboundReader = resp.Request.GetBody
		}
		if session.meta.RequestHeaders {
			outboundURL := ""
			if resp.Request.URL != nil {
				outboundURL = resp.Request.URL.String()
			}
			t.request.outboundHeaders = &captureHeadersPayload{
				Method:  resp.Request.Method,
				URL:     outboundURL,
				Host:    resp.Request.Host,
				Headers: resp.Request.Header.Clone(),
			}
		}
		t.request.mu.Lock()
		downstream, openErr := os.OpenFile(filepath.Join(session.dir, name+".downstream"), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		t.request.recordID = name
		t.request.outboundStart = t.start
		t.request.downstreamFile = downstream
		if openErr == nil {
			t.request.downstreamEvents = newCaptureEventIndex(session.dir, name+".downstream", t.start)
		} else {
			t.request.downstreamEventState = "unavailable"
		}
		t.request.downstreamCaptureFailed = openErr != nil
		t.request.mu.Unlock()
	}
	_ = writeCaptureJSON(session.dir, name+".json", meta)
	capture := &outboundCapture{session: session, meta: meta, file: file, path: name + ".sse", events: newCaptureEventIndex(session.dir, name+".sse", t.start)}
	return &outboundCaptureReader{source: resp.Body, capture: capture}, func(status *StreamStatus) {
		capture.finish(t, status)
	}
}

func (c *outboundCapture) finish(t *OutboundTiming, status *StreamStatus) {
	c.mu.Lock()
	if c.stopReason == "" {
		c.stopReason = captureInactiveReason(c.session)
	}
	if c.closed {
		c.mu.Unlock()
		return
	}
	c.closed = true
	defer c.session.releaseWriter()
	closeErr := c.file.Close()
	eventState := c.events.finish()
	c.mu.Unlock()

	state := "incomplete"
	switch {
	case c.writeErr != nil || closeErr != nil:
		state = "error"
	case c.stopReason != "":
		state = "stopped"
	case c.bytes == 0:
		state = "empty"
	case status != nil && status.ResponseOutcome() == string(ResponseOutcomeCompleted):
		state = "completed"
	}
	failure := ""
	if c.writeErr != nil {
		failure = "write"
	} else if closeErr != nil {
		failure = "close"
	}
	c.meta.State = state
	c.meta.StopReason = c.stopReason
	c.meta.Bytes = c.bytes
	c.meta.Failure = failure
	finished := time.Now()
	c.meta.FinishedAt = &finished
	c.meta.Timings = t.finishCaptureMetadata(status, state, failure)
	if t.request != nil && c.session.meta.RequestBodies {
		c.meta.Timings["inbound_body_capture"] = storeCaptureBody(c.session, c.meta.ID+".inbound.body", t.request.inboundReader)
		c.meta.Timings["outbound_body_capture"] = storeCaptureBody(c.session, c.meta.ID+".outbound.body", t.request.outboundReader)
	}
	if t.request != nil && c.session.meta.RequestHeaders {
		c.meta.Timings["inbound_headers_capture"] = storeCaptureHeaders(c.session, c.meta.ID+".inbound.headers.json", t.request.inboundHeaders)
		c.meta.Timings["outbound_headers_capture"] = storeCaptureHeaders(c.session, c.meta.ID+".outbound.headers.json", t.request.outboundHeaders)
	}
	c.meta.Timings["upstream_event_capture"] = eventState
	c.meta.Timings["capture_bytes"] = c.bytes
	c.meta.Timings["capture_state"] = state
	c.meta.Timings["capture_id"] = c.meta.ID
	c.meta.Timings["capture_session"] = c.meta.SessionID
	if c.stopReason != "" {
		c.meta.Timings["capture_stop_reason"] = c.stopReason
	}
	if failure != "" {
		c.meta.Timings["capture_failure"] = failure
	}
	if err := writeCaptureJSON(c.session.dir, c.meta.ID+".json", c.meta); err != nil {
		t.printCaptureFailure("metadata")
	}
}

func (t *OutboundTiming) requestID() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	id, _ := t.fields["request_id"].(string)
	return id
}

func (t *OutboundTiming) attempt() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	attempt, _ := t.fields["attempt"].(int)
	return attempt
}

// finishCaptureMetadata records the terminal facts of one captured stream and
// returns a copy of the timing fields for the sidecar file.
func (t *OutboundTiming) finishCaptureMetadata(status *StreamStatus, state, failure string) map[string]any {
	reason, outcome := "", ""
	if status != nil {
		reason, outcome = string(status.EndReason), status.ResponseOutcome()
	}
	t.mu.Lock()
	t.fields["capture_state"] = state
	t.fields["stream_end_reason"] = reason
	t.fields["stream_outcome"] = outcome
	t.fields["outbound_to_stream_end_ms"] = time.Since(t.start).Milliseconds()
	if t.request != nil {
		maps.Copy(t.fields, t.request.downstreamFields(t.start))
	}
	if failure != "" {
		t.fields["capture_failure"] = failure
	}
	t.print("raw_sse_capture")
	fields := maps.Clone(t.fields)
	t.mu.Unlock()
	if fields == nil {
		return map[string]any{}
	}
	return fields
}

func (t *OutboundTiming) printCaptureFailure(failure string) {
	t.mu.Lock()
	t.fields["capture_failure"] = failure
	fields := maps.Clone(t.fields)
	t.mu.Unlock()
	if raw, err := base.Marshal(fields); err == nil {
		fmt.Printf("OUTBOUND_TIMING raw_sse_capture %s\n", raw)
	}
}
