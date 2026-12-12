package common

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"maps"
	"mime"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"syscall"
	"time"

	base "github.com/QuantumNous/new-api/common"
)

type timingKey struct{}

type OutboundTiming struct {
	mu                                         sync.Mutex
	start                                      time.Time
	fields                                     map[string]any
	dns, handshake, written, headers, firstSSE time.Time
	dials                                      map[string]time.Time
	capture                                    *captureSession
	request                                    *RequestCapture
	outboundReader                             func() (io.ReadCloser, error)
	outboundHeaders                            *captureHeadersPayload
}

var timingChannel, _ = strconv.Atoi(os.Getenv("NEWAPI_DIAG_CHANNEL_ID"))

func TraceOutbound(req *http.Request, info *RelayInfo, requestCapture *RequestCapture) (*http.Request, *OutboundTiming) {
	if info.ChannelMeta == nil || info.ChannelId <= 0 {
		return req, nil
	}
	capture := (*captureSession)(nil)
	if requestCapture != nil && requestCapture.session.meta.ChannelID == info.ChannelId {
		capture = requestCapture.session
	} else {
		requestCapture = nil
		capture = activeCapture(info.ChannelId)
	}
	if info.ChannelId != timingChannel && capture == nil {
		return req, nil
	}
	now := time.Now()
	t := &OutboundTiming{start: now, capture: capture, request: requestCapture, dials: make(map[string]time.Time), fields: map[string]any{
		"request_id": info.RequestId, "channel_id": info.ChannelId, "attempt": info.RetryIndex + 1,
		"start_to_outbound_ms": now.Sub(info.StartTime).Milliseconds(),
	}}
	if capture != nil {
		if capture.meta.RequestBodies {
			t.outboundReader = req.GetBody
		}
		if capture.meta.RequestHeaders {
			outboundURL := ""
			if req.URL != nil {
				outboundURL = req.URL.String()
			}
			t.outboundHeaders = &captureHeadersPayload{
				Method:  req.Method,
				URL:     outboundURL,
				Host:    req.Host,
				Headers: req.Header.Clone(),
			}
		}
	}
	if req.ContentLength >= 0 && (req.ContentLength > 0 || req.Body == nil || req.Body == http.NoBody) {
		t.fields["outbound_request_bytes"] = req.ContentLength
	}
	trace := &httptrace.ClientTrace{
		DNSStart: func(httptrace.DNSStartInfo) { t.mu.Lock(); defer t.mu.Unlock(); t.dns = time.Now() },
		DNSDone: func(e httptrace.DNSDoneInfo) {
			t.mu.Lock()
			defer t.mu.Unlock()
			if e.Err != nil {
				t.fields["dns_failure"] = connectionFailure(e.Err)
				return
			}
			if !t.dns.IsZero() {
				t.fields["dns_ms"] = time.Since(t.dns).Milliseconds()
			}
			ips := make([]string, 0, len(e.Addrs))
			for _, addr := range e.Addrs {
				if ip, ok := netip.AddrFromSlice(addr.IP); ok {
					ips = append(ips, ip.Unmap().String())
				}
			}
			if len(ips) > 0 {
				t.fields["dns_addresses"] = ips
			}
		},
		ConnectStart: func(network, addr string) { t.mu.Lock(); defer t.mu.Unlock(); t.dials[network+addr] = time.Now() },
		ConnectDone: func(network, addr string, err error) {
			t.mu.Lock()
			defer t.mu.Unlock()
			if err != nil {
				t.fields["tcp_dial_failure"] = connectionFailure(err)
			} else if start, ok := t.dials[network+addr]; ok {
				t.fields["tcp_ms"] = time.Since(start).Milliseconds()
			}
			delete(t.dials, network+addr)
		},
		TLSHandshakeStart: func() { t.mu.Lock(); defer t.mu.Unlock(); t.handshake = time.Now() },
		TLSHandshakeDone: func(state tls.ConnectionState, err error) {
			t.mu.Lock()
			defer t.mu.Unlock()
			if err != nil {
				t.fields["tls_failure"] = connectionFailure(err)
				return
			}
			if !t.handshake.IsZero() {
				t.fields["tls_ms"] = time.Since(t.handshake).Milliseconds()
			}
			t.recordTLS(state)
		},
		GotConn: func(e httptrace.GotConnInfo) {
			t.mu.Lock()
			defer t.mu.Unlock()
			t.fields["connection_reused"] = e.Reused
			delete(t.fields, "remote_peer")
			if conn, ok := e.Conn.(interface{ ConnectionState() tls.ConnectionState }); ok {
				t.recordTLS(conn.ConnectionState())
			} else {
				delete(t.fields, "tls_version")
				delete(t.fields, "tls_cipher")
				delete(t.fields, "tls_alpn")
			}
			delete(t.fields, "tcp_connection_rtt_us")
			delete(t.fields, "tcp_connection_total_retransmits")
			if rtt, retransmits, ok := outboundTCPMetrics(e.Conn); ok {
				t.fields["tcp_connection_rtt_us"] = rtt
				t.fields["tcp_connection_total_retransmits"] = retransmits
			}
			if e.Conn != nil {
				if peer, ok := e.Conn.RemoteAddr().(*net.TCPAddr); ok {
					t.fields["remote_peer"] = net.JoinHostPort(peer.IP.String(), strconv.Itoa(peer.Port))
				}
			}
		},
		GotFirstResponseByte: func() {
			t.mu.Lock()
			defer t.mu.Unlock()
			if _, seen := t.fields["outbound_to_first_response_byte_ms"]; !seen {
				t.fields["outbound_to_first_response_byte_ms"] = time.Since(t.start).Milliseconds()
			}
		},
		WroteRequest: func(e httptrace.WroteRequestInfo) {
			t.mu.Lock()
			defer t.mu.Unlock()
			if e.Err == nil {
				t.written = time.Now()
				t.fields["outbound_to_written_ms"] = t.written.Sub(t.start).Milliseconds()
			}
		},
	}
	ctx := context.WithValue(req.Context(), timingKey{}, t)
	return req.WithContext(httptrace.WithClientTrace(ctx, trace)), t
}

