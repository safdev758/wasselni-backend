package gemini

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	toon "github.com/toon-format/toon-go"
)

type generateRequest struct {
	Contents         []content        `json:"contents"`
	GenerationConfig generationConfig `json:"generationConfig"`
}

type content struct {
	Parts []part `json:"parts"`
}

type part struct {
	Text string `json:"text"`
}

type generationConfig struct {
	ResponseMimeType string  `json:"responseMimeType,omitempty"`
	Temperature      float32 `json:"temperature"`
	MaxOutputTokens  int     `json:"maxOutputTokens"`
}

type generateResponse struct {
	Candidates []struct {
		Content struct {
			Parts []struct {
				Text string `json:"text"`
			} `json:"parts"`
		} `json:"content"`
	} `json:"candidates"`
}

func generateText(apiKey, prompt string, maxTokens int, mimeType string) (string, error) {
	if apiKey == "" {
		return "", fmt.Errorf("gemini API key not configured")
	}
	if maxTokens <= 0 {
		maxTokens = 2048
	}

	cfg := generationConfig{
		Temperature:     0.2,
		MaxOutputTokens: maxTokens,
	}
	if mimeType != "" {
		cfg.ResponseMimeType = mimeType
	}

	reqBody := generateRequest{
		Contents:         []content{{Parts: []part{{Text: prompt}}}},
		GenerationConfig: cfg,
	}

	bodyBytes, err := json.Marshal(reqBody)
	if err != nil {
		return "", fmt.Errorf("marshal request: %w", err)
	}

	url := fmt.Sprintf("%s?key=%s", GenerateContentURL(), apiKey)
	client := &http.Client{Timeout: 45 * time.Second}
	resp, err := client.Post(url, "application/json", bytes.NewReader(bodyBytes))
	if err != nil {
		return "", fmt.Errorf("gemini request: %w", err)
	}
	defer resp.Body.Close()

	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("gemini status %d: %s", resp.StatusCode, string(raw))
	}

	var gemResp generateResponse
	if err := json.Unmarshal(raw, &gemResp); err != nil {
		return "", fmt.Errorf("unmarshal gemini response: %w", err)
	}
	if len(gemResp.Candidates) == 0 || len(gemResp.Candidates[0].Content.Parts) == 0 {
		return "", fmt.Errorf("empty gemini response")
	}
	return strings.TrimSpace(gemResp.Candidates[0].Content.Parts[0].Text), nil
}

func stripCodeFence(text, lang string) string {
	text = strings.TrimSpace(text)
	for _, prefix := range []string{"```" + lang, "```"} {
		if strings.HasPrefix(text, prefix) {
			text = strings.TrimPrefix(text, prefix)
			text = strings.TrimSpace(text)
		}
	}
	if strings.HasSuffix(text, "```") {
		text = strings.TrimSuffix(text, "```")
	}
	return strings.TrimSpace(text)
}

func anyToMap(v any) (map[string]interface{}, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	var m map[string]interface{}
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, err
	}
	return m, nil
}

// GenerateJSON sends a text prompt and parses the model JSON response into a map.
func GenerateJSON(apiKey, prompt string, maxTokens int) (map[string]interface{}, error) {
	text, err := generateText(apiKey, prompt, maxTokens, "application/json")
	if err != nil {
		return nil, err
	}
	text = stripCodeFence(text, "json")
	var result map[string]interface{}
	if err := json.Unmarshal([]byte(text), &result); err != nil {
		return nil, fmt.Errorf("parse JSON: %w — raw: %s", err, text)
	}
	return result, nil
}

// GenerateTOON asks Gemini for a TOON document and decodes it to a map (same shape as JSON).
func GenerateTOON(apiKey, prompt string, maxTokens int) (map[string]interface{}, error) {
	text, err := generateText(apiKey, prompt, maxTokens, "")
	if err != nil {
		return nil, err
	}
	text = stripCodeFence(text, "toon")
	decoded, err := toon.DecodeString(text, toon.WithStrictMode(false))
	if err != nil {
		return nil, fmt.Errorf("parse TOON: %w — raw: %s", err, text)
	}
	return anyToMap(decoded)
}
