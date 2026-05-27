// Package sms abstracts the OTP delivery + verification provider so the
// auth subsystem stays decoupled from the upstream service (smssak, Twilio,
// or a built-in mock for development).
package sms

import (
	"context"
	"errors"
	"fmt"
)

// ErrInvalidOTP is returned when the user-supplied code does not match.
var ErrInvalidOTP = errors.New("invalid or expired OTP")

// MessageType selects the delivery channel.
type MessageType string

const (
	TypeSMS      MessageType = "sms"
	TypeWhatsApp MessageType = "whatsapp"
)

// Provider is implemented by every concrete SMS/OTP backend.
//
// SendOTP triggers a one-time code delivery to the given phone.
// VerifyOTP returns nil on success, ErrInvalidOTP on a wrong/expired code,
// and a non-nil error for transport failures.
type Provider interface {
	SendOTP(ctx context.Context, phone string) error
	VerifyOTP(ctx context.Context, phone, code string) error
	Name() string
}

// Config groups the env-driven settings for the smssak provider.
type Config struct {
	Provider  string      // "smssak" | "mock"
	Country   string      // ISO-2 lowercase, e.g. "dz"
	ProjectID string      // smssak project id
	APIKey    string      // smssak API key
	Type      MessageType // "sms" | "whatsapp"
}

// New returns the provider matching cfg.Provider. Falls back to Mock for
// "mock" / unknown values.
func New(cfg Config) (Provider, error) {
	switch cfg.Provider {
	case "smssak":
		if cfg.ProjectID == "" || cfg.APIKey == "" {
			return nil, fmt.Errorf("smssak provider requires SMSSAK_PROJECT_ID and SMSSAK_API_KEY")
		}
		if cfg.Country == "" {
			cfg.Country = "dz"
		}
		if cfg.Type == "" {
			cfg.Type = TypeSMS
		}
		return NewSmssak(cfg), nil
	case "mock", "":
		return NewMock(), nil
	default:
		return nil, fmt.Errorf("unknown SMS provider %q", cfg.Provider)
	}
}
