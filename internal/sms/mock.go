package sms

import (
	"context"
	"crypto/rand"
	"fmt"
	"log/slog"
	"math/big"
	"sync"
	"time"
)

// mockClient stores OTPs in-memory. It is meant for local development and
// unit tests only; never enable in production (config validation should
// forbid it). The verification code is logged at INFO level so devs can copy
// it from the server output.
type mockClient struct {
	mu    sync.Mutex
	codes map[string]mockEntry
}

type mockEntry struct {
	code      string
	expiresAt time.Time
}

const mockTTL = 5 * time.Minute

// NewMock returns an in-memory development provider.
func NewMock() Provider {
	return &mockClient{codes: make(map[string]mockEntry)}
}

func (m *mockClient) Name() string { return "mock" }

func (m *mockClient) SendOTP(_ context.Context, phone string) error {
	code := generate6()
	m.mu.Lock()
	m.codes[phone] = mockEntry{code: code, expiresAt: time.Now().Add(mockTTL)}
	m.mu.Unlock()
	slog.Info("mock OTP generated", "phone", phone, "code", code)
	return nil
}

func (m *mockClient) VerifyOTP(_ context.Context, phone, code string) error {
	m.mu.Lock()
	entry, ok := m.codes[phone]
	m.mu.Unlock()
	if !ok || time.Now().After(entry.expiresAt) {
		return ErrInvalidOTP
	}
	if entry.code != code {
		return ErrInvalidOTP
	}
	m.mu.Lock()
	delete(m.codes, phone)
	m.mu.Unlock()
	return nil
}

func generate6() string {
	n, err := rand.Int(rand.Reader, big.NewInt(900000))
	if err != nil {
		return "123456"
	}
	return fmt.Sprintf("%06d", n.Int64()+100000)
}
