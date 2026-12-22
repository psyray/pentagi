package providers

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"pentagi/pkg/database"
	"pentagi/pkg/graphiti"

	"github.com/sirupsen/logrus"
)

const (
	graphitiOutboxFetchLimit      = 20
	graphitiOutboxMaxErrorChars   = 500
	graphitiOutboxInsertTimeout   = 5 * time.Second
	graphitiOutboxQueueLogTimeout = 5 * time.Second
)

// enqueueGraphitiOutbox persists messages before any HTTP attempt. The
// RunGraphitiOutbox runner drains them in id order (one head per group), so a
// Graphiti restart or an HTTP failure never drops an episode.
func (fp *flowProvider) enqueueGraphitiOutbox(ctx context.Context, groupID string, messages []graphiti.Message) error {
	if fp.db == nil {
		return fmt.Errorf("graphiti outbox requires a database")
	}

	insertCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), graphitiOutboxInsertTimeout)
	defer cancel()

	fp.graphitiOutboxMx.Lock()
	defer fp.graphitiOutboxMx.Unlock()

	for _, m := range messages {
		eventAt := m.Timestamp
		if eventAt.IsZero() {
			eventAt = time.Now()
		}
		if _, err := fp.db.CreateGraphitiOutboxMessage(insertCtx, database.CreateGraphitiOutboxMessageParams{
			FlowID:            fp.flowID,
			GroupID:           groupID,
			Name:              m.Name,
			Author:            m.Author,
			Content:           m.Content,
			SourceDescription: m.SourceDescription,
			EventAt:           eventAt,
		}); err != nil {
			logrus.WithError(err).
				WithField("group_id", groupID).
				WithField("name", m.Name).
				Warn("failed to enqueue graphiti outbox message")

			return err
		}
	}

	return nil
}

// RunGraphitiOutbox drains the durable outbox until ctx is cancelled. It is
// started by the server main loop next to the other background services.
func (pc *providerController) RunGraphitiOutbox(ctx context.Context) {
	if pc == nil || pc.cfg == nil || pc.db == nil || pc.graphitiClient == nil || !pc.graphitiClient.IsEnabled() {
		return
	}
	if !pc.cfg.GraphitiOutboxEnabled {
		return
	}

	poll := time.Duration(pc.cfg.GraphitiOutboxPollMs) * time.Millisecond
	if poll < 100*time.Millisecond {
		poll = time.Second
	}

	logInterval := time.Duration(pc.cfg.GraphitiQueueLogIntervalSeconds) * time.Second
	if logInterval < 0 {
		logInterval = 0
	}
	var lastStateLog time.Time

	ticker := time.NewTicker(poll)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			pc.processGraphitiOutbox(ctx)
			if logInterval > 0 && time.Since(lastStateLog) >= logInterval {
				pc.logGraphitiIngestionState(ctx)
				lastStateLog = time.Now()
			}
		}
	}
}

func (pc *providerController) processGraphitiOutbox(ctx context.Context) {
	rows, err := pc.db.GetReadyGraphitiOutboxMessages(ctx, graphitiOutboxFetchLimit)
	if err != nil {
		if ctx.Err() == nil {
			logrus.WithError(err).Debug("failed to read graphiti outbox")
		}
		return
	}

	for _, row := range rows {
		if ctx.Err() != nil {
			return
		}
		pc.sendGraphitiOutboxRow(ctx, row)
	}
}

