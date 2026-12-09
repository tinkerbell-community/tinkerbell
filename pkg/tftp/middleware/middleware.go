// Package middleware provides common TFTP middleware for the Tinkerbell TFTP server.
package middleware

import (
	"github.com/go-logr/logr"
	"github.com/pin/tftp/v3"
)

// transferLogging implements tftp.Hook for logging TFTP transfer statistics.
type transferLogging struct {
	log logr.Logger
}

// NewTransferHook returns a tftp.Hook that logs transfer statistics.
func NewTransferHook(log logr.Logger) tftp.Hook {
	return &transferLogging{log: log}
}

// statsFields flattens TransferStats into logr key-value pairs.
func statsFields(stats *tftp.TransferStats) []any {
	return []any{
		"filename", stats.Filename,
		"remoteAddr", stats.RemoteAddr.String(),
		"duration", stats.Duration.String(),
		"datagramsSent", stats.DatagramsSent,
		"datagramsAcked", stats.DatagramsAcked,
		"mode", stats.Mode,
		"tid", stats.Tid,
	}
}

// OnSuccess logs successful TFTP transfers.
func (h *transferLogging) OnSuccess(stats tftp.TransferStats) {
	h.log.Info("tftp transfer successful", statsFields(&stats)...)
}

// OnFailure logs failed TFTP transfers.
func (h *transferLogging) OnFailure(stats tftp.TransferStats, err error) {
	h.log.Error(err, "tftp transfer failed", statsFields(&stats)...)
}
