package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/ccfos/nightingale/v6/models"
	"github.com/ccfos/nightingale/v6/pkg/sitevpn"
)

type Platform20Provider struct{}

func (*Platform20Provider) Ident() string { return models.RequestTypePlatform20 }

func (*Platform20Provider) Check(c *models.NotifyChannelConfig) error {
	if c == nil || c.Ident != models.RequestTypePlatform20 || c.RequestType != models.RequestTypePlatform20 {
		return errors.New("2.0 platform push requires its dedicated channel type")
	}
	return platform20Config(c).Verify(c.Enable)
}

func platform20Config(c *models.NotifyChannelConfig) *models.Platform20RequestConfig {
	if c == nil || c.RequestConfig == nil {
		return nil
	}
	return c.RequestConfig.Platform20RequestConfig
}

func (*Platform20Provider) Notify(ctx context.Context, req *NotifyRequest) *NotifyResult {
	// The interactive channel test must never create deliveries for later.
	return notifyPlatform20(ctx, req, nil)
}

func notifyPlatform20(ctx context.Context, req *NotifyRequest, enqueue func(*models.AlertCurEvent, []byte) error) *NotifyResult {
	if req == nil || req.HttpClient == nil {
		return &NotifyResult{Err: errors.New("2.0 platform push requires an HTTP client")}
	}
	cfg := platform20Config(req.Config)
	if err := cfg.Verify(true); err != nil {
		return &NotifyResult{Err: err}
	}
	endpoint := strings.TrimSpace(cfg.Endpoint)
	target, _ := url.Parse(endpoint)
	result := &NotifyResult{Target: target.Host}

	retries, sleep := nativeRetrySettings(nil)
	var sent, skipped int
	for _, event := range req.Events {
		if event == nil || (event.Severity != 1 && event.Severity != 2) {
			skipped++
			continue
		}
		body, err := json.Marshal(platform20Payload(event))
		if err == nil {
			err = sendPlatform20(ctx, req.HttpClient, cfg, body, retries, sleep)
			if err != nil && enqueue != nil && retryablePlatform20(err) {
				if queueErr := enqueue(event, body); queueErr != nil {
					err = fmt.Errorf("%w (could not persist retry: %v)", err, queueErr)
				} else {
					err = fmt.Errorf("%w %s", err, Platform20Queued)
				}
			}
		}
		if err != nil {
			result.Err = errors.Join(result.Err, fmt.Errorf("2.0 platform push event %d: %w", event.Id, err))
			continue
		}
		sent++
	}
	result.Response = fmt.Sprintf("GVA accepted %d events; %d skipped", sent, skipped)
	return result
}

func sendPlatform20(ctx context.Context, httpClient *http.Client, cfg *models.Platform20RequestConfig, body []byte, retries int, sleep time.Duration) error {
	client := *httpClient
	endpoint, token := strings.TrimSpace(cfg.Endpoint), strings.TrimSpace(cfg.Token)
	target, err := url.Parse(endpoint)
	if err != nil {
		return err
	}
	// Both initial sends and deferred retries must use the connector, including
	// channels still configured with the former HTTPS gateway URL.
	if sitevpn.IsAlertEndpoint(target) {
		vpn, err := sitevpn.AlertClient(ctx)
		if err != nil {
			return err
		}
		client = *vpn
		defer client.CloseIdleConnections()
		target.Scheme = "http"
		endpoint = target.String()
	}
	// A redirect is not an acknowledgment and must not forward the site token.
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	_, err = doWithRetry(ctx, &client, retries, sleep, func(ctx context.Context) (*http.Request, error) {
		r, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
		if err != nil {
			return nil, err
		}
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Authorization", "Bearer "+token)
		return r, nil
	}, func(response *nativeResponse) (bool, error) {
		if response.StatusCode == http.StatusNoContent {
			return false, nil
		}
		// A remote response body may reflect the bearer token or event contents.
		return response.StatusCode == http.StatusTooManyRequests || response.StatusCode/100 == 5,
			&HTTPStatusError{StatusCode: response.StatusCode}
	})
	return err
}

func retryablePlatform20(err error) bool {
	var status *HTTPStatusError
	return !errors.As(err, &status) || status.StatusCode == http.StatusTooManyRequests || status.StatusCode/100 == 5
}

// Only send the fields consumed by GVA's Nightingale alert ingest API.
func platform20Payload(event *models.AlertCurEvent) map[string]interface{} {
	tags := make(map[string]string, 5)
	for _, label := range []string{"device_name", "device_type", "hostname", "ident", "instance"} {
		if value := event.TagsMap[label]; value != "" {
			tags[label] = value
			continue
		}
		for _, tag := range event.TagsJSON {
			name, value, ok := strings.Cut(tag, "=")
			if ok && name == label && value != "" {
				tags[label] = value
				break
			}
		}
	}
	return map[string]interface{}{
		"id": event.Id, "incident_id": event.IncidentID, "hash": event.Hash, "severity": event.Severity,
		"rule_name": event.RuleName, "rule_note": event.RuleNote, "cate": event.Cate,
		"target_ident": event.TargetIdent, "target_note": event.TargetNote, "trigger_value": event.TriggerValue,
		"first_trigger_time": event.FirstTriggerTime, "trigger_time": event.TriggerTime,
		"last_eval_time": event.LastEvalTime, "recover_time": event.RecoverTime, "is_recovered": event.IsRecovered,
		"tags_map": tags,
		"annotations": map[string]string{
			"summary": event.AnnotationsJSON["summary"], "description": event.AnnotationsJSON["description"],
		},
	}
}
