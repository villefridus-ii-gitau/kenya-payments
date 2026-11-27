package gateway

import (
	"fmt"
	"net/url"
	"strings"
)

// Config validation is called by payments.New before any network client is
// used. Constructors remain infallible for backwards compatibility and for
// offline work (for example enum validation tests), but a configured hub must
// fail at construction instead of silently talking to a sandbox or failing on
// the first payment request.

func validEndpoint(raw, field string) error {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u == nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return fmt.Errorf("%s must be an absolute http(s) URL (got %q)", field, raw)
	}
	return nil
}

func (c MpesaConfig) Validate() error {
	if strings.TrimSpace(c.BaseURL) == "" {
		return fmt.Errorf("MpesaConfig.BaseURL is required (a sandbox URL will not be assumed)")
	}
	if err := validEndpoint(c.BaseURL, "MpesaConfig.BaseURL"); err != nil {
		return err
	}
	if strings.TrimSpace(c.ConsumerKey) == "" || strings.TrimSpace(c.ConsumerSecret) == "" {
		return fmt.Errorf("MpesaConfig.ConsumerKey and ConsumerSecret are required")
	}
	if strings.TrimSpace(c.ShortCode) == "" {
		return fmt.Errorf("MpesaConfig.ShortCode is required")
	}
	return nil
}

func (c AirtelConfig) Validate() error {
	if strings.TrimSpace(c.BaseURL) == "" {
		return fmt.Errorf("AirtelConfig.BaseURL is required")
	}
	if err := validEndpoint(c.BaseURL, "AirtelConfig.BaseURL"); err != nil {
		return err
	}
	if c.TokenURL != "" {
		if err := validEndpoint(c.TokenURL, "AirtelConfig.TokenURL"); err != nil {
			return err
		}
	}
	if c.Token == "" && (strings.TrimSpace(c.ClientID) == "" || strings.TrimSpace(c.ClientSecret) == "") {
		return fmt.Errorf("AirtelConfig requires Token or ClientID/ClientSecret")
	}
	return nil
}

func (c CardConfig) Validate() error {
	if strings.TrimSpace(c.Endpoint) == "" {
		return fmt.Errorf("CardConfig.Endpoint is required")
	}
	return validEndpoint(c.Endpoint, "CardConfig.Endpoint")
}
