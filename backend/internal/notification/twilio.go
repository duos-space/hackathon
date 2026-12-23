package notification

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
)

type testTwilio struct {
	account, token string
	transport      http.RoundTripper
}

// TestTwilio only uses the magic sender. Live credentials cannot use it.
// https://www.twilio.com/docs/iam/test-credentials
func TestTwilio(account, token string) (Provider, error) {
	if account == "" && token == "" {
		return nil, nil
	}
	if !regexp.MustCompile("^AC[0-9a-fA-F]{32}$").MatchString(account) || strings.TrimSpace(token) == "" {
		return nil, errors.New("проверьте тестовые настройки телефонии")
	}
	return testTwilio{account, token, http.DefaultTransport}, nil
}

func (p testTwilio) Send(ctx context.Context, channel, phone, message string) Result {
	if !mobile.MatchString(phone) {
		return Result{Status: "failed"}
	}
	form := url.Values{"From": {"+15005550006"}, "To": {phone}}
	resource, prefix := "Messages", "SM"
	switch channel {
	case "sms":
		form.Set("Body", message)
	case "call":
		resource, prefix = "Calls", "CA"
		form.Set("Url", "https://demo.twilio.com/docs/voice.xml")
	default:
		return Result{Status: "failed"}
	}
	endpoint := "https://api.twilio.com/2010-04-01/Accounts/" + p.account + "/" + resource + ".json"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return Result{Status: "failed"}
	}
	req.SetBasicAuth(p.account, p.token)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	// Do not follow redirects or log provider payloads.
	res, err := p.transport.RoundTrip(req)
	if err != nil {
		return Result{Status: "unknown"}
	}
	defer res.Body.Close()
	if res.StatusCode >= 400 && res.StatusCode < 500 && res.StatusCode != 408 {
		return Result{Status: "failed"}
	}
	var reply struct{ SID, Status string }
	if res.StatusCode != http.StatusCreated || json.NewDecoder(io.LimitReader(res.Body, 16384)).Decode(&reply) != nil ||
		!strings.HasPrefix(reply.SID, prefix) || len(reply.SID) != 34 {
		return Result{Status: "unknown"}
	}
	switch reply.Status {
	case "queued", "accepted", "sending", "sent", "ringing", "in-progress":
		return Result{"accepted", reply.SID}
	case "failed", "undelivered", "busy", "no-answer", "canceled":
		return Result{"failed", reply.SID}
	case "delivered", "completed":
		return Result{"delivered", reply.SID}
	default:
		return Result{"unknown", reply.SID}
	}
}
