package provider

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/ccfos/nightingale/v6/models"
	nctx "github.com/ccfos/nightingale/v6/pkg/ctx"
	"github.com/ccfos/nightingale/v6/pkg/poster"
	"github.com/toolkits/pkg/logger"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	platform20FirstDelay = 15
	// Stable audit markers for reconciling deferred sends in the event view.
	Platform20Queued    = "(queued for automatic retry)"
	Platform20Delivered = "2.0 自动补送成功"
)

// Platform20Submission never carries a token or a destination URL.
type Platform20Submission struct {
	ChannelID    int64           `json:"channel_id"`
	NotifyRuleID int64           `json:"notify_rule_id"`
	SubID        int64           `json:"sub_id"`
	TargetHash   string          `json:"target_hash"`
	Event        json.RawMessage `json:"event"`
}

func targetFingerprint(cfg *models.Platform20RequestConfig) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(strings.TrimSpace(cfg.Endpoint)+"\x00"+strings.TrimSpace(cfg.Token))))
}

// DeliverPlatform20 is for real rule dispatch only, not interactive test sends.
func DeliverPlatform20(c *nctx.Context, req *NotifyRequest) *NotifyResult {
	return notifyPlatform20(c.Ctx, req, func(event *models.AlertCurEvent, body []byte) error {
		in := Platform20Submission{ChannelID: req.Config.ID, NotifyRuleID: req.NotifyRuleId, SubID: event.SubRuleId, TargetHash: targetFingerprint(platform20Config(req.Config)), Event: body}
		if !c.IsCenter {
			_, err := poster.PostByUrlsWithRespRetry[bool](c.WithCenterApiTimeout(2000), "/v1/n9e/platform20-retries", in, 3, 100*time.Millisecond)
			return err
		}
		return RegisterPlatform20Retry(c, in)
	})
}

func currentDestination(c *nctx.Context, channelID, ruleID int64, fingerprint string) (*models.NotifyChannelConfig, error) {
	ch, err := models.NotifyChannelGet(c, "id = ?", channelID)
	if err != nil {
		return nil, err
	}
	if ch == nil || !ch.Enable || (&Platform20Provider{}).Check(ch) != nil || targetFingerprint(platform20Config(ch)) != fingerprint {
		return nil, nil
	}
	rule, err := models.NotifyRuleGet(c, "id = ?", ruleID)
	if err != nil {
		return nil, err
	}
	if rule != nil && rule.Enable {
		for _, r := range rule.NotifyConfigs {
			if r.ChannelID == channelID {
				return ch, nil
			}
		}
	}
	return nil, nil
}

// RegisterPlatform20Retry handles both local and authenticated engine submissions.
// Rebuild the wire payload at the trust boundary, discarding unrelated fields.
func RegisterPlatform20Retry(c *nctx.Context, in Platform20Submission) error {
	var event models.AlertCurEvent
	if json.Unmarshal(in.Event, &event) != nil || event.Id <= 0 || (event.Severity != 1 && event.Severity != 2) || in.ChannelID <= 0 || in.NotifyRuleID <= 0 {
		return errors.New("invalid platform20 delivery")
	}
	ch, err := currentDestination(c, in.ChannelID, in.NotifyRuleID, in.TargetHash)
	if err != nil {
		return err
	}
	if ch == nil {
		return errors.New("platform20 destination disabled or changed")
	}
	body, err := json.Marshal(platform20Payload(&event))
	if err != nil {
		return err
	}
	key := sha256.Sum256([]byte(fmt.Sprintf("%d/%d/%d/%s/%s", in.ChannelID, in.NotifyRuleID, in.SubID, in.TargetHash, body)))
	now := time.Now().Unix()
	job := models.Platform20Retry{
		DeliveryKey: fmt.Sprintf("%x", key), ChannelID: in.ChannelID, NotifyRuleID: in.NotifyRuleID, SubID: in.SubID,
		TargetHash: in.TargetHash, Payload: string(body), CreatedAt: now, NextAttempt: now + platform20FirstDelay,
	}
	return models.DB(c).Clauses(clause.OnConflict{DoNothing: true}).Create(&job).Error
}

type platform20Worker struct {
	center *nctx.Context
	client func(*models.NotifyChannelConfig) (*http.Client, error)
}

