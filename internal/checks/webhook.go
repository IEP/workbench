package checks

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/guregu/null/v6"

	"github.com/IEP/workbench/internal/apperr"
	"github.com/IEP/workbench/internal/domain/entities"
	"github.com/IEP/workbench/internal/ingest/remote"
)

// Webhook deliveries: a JSON POST, signed when the webhook has a secret, retried on a network error,
// a 429 or a 5xx. The server reaches the URL on an owner's behalf, so it is checked like a remote
// import's: http(s), no credentials, and (unless imports.allow_private_hosts) public addresses only,
// checked again as each connection is dialed. Redirects aren't followed.

const (
	// SignatureHeader carries "sha256=" and the hex HMAC-SHA256 of the body, keyed by the secret.
	SignatureHeader = "X-Workbench-Signature"
	// EventHeader carries the payload's event.
	EventHeader     = "X-Workbench-Event"
	deliveryTimeout = 10 * time.Second
	maxURLBytes     = 2048
	maxSecretBytes  = 256
)

// Events a delivery carries.
const (
	EventChanged = "checks.changed"
	EventTest    = "checks.test"
)

// transition is a check whose outcome turned: failing now, or passing again.
type transition struct {
	check entities.DataCheck
	was   entities.CheckStatus
}

// Payload is the JSON body of a delivery.
type Payload struct {
	Event     string         `json:"event"`
	SentAt    time.Time      `json:"sent_at"`
	Workspace PayloadSpace   `json:"workspace"`
	Checks    []PayloadCheck `json:"checks"`
}

// PayloadSpace names the workspace.
type PayloadSpace struct {
	ID   int64  `json:"id"`
	Slug string `json:"slug"`
	Name string `json:"name"`
}

// PayloadCheck is a check whose outcome changed, with its new result.
type PayloadCheck struct {
	ID          int64  `json:"id"`
	Table       string `json:"table"`
	Kind        string `json:"kind"`
	Description string `json:"description"`
	Severity    string `json:"severity"`
	// pass, fail or error; previous_status is "" for a check that hadn't run.
	Status         string            `json:"status"`
	PreviousStatus string            `json:"previous_status"`
	FailingRows    null.Int          `json:"failing_rows"`
	Observed       null.String       `json:"observed"`
	Error          null.String       `json:"error"`
	Sample         []json.RawMessage `json:"sample"`
	RanAt          time.Time         `json:"ran_at"`
}

func payloadCheck(t transition) PayloadCheck {
	c := t.check
	sample := make([]json.RawMessage, 0, len(c.Latest.Sample))
	for _, row := range c.Latest.Sample {
		if json.Valid([]byte(row)) {
			sample = append(sample, json.RawMessage(row))
		}
	}
	return PayloadCheck{
		ID: c.ID, Table: c.Table, Kind: string(c.Kind), Description: Describe(c), Severity: string(c.Severity),
		Status: string(c.Latest.Status), PreviousStatus: string(t.was), FailingRows: c.Latest.FailingRows,
		Observed: c.Latest.Observed, Error: c.Latest.Error, Sample: sample, RanAt: c.Latest.RanAt,
	}
}

// secretContext binds a sealed secret to its workspace's webhook.
func secretContext(workspaceID int64) string { return fmt.Sprintf("check-webhook:%d", workspaceID) }

// Sign is the signature header's value for body under secret.
func Sign(secret string, body []byte) string {
	m := hmac.New(sha256.New, []byte(secret))
	m.Write(body)
	return "sha256=" + hex.EncodeToString(m.Sum(nil))
}

