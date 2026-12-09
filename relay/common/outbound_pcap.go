package common

import (
	"bufio"
	"context"
	"errors"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const packetCaptureFile = "upstream.pcap"

type PacketCaptureSettings struct {
	Peer string `json:"peer"`
	Port int    `json:"port"`
}

type sessionPacketCapture struct {
	cancel context.CancelFunc
	done   chan struct{}
}

func (p *sessionPacketCapture) stop() {
	if p != nil {
		p.cancel()
		<-p.done
	}
}

func (s PacketCaptureSettings) filter() ([]string, error) {
	peer, err := netip.ParseAddr(s.Peer)
	peer = peer.Unmap()
	if err != nil || peer.Zone() != "" || !peer.IsGlobalUnicast() || s.Port < 1 || s.Port > 65535 {
		return nil, errors.New("Enter a valid TCP peer IP and port")
	}
	return []string{"tcp", "and", "host", peer.String(), "and", "port", strconv.Itoa(s.Port)}, nil
}

func startSessionPacketCapture(dir string, ends time.Time, filter []string) (*sessionPacketCapture, error) {
	file, err := os.CreateTemp(dir, ".packets-*")
	if err != nil {
		return nil, errors.New("Unable to start packet capture")
	}
	ctx, cancel := context.WithDeadline(context.Background(), ends)
	args := []string{"-i", "any", "-p", "-nn", "-s", "4096", "-c", "4096", "-U", "-w", "-"}
	cmd := exec.CommandContext(ctx, "tcpdump", append(args, filter...)...)
	cmd.Env = []string{"LC_ALL=C"}
	cmd.Stdout = file
	cmd.Cancel = func() error { return cmd.Process.Signal(os.Interrupt) }
	cmd.WaitDelay = 2 * time.Second
	stderr, err := cmd.StderrPipe()
	if err == nil {
		err = cmd.Start()
	}
	if err != nil {
		cancel()
		_ = file.Close()
		_ = os.Remove(file.Name())
		return nil, errors.New("Unable to start packet capture")
	}
	capture := &sessionPacketCapture{cancel: cancel, done: make(chan struct{})}
	ready := make(chan struct{}, 1)
	go func() {
		defer close(capture.done)
		defer cancel()
		defer os.Remove(file.Name())
		scanner := bufio.NewScanner(stderr)
		for scanner.Scan() {
			if strings.HasPrefix(strings.TrimPrefix(scanner.Text(), "tcpdump: "), "listening on ") {
				select {
				case ready <- struct{}{}:
				default:
				}
			}
		}
		waitErr := cmd.Wait()
		info, statErr := file.Stat()
		closeErr := file.Close()
		if (waitErr == nil || errors.Is(waitErr, context.Canceled) || errors.Is(waitErr, context.DeadlineExceeded)) && statErr == nil && closeErr == nil && info.Size() > 24 {
			_ = os.Rename(file.Name(), filepath.Join(dir, packetCaptureFile))
		}
	}()
	timer := time.NewTimer(3 * time.Second)
	defer timer.Stop()
	select {
	case <-ready:
		return capture, nil
	case <-capture.done:
	case <-timer.C:
		capture.stop()
	}
	return nil, errors.New("Unable to start packet capture")
}

func packetCaptureStatus(dir string, active *sessionPacketCapture) string {
	if info, err := os.Lstat(filepath.Join(dir, packetCaptureFile)); err == nil && info.Mode().IsRegular() {
		return "ready"
	}
	if active != nil {
		select {
		case <-active.done:
		default:
			return "capturing"
		}
		if info, err := os.Lstat(filepath.Join(dir, packetCaptureFile)); err == nil && info.Mode().IsRegular() {
			return "ready"
		}
	}
	return "unavailable"
}