func connectionFailure(err error) string {
	var netErr net.Error
	switch {
	case errors.Is(err, context.Canceled):
		return "canceled"
	case errors.As(err, &netErr) && netErr.Timeout():
		return "timeout"
	case errors.Is(err, syscall.ECONNREFUSED):
		return "refused"
	case errors.Is(err, syscall.ECONNRESET):
		return "reset"
	default:
		return "other"
	}
}

func (t *OutboundTiming) recordTLS(state tls.ConnectionState) {
	if state.Version != 0 {
		t.fields["tls_version"] = tls.VersionName(state.Version)
	}
	if state.CipherSuite != 0 {
		t.fields["tls_cipher"] = tls.CipherSuiteName(state.CipherSuite)
	}
	delete(t.fields, "tls_alpn")
	switch state.NegotiatedProtocol {
	case "h2", "http/1.1":
		t.fields["tls_alpn"] = state.NegotiatedProtocol
	}
}

func (t *OutboundTiming) Headers(resp *http.Response) {
	if t == nil {
		return
	}
	t.mu.Lock()
	t.headers = time.Now()
	if resp != nil {
		t.fields["status"] = resp.StatusCode
		if resp.ProtoMajor > 0 {
			t.fields["http_version"] = fmt.Sprintf("HTTP/%d.%d", resp.ProtoMajor, resp.ProtoMinor)
		}
		if resp.TLS != nil {
			t.recordTLS(*resp.TLS)
		}
		for _, name := range []string{"Request-Id", "X-Request-Id", "X-Amzn-RequestId", "X-Oneapi-Request-Id"} {
			id := resp.Header.Get(name)
			if id != "" && sanitizeRequestID(id) == id {
				t.fields["upstream_request_id"] = id
				t.fields["upstream_request_id_header"] = name
				break
			}
		}
	}
	if resp == nil {
		t.fields["transport_failed"] = true
	}
	if resp != nil {
		t.fields["outbound_to_headers_ms"] = t.headers.Sub(t.start).Milliseconds()
		if !t.written.IsZero() && !t.headers.Before(t.written) {
			t.fields["write_to_headers_ms"] = t.headers.Sub(t.written).Milliseconds()
		}
	}
	t.print("headers")
	if t.capture == nil || captureInactiveReason(t.capture) != "" {
		t.mu.Unlock()
		return
	}
	state := "completed"
	if resp == nil || resp.StatusCode >= 400 {
		state = "error"
	} else {
		media, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
		if media == "text/event-stream" {
			t.mu.Unlock()
			return
		}
	}
	requestID, _ := t.fields["request_id"].(string)
	attempt, _ := t.fields["attempt"].(int)
	finished := t.headers
	fields := maps.Clone(t.fields)
	t.mu.Unlock()

	id := t.start.Format("20060102-150405.000000000") + "-" + sanitizeRequestID(requestID) + "-" + strconv.Itoa(attempt) + ".http"
	fields["summary_only"] = true
	var inboundReader func() (io.ReadCloser, error)
	var inboundHeaders *captureHeadersPayload
	if t.request != nil {
		fields["inbound_request_bytes"] = t.request.inboundBytes
		if !t.request.gatewayEntry.IsZero() {
			fields["gateway_to_route_ready_ms"] = t.request.routeReady.Sub(t.request.gatewayEntry).Milliseconds()
			fields["gateway_to_outbound_ms"] = t.start.Sub(t.request.gatewayEntry).Milliseconds()
		}
		inboundReader = t.request.inboundReader
		inboundHeaders = t.request.inboundHeaders
	}
	if t.capture.meta.RequestBodies {
		fields["inbound_body_capture"] = storeCaptureBody(t.capture, id+".inbound.body", inboundReader)
		fields["outbound_body_capture"] = storeCaptureBody(t.capture, id+".outbound.body", t.outboundReader)
	}
	if t.capture.meta.RequestHeaders {
		fields["inbound_headers_capture"] = storeCaptureHeaders(t.capture, id+".inbound.headers.json", inboundHeaders)
		fields["outbound_headers_capture"] = storeCaptureHeaders(t.capture, id+".outbound.headers.json", t.outboundHeaders)
	}
	meta := captureRecordMeta{
		ID: id, SessionID: t.capture.meta.ID, RequestID: requestID,
		ChannelID: t.capture.meta.ChannelID, Attempt: attempt, StartedAt: t.start,
		FinishedAt: &finished, State: state, Timings: fields,
	}
	if resp != nil && resp.Body != nil {
		if wrapped := wrapHTTPResponseCapture(resp.Body, t.capture, meta); wrapped != nil {
			resp.Body = wrapped
		}
	}
	if err := writeCaptureJSON(t.capture.dir, id+".json", meta); err != nil {
		t.mu.Lock()
		t.fields["capture_failure"] = "metadata"
		t.print("http_summary")
		t.mu.Unlock()
	}
}

