package gateway

import (
	"fmt"
	"net/netip"
	"net/url"
	"strings"
	"time"
)

// Config validation is called by payments.New before any network client is
// used. Constructors remain infallible for backwards compatibility and for
// offline work (for example enum validation tests), but a configured hub must
// fail at construction instead of silently talking to a sandbox or failing on
// the first payment request.
//
// Validation is fail-closed on the mistakes users actually make: padded or
// whitespace-only credentials, non-numeric shortcodes, callback URLs that
// are not HTTPS (or loopback HTTP), base URLs carrying query strings that
// would corrupt endpoint concatenation, and unbounded timeouts.

const maxConfigTimeout = 5 * time.Minute

func validEndpoint(raw, field string) error {
	if raw != strings.TrimSpace(raw) {
		return fmt.Errorf("%s must not have surrounding whitespace", field)
	}
	u, err := url.Parse(raw)
	if err != nil || !validProviderURL(u) {
		return fmt.Errorf("%s requires an HTTPS URL or a loopback HTTP URL without credentials", field)
	}
	return nil
}

// validBaseEndpoint additionally rejects query strings and fragments: a
// base URL is concatenated with endpoint paths, so a query in it would
// silently retarget every call.
func validBaseEndpoint(raw, field string) error {
	if err := validEndpoint(raw, field); err != nil {
		return err
	}
	u, _ := url.Parse(raw)
	if u.RawQuery != "" {
		return fmt.Errorf("%s must not contain a query string", field)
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
	if u.Scheme != "http" {
		return false
	}
	if strings.EqualFold(u.Hostname(), "localhost") {
		return true
	}
	ip, err := netip.ParseAddr(u.Hostname())
	return err == nil && ip.Unmap().IsLoopback()
}

// trimmedField validates a required credential-like field: present, and
// free of surrounding whitespace (which would silently change the secret
// actually sent).
func trimmedField(value, field string) error {
	if strings.TrimSpace(value) == "" {
		return fmt.Errorf("%s is required", field)
	}
	if value != strings.TrimSpace(value) {
		return fmt.Errorf("%s must not have surrounding whitespace", field)
	}
	return nil
}

func optionalEndpoint(value, field string) error {
	if value == "" {
		return nil
	}
	return validEndpoint(value, field)
}

func validTimeout(d time.Duration, field string) error {
	if d < 0 {
		return fmt.Errorf("%s must not be negative", field)
	}
	if d > maxConfigTimeout {
		return fmt.Errorf("%s must not exceed %s", field, maxConfigTimeout)
	}
	return nil
}

func numericShortCode(value string) bool {
	if len(value) < 4 || len(value) > 10 {
		return false
	}
	return strings.Trim(value, "0123456789") == ""
}

func (c MpesaConfig) Validate() error {
	if strings.TrimSpace(c.BaseURL) == "" {
		return fmt.Errorf("MpesaConfig.BaseURL is required (a sandbox URL will not be assumed)")
	}
	if err := validBaseEndpoint(c.BaseURL, "MpesaConfig.BaseURL"); err != nil {
		return err
	}
	if err := trimmedField(c.ConsumerKey, "MpesaConfig.ConsumerKey"); err != nil {
		return err
	}
	if err := trimmedField(c.ConsumerSecret, "MpesaConfig.ConsumerSecret"); err != nil {
		return err
	}
	if err := trimmedField(c.ShortCode, "MpesaConfig.ShortCode"); err != nil {
		return err
	}
	if !numericShortCode(c.ShortCode) {
		return fmt.Errorf("MpesaConfig.ShortCode %q must be numeric", c.ShortCode)
	}
	if err := validTimeout(c.Timeout, "MpesaConfig.Timeout"); err != nil {
		return err
	}
	for _, f := range []struct{ v, name string }{
		{c.CallbackURL, "MpesaConfig.CallbackURL"},
		{c.B2CResultURL, "MpesaConfig.B2CResultURL"},
		{c.B2CTimeoutURL, "MpesaConfig.B2CTimeoutURL"},
		{c.B2BResultURL, "MpesaConfig.B2BResultURL"},
		{c.B2BTimeoutURL, "MpesaConfig.B2BTimeoutURL"},
		{c.ReversalResultURL, "MpesaConfig.ReversalResultURL"},
		{c.ReversalTimeoutURL, "MpesaConfig.ReversalTimeoutURL"},
	} {
		if err := optionalEndpoint(f.v, f.name); err != nil {
			return err
		}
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
	if err := validBaseEndpoint(c.BaseURL, "AirtelConfig.BaseURL"); err != nil {
		return err
	}
	if c.TokenURL != "" {
		if err := validBaseEndpoint(c.TokenURL, "AirtelConfig.TokenURL"); err != nil {
			return err
		}
	}
	if err := validTimeout(c.Timeout, "AirtelConfig.Timeout"); err != nil {
		return err
	}
	// A whitespace-only static token counts as absent, not as a configured
	// credential that bypasses the client-credentials requirement.
	if strings.TrimSpace(c.Token) == "" {
		if err := trimmedField(c.ClientID, "AirtelConfig.ClientID"); err != nil {
			return err
		}
		if err := trimmedField(c.ClientSecret, "AirtelConfig.ClientSecret"); err != nil {
			return err
		}
	} else if err := trimmedField(c.Token, "AirtelConfig.Token"); err != nil {
		return err
	}
	return nil
}

func (c CardConfig) Validate() error {
	if err := validTimeout(c.Timeout, "CardConfig.Timeout"); err != nil {
		return err
	}
	if c.SecretKey != "" && strings.TrimSpace(c.SecretKey) == "" {
		return fmt.Errorf("CardConfig.SecretKey must not be blank")
	}
	if c.WebhookSecret != "" && strings.TrimSpace(c.WebhookSecret) == "" {
		return fmt.Errorf("CardConfig.WebhookSecret must not be blank")
	}
	if c.Paystack {
		if strings.TrimSpace(c.SecretKey) == "" {
			return fmt.Errorf("Paystack requires a secret key")
		}
		if c.SecretKey != strings.TrimSpace(c.SecretKey) {
			return fmt.Errorf("CardConfig.SecretKey must not have surrounding whitespace")
		}
		for id, secret := range c.PaystackWebhookKeys {
			if !strings.HasPrefix(id, "whk_") || len(id) <= len("whk_") ||
				!strings.HasPrefix(secret, "whsec_") || len(secret) <= len("whsec_") ||
				strings.TrimSpace(id) != id || strings.TrimSpace(secret) != secret {
				return fmt.Errorf("Paystack webhook keys require non-empty whk_ IDs and whsec_ secrets")
			}
		}
		if c.Endpoint == "" {
			return nil // Use the Paystack initialization endpoint.
		}
	}
	if strings.TrimSpace(c.Endpoint) == "" {
		return fmt.Errorf("CardConfig.Endpoint is required")
	}
	return validBaseEndpoint(c.Endpoint, "CardConfig.Endpoint")
}
