package router

import (
	"testing"

	"github.com/ccfos/nightingale/v6/models"
)

func TestCompletedPlatform20Retries(t *testing.T) {
	failed := models.NotificationRecord{EventId: 51, SubId: 3, NotifyRuleID: 2, Channel: "2.0平台推送", Target: "example.com", Status: models.NotiStatusFailure, Details: "unexpected status code 503 (queued for automatic retry)"}
	success := failed
	success.Status, success.Details = models.NotiStatusSuccess, "2.0 自动补送成功"
	for _, tc := range []struct {
		name   string
		change func(*models.NotificationRecord)
		want   int
	}{
		{"successful replay", func(*models.NotificationRecord) {}, models.NotiStatusSuccess},
		{"another rule", func(n *models.NotificationRecord) { n.NotifyRuleID++ }, models.NotiStatusFailure},
		{"another subscription", func(n *models.NotificationRecord) { n.SubId++ }, models.NotiStatusFailure},
		{"another target", func(n *models.NotificationRecord) { n.Target = "other" }, models.NotiStatusFailure},
		{"ordinary success", func(n *models.NotificationRecord) { n.Details = "ok" }, models.NotiStatusFailure},
	} {
		t.Run(tc.name, func(t *testing.T) {
			retry := success
			tc.change(&retry)
			for _, records := range [][]*models.NotificationRecord{{&failed, &retry}, {&retry, &failed}} {
				status := completedPlatform20Retries(records)
				if status(&failed) != tc.want || failed.Status != models.NotiStatusFailure {
					t.Fatal("wrong delivery status or mutated audit record")
				}
				other := failed
				other.Details = "permanent error"
				if status(&other) != models.NotiStatusFailure {
					t.Fatal("unrelated failure hidden")
				}
			}
		})
	}
}
