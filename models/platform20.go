package models

import (
	"encoding/base64"
	"errors"
	"net/url"
	"strings"

	"github.com/ccfos/nightingale/v6/pkg/sitevpn"
)

const RequestTypePlatform20 = "platform20"

type Platform20RequestConfig struct {
	Endpoint string `json:"endpoint"`
	Token    string `json:"token"`
}

func (c *Platform20RequestConfig) Verify(enabled bool) error {
	if c == nil {
		if enabled {
			return errors.New("2.0 platform push requires a GVA endpoint and site token")
		}
		return nil
	}
	endpoint, token := strings.TrimSpace(c.Endpoint), strings.TrimSpace(c.Token)
	if enabled || endpoint != "" {
		parsed, err := url.Parse(endpoint)
		if err != nil || parsed.Hostname() == "" ||
			parsed.User != nil || parsed.RawQuery != "" || parsed.ForceQuery || parsed.Fragment != "" ||
			!strings.HasSuffix(parsed.Path, "/site-control/alerts/ingest") ||
			(parsed.Scheme != "https" && !(parsed.Scheme == "http" && sitevpn.IsAlertEndpoint(parsed))) {
			return errors.New("2.0 platform push requires an HTTPS GVA URL or an HTTP VPN gateway ingest URL on port 9444")
		}
	}
	if enabled || token != "" {
		raw, err := base64.RawURLEncoding.Strict().DecodeString(token)
		if err != nil || len(raw) != 32 || len(token) != base64.RawURLEncoding.EncodedLen(32) {
			return errors.New("2.0 platform push requires the site alert token issued by GVA")
		}
	}
	return nil
}
