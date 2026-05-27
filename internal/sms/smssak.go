package sms

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"time"
)

// Smssak public Cloud Run endpoints (extracted from the upstream npm package
// `smssak@1.0.14`, file index.js).
const (
	smssakSendURL   = "https://sendotp-47lvvvrp4a-uc.a.run.app"
	smssakVerifyURL = "https://verifyotp-47lvvvrp4a-uc.a.run.app"
)

// smssakClient is the HTTP-backed Provider for smssak.
type smssakClient struct {
	cfg    Config
	http   *http.Client
	logger *slog.Logger
}

// NewSmssak builds a Provider backed by smssak Cloud Run endpoints.
func NewSmssak(cfg Config) Provider {
	return &smssakClient{
		cfg:    cfg,
		http:   &http.Client{Timeout: 10 * time.Second},
		logger: slog.Default(),
	}
}

func (c *smssakClient) Name() string { return "smssak" }

type smssakSendReq struct {
	Country   string `json:"country"`
	ProjectID string `json:"projectId"`
	Phone     string `json:"phone"`
	Type      string `json:"type"`
}

type smssakVerifyReq struct {
	Country   string `json:"country"`
	Phone     string `json:"phone"`
	ProjectID string `json:"projectId"`
	OTP       string `json:"otp"`
}

func (c *smssakClient) SendOTP(ctx context.Context, phone string) error {
	body, _ := json.Marshal(smssakSendReq{
		Country:   c.cfg.Country,
		ProjectID: c.cfg.ProjectID,
		Phone:     phone,
		Type:      string(c.cfg.Type),
	})
	return c.do(ctx, smssakSendURL, body, "send")
}

func (c *smssakClient) VerifyOTP(ctx context.Context, phone, code string) error {
	body, _ := json.Marshal(smssakVerifyReq{
		Country:   c.cfg.Country,
		Phone:     phone,
		ProjectID: c.cfg.ProjectID,
		OTP:       code,
	})
	if err := c.do(ctx, smssakVerifyURL, body, "verify"); err != nil {
		// smssak returns 4xx on bad codes — surface as ErrInvalidOTP so the
		// auth handler can return a consistent 400.
		var he *httpStatusError
		if asErr(err, &he) && he.status >= 400 && he.status < 500 {
			return ErrInvalidOTP
		}
		return err
	}
	return nil
}

func (c *smssakClient) do(ctx context.Context, url string, body []byte, op string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("smssak %s: build request: %w", op, err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("key", c.cfg.APIKey)

	resp, err := c.http.Do(req)
	if err != nil {
		c.logger.Error("smssak request failed", "op", op, "err", err)
		return fmt.Errorf("smssak %s: %w", op, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return nil
	}

	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<10))
	c.logger.Warn("smssak non-2xx",
		"op", op, "status", resp.StatusCode, "body", string(respBody))
	return &httpStatusError{status: resp.StatusCode, body: string(respBody)}
}

// httpStatusError carries the upstream status so callers can distinguish
// validation failures (4xx) from transport failures (5xx / network).
type httpStatusError struct {
	status int
	body   string
}

func (e *httpStatusError) Error() string {
	return fmt.Sprintf("smssak http %d: %s", e.status, e.body)
}

// asErr is a tiny helper around errors.As without importing errors at every
// call-site (keeps the file self-contained for review).
func asErr(err error, target **httpStatusError) bool {
	if err == nil {
		return false
	}
	he, ok := err.(*httpStatusError)
	if !ok {
		return false
	}
	*target = he
	return true
}
