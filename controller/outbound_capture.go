package controller

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"slices"
	"strconv"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

func RequireOutboundCaptureSession(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	c.Header("X-Content-Type-Options", "nosniff")
	_, signedIn := middleware.GetSessionAuthIdentity(c)
	site := c.GetHeader("Sec-Fetch-Site")
	origin := c.GetHeader("Origin")
	sameOrigin := true
	if origin != "" {
		u, err := url.Parse(origin)
		sameOrigin = err == nil && u.Host == c.Request.Host && (u.Scheme == "http" || u.Scheme == "https")
	}
	if !signedIn || c.GetBool("use_access_token") || c.GetHeader("X-Outbound-Capture") != "1" ||
		(site != "" && site != "same-origin") || !sameOrigin {
		c.AbortWithStatus(http.StatusForbidden)
	}
}

func GetOutboundCapture(c *gin.Context) {
	status, err := relaycommon.OutboundCaptureStatus()
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, status)
}

func GetOutboundCapturePeer(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("channel_id"))
	if err != nil || id <= 0 {
		c.Status(http.StatusBadRequest)
		return
	}
	channel, err := model.GetChannelById(id, false)
	if err != nil {
		c.Status(http.StatusNotFound)
		return
	}
	endpoint, err := url.Parse(channel.GetBaseURL())
	if err != nil || endpoint.Hostname() == "" || channel.GetSetting().Proxy != "" ||
		(endpoint.Scheme != "https" && endpoint.Scheme != "http") {
		common.ApiSuccess(c, nil)
		return
	}
	port := 443
	if endpoint.Scheme == "http" {
		port = 80
	}
	if explicit := endpoint.Port(); explicit != "" {
		port, err = strconv.Atoi(explicit)
		if err != nil || port < 1 || port > 65535 {
			common.ApiSuccess(c, nil)
			return
		}
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 2*time.Second)
	defer cancel()
	addresses, err := net.DefaultResolver.LookupNetIP(ctx, "ip", endpoint.Hostname())
	if err != nil || len(addresses) == 0 {
		common.ApiSuccess(c, nil)
		return
	}
	peer := slices.MinFunc(addresses, netip.Addr.Compare)
	common.ApiSuccess(c, gin.H{"peer": peer.Unmap().String(), "port": port})
}

func SetOutboundCapture(c *gin.Context) {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 1024)
	var request struct {
		ChannelID      int                                `json:"channel_id"`
		Minutes        int                                `json:"minutes"`
		RequestBodies  bool                               `json:"request_bodies"`
		RequestHeaders bool                               `json:"request_headers"`
		PacketCapture  *relaycommon.PacketCaptureSettings `json:"packet_capture"`
	}
	if err := common.DecodeJson(c.Request.Body, &request); err != nil || request.ChannelID <= 0 ||
		request.Minutes < 1 || request.Minutes > relaycommon.MaxOutboundCaptureMinutes() {
		c.Status(http.StatusBadRequest)
		return
	}
	if _, err := model.GetChannelById(request.ChannelID, false); err != nil {
		c.Status(http.StatusNotFound)
		return
	}
	if err := relaycommon.StartOutboundCapture(c.GetInt("id"), request.ChannelID, time.Duration(request.Minutes)*time.Minute, request.RequestBodies, request.RequestHeaders, request.PacketCapture); err != nil {
		common.ApiError(c, err)
		return
	}
	if request.PacketCapture != nil {
		service.CloseUpstreamIdleConnections()
	}
	GetOutboundCapture(c)
}

func StopOutboundCapture(c *gin.Context) {
	if err := relaycommon.StopOutboundCapture(); err != nil {
		common.ApiError(c, err)
		return
	}
	GetOutboundCapture(c)
}

func DeleteOutboundCaptureSession(c *gin.Context) {
	err := relaycommon.DeleteOutboundCaptureSession(c.Param("session_id"))
	switch {
	case err == nil:
		common.ApiSuccess(c, nil)
	case errors.Is(err, relaycommon.ErrCaptureSessionBusy):
		c.Status(http.StatusConflict)
	case errors.Is(err, os.ErrNotExist):
		c.Status(http.StatusNotFound)
	default:
		c.Status(http.StatusInternalServerError)
	}
}