// newClient is the client posting deliveries: no proxy (the check must see the real destination),
// every address checked as it is dialed, no redirects.
func newClient(rule func(net.IP) bool) *http.Client {
	dialer := remote.CheckedDialer(rule)
	return &http.Client{
		Timeout: deliveryTimeout,
		Transport: &http.Transport{
			Proxy:                 nil,
			DialContext:           dialer.DialContext,
			TLSHandshakeTimeout:   deliveryTimeout,
			ResponseHeaderTimeout: deliveryTimeout,
			MaxIdleConns:          2,
			IdleConnTimeout:       30 * time.Second,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

func privateRefusal() error {
	return apperr.Invalid("The webhook URL points at a private address; an administrator can allow that with " +
		"imports.allow_private_hosts = true")
}

// checkURL validates a webhook URL and that its host resolves to addresses the rule allows.
func (s *Service) checkURL(ctx context.Context, raw string) (string, error) {
	u, err := remote.CheckURL(raw)
	if err != nil {
		return "", err
	}
	if len(u) > maxURLBytes {
		return "", apperr.Invalid("The URL is longer than %d bytes", maxURLBytes)
	}
	if s.rule == nil {
		return u, nil
	}
	parsed, err := url.Parse(u)
	if err != nil {
		return "", apperr.Invalid("Not a valid URL")
	}
	host := parsed.Hostname()
	if ip := net.ParseIP(host); ip != nil {
		if !s.rule(ip) {
			return "", privateRefusal()
		}
		return u, nil
	}
	addrs, err := s.lookup(ctx, host)
	if err != nil || len(addrs) == 0 {
		return "", apperr.Invalid("The host %s doesn't resolve", host)
	}
	for _, a := range addrs {
		if !s.rule(a.IP) {
			return "", privateRefusal()
		}
	}
	return u, nil
}

// Webhook is the workspace's webhook; ok false when it has none.
func (s *Service) Webhook(ctx context.Context, access entities.WorkspaceAccess) (entities.CheckWebhook, bool, error) {
	w, err := s.repo.Webhook(ctx, access.WorkspaceID())
	if errors.Is(err, entities.ErrNotFound) {
		return w, false, nil
	}
	return w, err == nil, err
}

// SetWebhook sets the workspace's webhook URL and its secret: keepSecret keeps the current one, else
// secret replaces it ("" for none). An empty URL removes the webhook.
func (s *Service) SetWebhook(ctx context.Context, access entities.WorkspaceAccess, rawURL, secret string, keepSecret bool) (entities.CheckWebhook, bool, error) {
	if strings.TrimSpace(rawURL) == "" {
		if err := s.repo.DeleteWebhook(ctx, access.WorkspaceID()); err != nil {
			return entities.CheckWebhook{}, false, err
		}
		return entities.CheckWebhook{}, false, nil
	}
	u, err := s.checkURL(ctx, rawURL)
	if err != nil {
		return entities.CheckWebhook{}, false, err
	}
	w := entities.CheckWebhook{WorkspaceID: access.WorkspaceID(), URL: u, UpdatedBy: null.IntFrom(access.UserID), UpdatedAt: s.now()}
	if keepSecret {
		old, ok, err := s.Webhook(ctx, access)
		if err != nil {
			return w, false, err
		}
		if ok {
			w.Secret = old.Secret
		}
	} else if secret != "" {
		if len(secret) > maxSecretBytes {
			return w, false, apperr.Invalid("The secret is longer than %d bytes", maxSecretBytes)
		}
		if w.Secret, err = s.box.Seal(secret, secretContext(access.WorkspaceID())); err != nil {
			return w, false, err
		}
	}
	if err := s.repo.PutWebhook(ctx, w); err != nil {
		return w, false, err
	}
	return w, true, nil
}

// TestWebhook posts a test delivery now and returns the webhook with its outcome.
func (s *Service) TestWebhook(ctx context.Context, access entities.WorkspaceAccess) (entities.CheckWebhook, error) {
	w, ok, err := s.Webhook(ctx, access)
	if err != nil {
		return w, err
	}
	if !ok {
		return w, apperr.NotFound("This workspace has no webhook")
	}
	p := Payload{Event: EventTest, Workspace: space(access.Workspace), Checks: []PayloadCheck{}}
	return s.deliver(ctx, w, p, nil), nil
}

func space(ws entities.Workspace) PayloadSpace {
	return PayloadSpace{ID: ws.ID, Slug: ws.Slug, Name: ws.Name}
}

// notify posts checks whose outcome changed to the workspace's webhook, if it has one, in the
// background: retries mustn't hold up a refresh.
func (s *Service) notify(ws entities.Workspace, turned []transition) {
	p := Payload{Event: EventChanged, Workspace: space(ws), Checks: make([]PayloadCheck, len(turned))}
	for i, t := range turned {
		p.Checks[i] = payloadCheck(t)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	s.deliveries.Go(func() {
		w, err := s.repo.Webhook(s.stop, ws.ID)
		if errors.Is(err, entities.ErrNotFound) {
			return
		} else if err != nil {
			s.log.Warn("read check webhook", "workspace_id", ws.ID, "err", err)
			return
		}
		s.deliver(s.stop, w, p, s.retries)
	})
}

// deliver posts p to w, retrying after each wait in retries, and records the outcome.
func (s *Service) deliver(ctx context.Context, w entities.CheckWebhook, p Payload, retries []time.Duration) entities.CheckWebhook {
	status, err := s.post(ctx, w, p)
	for _, wait := range retries {
		if !retry(status, err) || ctx.Err() != nil {
			break
		}
		select {
		case <-time.After(wait):
		case <-ctx.Done():
		}
		if ctx.Err() != nil {
			break
		}
		status, err = s.post(ctx, w, p)
	}
	if ctx.Err() != nil && err != nil {
		return w // stopped by shutdown: not an outcome
	}
	w.DeliveredAt, w.DeliveryStatus, w.DeliveryError = null.TimeFrom(s.now()), null.NewInt(int64(status), status != 0), null.String{}
	if err != nil {
		w.DeliveryError = null.StringFrom(err.Error())
	} else if status < 200 || status > 299 {
		w.DeliveryError = null.StringFrom(fmt.Sprintf("The endpoint answered %d %s", status, http.StatusText(status)))
	}
	if rerr := s.repo.Delivered(context.WithoutCancel(ctx), w); rerr != nil && !errors.Is(rerr, entities.ErrNotFound) {
		s.log.Warn("record webhook delivery", "workspace_id", w.WorkspaceID, "err", rerr)
	}
	s.changed(w.WorkspaceID)
	return w
}

func retry(status int, err error) bool {
	return err != nil || status == http.StatusTooManyRequests || status >= 500
}

// post sends one delivery and returns the HTTP status it got.
func (s *Service) post(ctx context.Context, w entities.CheckWebhook, p Payload) (int, error) {
	p.SentAt = s.now()
	body, err := json.Marshal(p)
	if err != nil {
		return 0, err
	}
	// Checked again: the URL was stored by an older rule, or edited by hand.
	if _, err := remote.CheckURL(w.URL); err != nil {
		return 0, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, w.URL, bytes.NewReader(body))
	if err != nil {
		return 0, apperr.Invalid("Not a valid URL")
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "workbench")
	req.Header.Set(EventHeader, p.Event)
	if w.Secret != "" {
		secret, err := s.box.Open(w.Secret, secretContext(w.WorkspaceID))
		if err != nil {
			return 0, errors.New("the webhook's secret can't be read; set it again")
		}
		req.Header.Set(SignatureHeader, Sign(secret, body))
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return 0, deliveryError(err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	return resp.StatusCode, nil
}

// deliveryError explains a failed delivery without the client's internals.
func deliveryError(err error) error {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return errors.New("the endpoint didn't answer in time")
	}
	if errors.Is(err, remote.ErrPrivate) {
		return privateRefusal()
	}
	var ue *url.Error
	if errors.As(err, &ue) {
		err = ue.Err
	}
	msg := err.Error()
	if i := strings.LastIndex(msg, ": "); i >= 0 && strings.HasPrefix(msg, "dial ") {
		msg = msg[i+2:]
	}
	return errors.New(msg)
}