type httpResponseCaptureReader struct {
	source   io.ReadCloser
	session  *captureSession
	meta     captureRecordMeta
	file     *os.File
	mu       sync.Mutex
	closed   bool
	bytes    int64
	writeErr error
	stopped  bool
}

func wrapHTTPResponseCapture(body io.ReadCloser, session *captureSession, meta captureRecordMeta) io.ReadCloser {
	captureState.Lock()
	if captureState.session != session || !time.Now().Before(session.meta.EndsAt) {
		captureState.Unlock()
		return nil
	}
	if captureState.writers == nil {
		captureState.writers = make(map[string]int)
	}
	captureState.writers[session.meta.ID]++
	captureState.Unlock()

	file, err := os.OpenFile(filepath.Join(session.dir, meta.ID+".response.body"), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		session.releaseWriter()
		return nil
	}
	return &httpResponseCaptureReader{
		source:  body,
		session: session,
		meta:    meta,
		file:    file,
	}
}

func (r *httpResponseCaptureReader) Read(p []byte) (int, error) {
	n, err := r.source.Read(p)
	if n > 0 {
		r.mu.Lock()
		if !r.closed && !r.stopped && r.writeErr == nil {
			if captureInactiveReason(r.session) != "" {
				r.stopped = true
			} else {
				written, wErr := r.file.Write(p[:n])
				r.bytes += int64(written)
				if wErr != nil {
					r.writeErr = wErr
				}
			}
		}
		r.mu.Unlock()
	}
	if err == io.EOF {
		r.finish()
	}
	return n, err
}