// StartPlatform20Retries returns a wait function, called after canceling c.Ctx.
func StartPlatform20Retries(c *nctx.Context) func() {
	done := make(chan struct{})
	go func() {
		defer close(done)
		w := platform20Worker{center: c, client: models.GetHTTPClient}
		ticker := time.NewTicker(5 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-c.Ctx.Done():
				return
			case <-ticker.C:
				if err := w.drain(time.Now().Unix()); err != nil && c.Ctx.Err() == nil {
					logger.Errorf("platform20 retries: %v", err)
				}
			}
		}
	}()
	return func() { <-done }
}

func (w platform20Worker) drain(now int64) error {
	var jobs []models.Platform20Retry
	db := models.DB(w.center)
	if err := db.Where("next_attempt <= ?", now).Order("next_attempt, delivery_key").Limit(32).Find(&jobs).Error; err != nil {
		return err
	}
	var all error
	for _, job := range jobs {
		if err := w.center.Ctx.Err(); err != nil {
			return err
		}
		// Acquire a bounded lease without holding a DB transaction during I/O.
		lease := max(time.Now().Unix(), now) + 60
		claim := db.Model(&models.Platform20Retry{}).Where("delivery_key = ? AND next_attempt = ?", job.DeliveryKey, job.NextAttempt).Update("next_attempt", lease)
		if claim.Error != nil {
			all = errors.Join(all, claim.Error)
			continue
		}
		if claim.RowsAffected != 1 {
			continue
		}
		job.NextAttempt = lease
		if err := w.deliver(job, now); err != nil {
			all = errors.Join(all, err)
		}
	}
	return all
}

func (w platform20Worker) deliver(job models.Platform20Retry, now int64) error {
	c := w.center
	ch, err := currentDestination(c, job.ChannelID, job.NotifyRuleID, job.TargetHash)
	if err != nil {
		return err
	}
	var event models.AlertCurEvent
	if err := json.Unmarshal([]byte(job.Payload), &event); err != nil {
		return err
	}
	event.SubRuleId = job.SubID
	record := models.NewNotificationRecord(&event, job.NotifyRuleID, models.RequestTypePlatform20, "")
	record.Status = models.NotiStatusFailure
	switch {
	case ch == nil:
		record.Details = "2.0 自动补送已停止，通知规则或接收端已停用或变更"
	case now-job.CreatedAt >= 7*24*3600:
		record.Details = "2.0 自动补送已停止，超过七天仍未送达，请核对中控事件"
	default:
		cfg := platform20Config(ch)
		endpoint, _ := url.Parse(strings.TrimSpace(cfg.Endpoint))
		record.Channel, record.Target = ch.Name, endpoint.Host
		client, err := w.client(ch)
		if err != nil {
			return err
		}
		ctx, cancel := context.WithTimeout(c.Ctx, 15*time.Second)
		defer cancel()
		err = sendPlatform20(ctx, client, cfg, []byte(job.Payload), 0, 0)
		client.CloseIdleConnections()
		if err != nil && retryablePlatform20(err) {
			delay := min(300, platform20FirstDelay<<min(job.Attempts+1, 5))
			return models.DB(c).Model(&models.Platform20Retry{}).Where("delivery_key = ? AND next_attempt = ?", job.DeliveryKey, job.NextAttempt).
				Updates(map[string]interface{}{"attempts": job.Attempts + 1, "next_attempt": max(now, time.Now().Unix()) + int64(delay)}).Error
		}
		if err != nil {
			record.Details = "2.0 自动补送被接收方拒绝: " + err.Error()
		} else {
			record.Status = models.NotiStatusSuccess
			record.Details = Platform20Delivered
		}
	}
	// A lost acknowledgement can cause another delivery. Keep the original
	// incident and timestamps so the receiver can reconcile it idempotently.
	return models.DB(c).Transaction(func(tx *gorm.DB) error {
		del := tx.Where("delivery_key = ? AND next_attempt = ?", job.DeliveryKey, job.NextAttempt).Delete(&models.Platform20Retry{})
		if del.Error != nil || del.RowsAffected != 1 {
			return del.Error
		}
		return tx.Create(record).Error
	})
}
