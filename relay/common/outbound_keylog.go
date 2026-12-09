package common

import (
	"io"
	"os"
	"sync"
)

const tlsKeyLogFile = "upstream.tls.keys"

var tlsKeyLog struct {
	sync.Mutex
	file *os.File
}

type tlsKeyLogWriter struct{}

// Write never fails: a missing key log must not break an upstream handshake.
func (tlsKeyLogWriter) Write(p []byte) (int, error) {
	tlsKeyLog.Lock()
	defer tlsKeyLog.Unlock()
	if tlsKeyLog.file != nil {
		_, _ = tlsKeyLog.file.Write(p)
	}
	return len(p), nil
}

var keyLogWriter = tlsKeyLogWriter{}

func TLSKeyLogWriter() io.Writer { return keyLogWriter }

func startTLSKeyLog(path string) error {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0600)
	if err != nil {
		return err
	}
	tlsKeyLog.Lock()
	old := tlsKeyLog.file
	tlsKeyLog.file = file
	tlsKeyLog.Unlock()
	if old != nil {
		_ = old.Close()
	}
	return nil
}

func stopTLSKeyLog() {
	tlsKeyLog.Lock()
	file := tlsKeyLog.file
	tlsKeyLog.file = nil
	tlsKeyLog.Unlock()
	if file != nil {
		_ = file.Close()
	}
}
