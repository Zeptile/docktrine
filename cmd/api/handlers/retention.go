package handlers

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"time"

	"github.com/Zeptile/docktrine/internal/logger"
)

// DefaultAuditRetentionDays is how long the audit log keeps events unless
// DOCKTRINE_AUDIT_RETENTION_DAYS says otherwise (0 keeps them forever).
const DefaultAuditRetentionDays = 365

func auditRetentionFromEnv() int {
	v := os.Getenv("DOCKTRINE_AUDIT_RETENTION_DAYS")
	if v == "" {
		return DefaultAuditRetentionDays
	}
	days, err := strconv.Atoi(v)
	if err != nil || days < 0 {
		logger.Warn("Ignoring DOCKTRINE_AUDIT_RETENTION_DAYS=" + v + ": not a number of days")
		return DefaultAuditRetentionDays
	}
	return days
}

// StartAuditRetention prunes the audit log once at start, then daily.
func (h *Handler) StartAuditRetention(ctx context.Context) {
	h.auditRetentionDays = auditRetentionFromEnv()
	if h.auditRetentionDays == 0 {
		logger.Info("Audit log retention: forever")
		return
	}
	prune := func() {
		cutoff := time.Now().AddDate(0, 0, -h.auditRetentionDays)
		n, err := h.db.PruneAudit(cutoff)
		if err != nil {
			logger.Error(err, "Failed to prune the audit log")
		} else if n > 0 {
			logger.Info(fmt.Sprintf("Pruned %d audit events older than %d days", n, h.auditRetentionDays))
		}
	}
	prune()
	go func() {
		t := time.NewTicker(24 * time.Hour)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				prune()
			}
		}
	}()
}