func (r *httpResponseCaptureReader) Close() error {
	r.finish()
	return r.source.Close()
}

func (r *httpResponseCaptureReader) finish() {
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return
	}
	r.closed = true
	closeErr := r.file.Close()
	bytes := r.bytes
	writeErr := r.writeErr
	stopped := r.stopped
	r.mu.Unlock()
	defer r.session.releaseWriter()

	captureResult := "saved"
	switch {
	case writeErr != nil || closeErr != nil:
		captureResult = "failed"
	case stopped:
		captureResult = "stopped"
	case bytes == 0:
		captureResult = "empty"
	}
	r.meta.Bytes = bytes
	now := time.Now()
	r.meta.FinishedAt = &now
	if r.meta.Timings == nil {
		r.meta.Timings = map[string]any{}
	}
	r.meta.Timings["response_body_capture"] = captureResult
	_ = writeCaptureJSON(r.session.dir, r.meta.ID+".json", r.meta)
}

func ObserveOutboundSSE(resp *http.Response, data string) {
	if resp.Request == nil {
		return
	}
	t, ok := resp.Request.Context().Value(timingKey{}).(*OutboundTiming)
	if !ok {
		return
	}
	now := time.Now()
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.headers.IsZero() {
		return
	}
	if t.firstSSE.IsZero() {
		t.firstSSE = now
		t.fields["headers_to_first_sse_ms"] = now.Sub(t.headers).Milliseconds()
		t.print("first_sse")
	}
	if _, seen := t.fields["outbound_to_first_text_ms"]; seen {
		return
	}
	if !hasOutboundVisibleText(data) {
		return
	}
	t.fields["outbound_to_first_text_ms"] = now.Sub(t.start).Milliseconds()
	t.fields["headers_to_first_text_ms"] = now.Sub(t.headers).Milliseconds()
	t.fields["first_sse_to_first_text_ms"] = now.Sub(t.firstSSE).Milliseconds()
	t.print("first_text")
}

func ObserveUpstreamScannerEnd(resp *http.Response) {
	if resp.Request == nil {
		return
	}
	t, ok := resp.Request.Context().Value(timingKey{}).(*OutboundTiming)
	if !ok {
		return
	}
	now := time.Now()
	t.mu.Lock()
	defer t.mu.Unlock()
	t.fields["outbound_to_scanner_end_ms"] = now.Sub(t.start).Milliseconds()
}

func hasOutboundVisibleText(data string) bool {
	var event struct {
		Type    string          `json:"type"`
		Delta   base.RawMessage `json:"delta"`
		Choices []struct {
			Delta struct {
				Content string `json:"content"`
			} `json:"delta"`
		} `json:"choices"`
	}
	if base.UnmarshalJsonStr(data, &event) != nil {
		return false
	}
	switch event.Type {
	case "content_block_delta":
		var delta struct {
			Type string `json:"type"`
			Text string `json:"text"`
		}
		return base.Unmarshal(event.Delta, &delta) == nil && delta.Type == "text_delta" && delta.Text != ""
	case "response.output_text.delta":
		var text string
		return base.Unmarshal(event.Delta, &text) == nil && text != ""
	case "":
		for _, choice := range event.Choices {
			if choice.Delta.Content != "" {
				return true
			}
		}
	}
	return false
}

func (t *OutboundTiming) print(stage string) {
	t.fields["stage"] = stage
	if raw, err := base.Marshal(t.fields); err == nil {
		fmt.Printf("OUTBOUND_TIMING %s\n", raw)
	}
}
