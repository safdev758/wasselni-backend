package validator

import (
	"fmt"
	"regexp"
	"strings"
)

var algerianPhoneRe = regexp.MustCompile(`^\+213[5-7]\d{8}$`)

type ValidationError struct {
	Field   string `json:"field"`
	Message string `json:"message"`
}

type ValidationErrors []ValidationError

func (ve ValidationErrors) Error() string {
	msgs := make([]string, len(ve))
	for i, e := range ve {
		msgs[i] = fmt.Sprintf("%s: %s", e.Field, e.Message)
	}
	return strings.Join(msgs, "; ")
}

func ValidatePhone(phone string) error {
	if !algerianPhoneRe.MatchString(phone) {
		return fmt.Errorf("invalid Algerian phone number format, expected +213XXXXXXXXX")
	}
	return nil
}

func Required(field, value string) *ValidationError {
	if strings.TrimSpace(value) == "" {
		return &ValidationError{Field: field, Message: "is required"}
	}
	return nil
}

func MinLength(field, value string, min int) *ValidationError {
	if len(strings.TrimSpace(value)) < min {
		return &ValidationError{Field: field, Message: fmt.Sprintf("must be at least %d characters", min)}
	}
	return nil
}
