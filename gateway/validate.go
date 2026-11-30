package gateway

import (
	"fmt"
	"net/netip"
	"net/url"
	"strings"
)

// Config validation is called by payments.New before any network client is
// used. Constructors remain infallible for backwards compatibility and for
// offline work (for example enum validation tests), but a configured hub must
// fail at construction instead of silently talking to a sandbox or failing on
// the first payment request.

func validEndpoint(raw, field string) error {
	u, err := url.Parse(raw)
	if err != nil || !validProviderURL(u) {
		return fmt.Errorf("%s requires an HTTPS URL or a loopback HTTP URL without credentials", field)
	}
	return nil
}

func validProviderURL(u *url.URL) bool {
	if u == nil || u.Hostname() == "" || u.User != nil || u.Fragment != "" || u.Opaque != "" {
		return false
	}
	if u.Scheme == "https" {
		return true
	}
	ip, err := netip.ParseAddr(u.Hostname())
	return u.Scheme == "http" && err == nil && ip.Unmap().IsLoopback()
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
	if c.B2CHakikishaShortCode != "" && !validHakikishaIdentifier(c.B2CHakikishaShortCode) {
		return fmt.Errorf("MpesaConfig.B2CHakikishaShortCode must be numeric")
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
	if c.Paystack {
		if strings.TrimSpace(c.SecretKey) == "" {
			return fmt.Errorf("Paystack requires a secret key")
		}
		for id, secret := range c.PaystackWebhookKeys {
			if !strings.HasPrefix(id, "whk_") || !strings.HasPrefix(secret, "whsec_") || strings.TrimSpace(id) != id || strings.TrimSpace(secret) != secret {
				return fmt.Errorf("Paystack webhook keys require whk_ IDs and whsec_ secrets")
			}
		}
		if c.Endpoint == "" {
			return nil // Use the Paystack initialization endpoint.
		}
	}
	if strings.TrimSpace(c.Endpoint) == "" {
		return fmt.Errorf("CardConfig.Endpoint is required")
	}
	return validEndpoint(c.Endpoint, "CardConfig.Endpoint")
}
