// Package sitevpn defines the private control socket used by the station VPN connector.
package sitevpn

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"time"
)

const SocketEnv = "N9E_SITE_VPN_SOCKET"

type Status struct {
	Enabled   bool   `json:"enabled"`
	State     string `json:"state"`
	SiteID    string `json:"siteId,omitempty"`
	ExpiresAt string `json:"expiresAt,omitempty"`
	Problem   string `json:"problem,omitempty"`
}

type PairRequest struct {
	Code string `json:"code"`
}

type Reply struct {
	Status Status `json:"status"`
	Error  string `json:"error,omitempty"`
}

func Call(ctx context.Context, socket string, pair *PairRequest) (Status, error) {
	tr := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", socket)
		},
	}
	defer tr.CloseIdleConnections()
	client := &http.Client{
		Transport:     tr,
		Timeout:       15 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	method, endpoint := http.MethodGet, "http://connector/status"
	var body io.Reader
	if pair != nil {
		data, err := json.Marshal(pair)
		if err != nil {
			return Status{}, err
		}
		method, endpoint, body = http.MethodPost, "http://connector/pair", bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint, body)
	if err != nil {
		return Status{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := client.Do(req)
	if err != nil {
		return Status{}, errors.New("connector_unavailable")
	}
	defer res.Body.Close()
	var reply Reply
	if err := json.NewDecoder(io.LimitReader(res.Body, 4096)).Decode(&reply); err != nil {
		return Status{}, errors.New("connector_unavailable")
	}
	if res.StatusCode != http.StatusOK {
		switch reply.Error {
		case "invalid_code", "enrollment_rejected", "gva_unavailable", "site_mismatch", "storage_error", "operation_pending":
			return reply.Status, errors.New(reply.Error)
		default:
			return reply.Status, errors.New("connector_unavailable")
		}
	}
	return reply.Status, nil
}