func ListOutboundCaptureRecords(c *gin.Context) {
	records, err := relaycommon.OutboundCaptureRecords(c.Param("session_id"))
	if err != nil {
		c.Status(http.StatusNotFound)
		return
	}
	common.ApiSuccess(c, gin.H{"records": records})
}

func ExportOutboundCapture(c *gin.Context) {
	sessionID, recordID := c.Param("session_id"), c.Param("record_id")
	c.Header("Content-Type", "application/x-ndjson; charset=utf-8")
	c.Header("Content-Disposition", `attachment; filename="capture.jsonl"`)
	c.Header("Content-Security-Policy", "default-src 'none'; sandbox")
	if err := relaycommon.ExportOutboundCapture(c.Writer, sessionID, recordID); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			c.Status(http.StatusNotFound)
			return
		}
		c.Status(http.StatusInternalServerError)
	}
}

func ReadOutboundCapture(c *gin.Context) {	sessionID, recordID := c.Param("session_id"), c.Param("record_id")
	direction := c.Query("direction")
	file, info, err := relaycommon.OpenOutboundCapture(sessionID, recordID, direction)
	if err != nil {
		c.Status(http.StatusNotFound)
		return
	}
	defer file.Close()
	c.Header("Content-Type", "text/plain; charset=utf-8")
	c.Header("Content-Security-Policy", "default-src 'none'; sandbox")
	c.Header("X-Content-Type-Options", "nosniff")
	if direction == "packets" {
		c.Header("Content-Type", "application/octet-stream")
		c.Header("Content-Disposition", `attachment; filename="upstream.pcap"`)
		http.ServeContent(c.Writer, c.Request, "upstream.pcap", info.ModTime(), file)
		return
	}
	if direction == "keys" {
		c.Header("Content-Type", "application/octet-stream")
		c.Header("Content-Disposition", `attachment; filename="upstream.tls.keys"`)
		http.ServeContent(c.Writer, c.Request, "upstream.tls.keys", info.ModTime(), file)
		return
	}
	if c.Query("annotated") == "1" && (direction == "upstream" || direction == "downstream") {
		index, _, indexErr := relaycommon.OpenOutboundCapture(sessionID, recordID, direction+"-events")
		if indexErr != nil {
			c.Status(http.StatusNotFound)
			return
		}
		defer index.Close()
		c.Header("Content-Disposition", `attachment; filename="`+recordID+"."+direction+`.timed-sse.txt"`)
		limit := int64(-1)
		if c.Query("preview") == "1" {
			limit = 512 * 1024
		}
		relaycommon.WriteCaptureEvents(c.Writer, index, file, info.Size(), limit)
		return
	}
	name := recordID + ".sse"
	switch direction {
	case "downstream":
		name = recordID + ".downstream.sse"
	case "inbound", "outbound":
		name = recordID + "." + direction + ".body"
	case "inbound-headers":
		name = recordID + ".inbound.headers.json"
	case "outbound-headers":
		name = recordID + ".outbound.headers.json"
	case "response":
		name = recordID + ".response.body"
	case "upstream-events", "downstream-events":
		name = recordID + "." + direction + ".txt"
	}
	offset, size := int64(0), info.Size()
	if c.Query("offset") != "" {
		var parseErr error
		offset, parseErr = strconv.ParseInt(c.Query("offset"), 10, 64)
		length, lengthErr := strconv.ParseInt(c.Query("length"), 10, 64)
		if (direction != "upstream" && direction != "downstream") || parseErr != nil || lengthErr != nil || offset < 0 || offset > size || length <= 0 || length > size-offset {
			c.Status(http.StatusBadRequest)
			return
		}
		size = length
	}
	c.Header("Content-Disposition", `inline; filename="`+name+`"`)
	if c.Query("preview") == "1" {
		size = min(size, 512*1024)
	}
	http.ServeContent(c.Writer, c.Request, name, info.ModTime(), io.NewSectionReader(file, offset, size))
}
