package common

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"maps"
	"mime"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/netip"
	"os"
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
	defer t.mu.Unlock()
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
		return
	}
	state := "completed"
	if resp == nil {
		state = "error"
	} else {
		media, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
		if media == "text/event-stream" {
			return
		}
	}
	requestID, _ := t.fields["request_id"].(string)
	attempt, _ := t.fields["attempt"].(int)
	id := t.start.Format("20060102-150405.000000000") + "-" + sanitizeRequestID(requestID) + "-" + strconv.Itoa(attempt) + ".http"
	finished := t.headers
	fields := maps.Clone(t.fields)
	fields["summary_only"] = true
	if t.request != nil {
		fields["inbound_request_bytes"] = t.request.inboundBytes
		if !t.request.gatewayEntry.IsZero() {
			fields["gateway_to_route_ready_ms"] = t.request.routeReady.Sub(t.request.gatewayEntry).Milliseconds()
			fields["gateway_to_outbound_ms"] = t.start.Sub(t.request.gatewayEntry).Milliseconds()
		}
	}
	meta := captureRecordMeta{
		ID: id, SessionID: t.capture.meta.ID, RequestID: requestID,
		ChannelID: t.capture.meta.ChannelID, Attempt: attempt, StartedAt: t.start,
		FinishedAt: &finished, State: state, Timings: fields,
	}
	if err := writeCaptureJSON(t.capture.dir, id+".json", meta); err != nil {
		t.fields["capture_failure"] = "metadata"
		t.print("http_summary")
	}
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