func (pc *providerController) sendGraphitiOutboxRow(ctx context.Context, row database.GraphitiOutbox) {
	timeout := time.Duration(pc.cfg.GraphitiTimeout) * time.Second
	if timeout <= 0 {
		timeout = 30 * time.Second
	}

	sendCtx, cancel := context.WithTimeout(ctx, timeout)
	err := pc.graphitiClient.AddMessages(sendCtx, graphiti.AddMessagesRequest{
		GroupID: row.GroupID,
		Messages: []graphiti.Message{{
			Content:           row.Content,
			Author:            row.Author,
			Timestamp:         row.EventAt,
			Name:              row.Name,
			SourceDescription: row.SourceDescription,
		}},
	})
	cancel()

	if err == nil {
		delCtx, cancelDel := context.WithTimeout(context.WithoutCancel(ctx), graphitiOutboxInsertTimeout)
		defer cancelDel()
		if derr := pc.db.DeleteGraphitiOutboxMessage(delCtx, row.ID); derr != nil {
			logrus.WithError(derr).
				WithField("outbox_id", row.ID).
				WithField("group_id", row.GroupID).
				Warn("failed to delete sent graphiti outbox message")
		}
		return
	}

	maxAttempts := pc.cfg.GraphitiOutboxMaxAttempts
	if maxAttempts <= 0 {
		maxAttempts = 8
	}
	base := time.Duration(pc.cfg.GraphitiOutboxRetryBaseSeconds) * time.Second
	if base <= 0 {
		base = 5 * time.Second
	}
	maxDelay := time.Duration(pc.cfg.GraphitiOutboxRetryMaxSeconds) * time.Second
	if maxDelay <= 0 {
		maxDelay = 300 * time.Second
	}

	attempts := row.Attempts + 1
	nextAttemptAt := time.Now().Add(graphitiOutboxBackoff(attempts, base, maxDelay))
	lastError := truncateUTF8(err.Error(), graphitiOutboxMaxErrorChars)

	updateCtx, cancelUpdate := context.WithTimeout(context.WithoutCancel(ctx), graphitiOutboxInsertTimeout)
	defer cancelUpdate()
	updated, ferr := pc.db.FailGraphitiOutboxMessage(updateCtx, database.FailGraphitiOutboxMessageParams{
		ID:            row.ID,
		LastError:     sql.NullString{String: lastError, Valid: true},
		MaxAttempts:   int32(maxAttempts),
		NextAttemptAt: nextAttemptAt,
	})
	if ferr != nil {
		logrus.WithError(ferr).
			WithField("outbox_id", row.ID).
			WithField("group_id", row.GroupID).
			Warn("failed to record graphiti outbox failure")
		return
	}

	fields := logrus.Fields{
		"outbox_id":       row.ID,
		"group_id":        row.GroupID,
		"name":            row.Name,
		"attempts":        updated.Attempts,
		"status":          updated.Status,
		"next_attempt_at": updated.NextAttemptAt,
	}
	if updated.Status == "dead" {
		logrus.WithError(err).WithFields(fields).Error("graphiti outbox message moved to dead letter")
	} else {
		logrus.WithError(err).WithFields(fields).Warn("graphiti outbox message send failed, will retry")
	}
}

func (pc *providerController) logGraphitiIngestionState(ctx context.Context) {
	qctx, cancel := context.WithTimeout(ctx, graphitiOutboxQueueLogTimeout)
	q, qerr := pc.graphitiClient.GetQueueSize(qctx)
	cancel()

	stats, serr := pc.db.GetGraphitiOutboxStats(ctx)
	if qerr != nil && serr != nil {
		return
	}

	fields := logrus.Fields{}
	if qerr == nil {
		fields["queue_size"] = q.QueueSize
		fields["processing_count"] = q.ProcessingCount
		fields["dropped_total"] = q.DroppedTotal
		fields["active_groups"] = q.ActiveGroups
	} else {
		fields["queue_error"] = qerr.Error()
	}
	if serr == nil {
		fields["outbox_pending"] = stats.Pending
		fields["outbox_dead"] = stats.Dead
	} else if qerr == nil {
		fields["outbox_error"] = serr.Error()
	}

	logrus.WithFields(fields).Info("graphiti ingestion state")
}

func graphitiOutboxBackoff(attempts int32, base, maxDelay time.Duration) time.Duration {
	if attempts < 1 {
		attempts = 1
	}
	shift := attempts - 1
	if shift > 20 {
		shift = 20
	}
	delay := base * time.Duration(1<<shift)
	if delay <= 0 || delay > maxDelay {
		return maxDelay
	}

	return delay
}
