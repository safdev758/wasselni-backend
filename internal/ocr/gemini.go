package ocr

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	geminiapi "github.com/safdev758/wasselni-backend/pkg/gemini"
)

// geminiRequest / geminiResponse mirror the Gemini REST API shapes.
type geminiRequest struct {
	Contents         []geminiContent  `json:"contents"`
	GenerationConfig geminiGenConfig  `json:"generationConfig"`
}

type geminiContent struct {
	Parts []geminiPart `json:"parts"`
}

type geminiPart struct {
	Text       string            `json:"text,omitempty"`
	InlineData *geminiInlineData `json:"inlineData,omitempty"`
}

type geminiInlineData struct {
	MimeType string `json:"mimeType"`
	Data     string `json:"data"` // base64
}

type geminiGenConfig struct {
	ResponseMimeType string  `json:"responseMimeType"`
	Temperature      float32 `json:"temperature"`
	MaxOutputTokens  int     `json:"maxOutputTokens"`
}

type geminiResponse struct {
	Candidates []struct {
		Content struct {
			Parts []struct {
				Text string `json:"text"`
			} `json:"parts"`
		} `json:"content"`
	} `json:"candidates"`
}

// promptForDocType returns the extraction instruction for each Algerian document.
func promptForDocType(docType string) string {
	switch docType {
	case "drivers_license_front":
		return `This is the FRONT of an Algerian biometric driver's license (Permis de Conduire / رخصة السياقة).
Extract all visible fields and return ONLY a valid JSON object with these keys:
{
  "last_name": "",
  "first_name": "",
  "date_of_birth": "",
  "license_number": "",
  "issue_date": "",
  "expiry_date": "",
  "categories": [],
  "issuing_wilaya": "",
  "gender": ""
}
Rules:
- date format: DD/MM/YYYY
- categories is an array of strings e.g. ["B","C"]
- gender: "M" or "F"
- use empty string/array for any field not clearly visible
- return ONLY the JSON, no explanation`

	case "drivers_license_back":
		return `This is the BACK of an Algerian biometric driver's license showing the MRZ zone.
Extract and return ONLY a valid JSON object:
{
  "mrz_line1": "",
  "mrz_line2": "",
  "mrz_line3": "",
  "address": "",
  "restrictions": ""
}
Rules:
- MRZ lines are 30 characters each; line 1 starts with "DLDZA", line 3 contains the holder name
- copy MRZ characters exactly as printed (use < for filler)
- return ONLY the JSON, no explanation`

	case "national_id":
		return `This is an Algerian National Identity Card (Carte Nationale d'Identité / البطاقة الوطنية للتعريف).
Extract all visible fields and return ONLY a valid JSON object:
{
  "id_number": "",
  "last_name": "",
  "first_name": "",
  "father_name": "",
  "date_of_birth": "",
  "place_of_birth": "",
  "wilaya": "",
  "commune": "",
  "expiry_date": ""
}
- date format: DD/MM/YYYY
- return ONLY the JSON, no explanation`

	case "vehicle_registration":
		return `This is an Algerian vehicle registration certificate (Carte Grise / رخصة السير).
Extract all visible fields and return ONLY a valid JSON object:
{
  "plate_number": "",
  "chassis_number": "",
  "make": "",
  "model": "",
  "year": "",
  "owner_name": "",
  "wilaya": "",
  "first_registration_date": ""
}
- return ONLY the JSON, no explanation`

	case "vehicle_insurance":
		return `This is an Algerian vehicle insurance certificate (Attestation d'Assurance Automobile).
Extract all visible fields and return ONLY a valid JSON object:
{
  "policy_number": "",
  "provider": "",
  "start_date": "",
  "expiry_date": "",
  "coverage_type": "",
  "vehicle_plate": "",
  "vehicle_make": ""
}
- date format: DD/MM/YYYY
- return ONLY the JSON, no explanation`

	case "selfie_with_document":
		return `Analyse this image showing a person holding an identity document next to their face.
Return ONLY a valid JSON object:
{
  "face_detected": false,
  "document_visible": false,
  "document_held_correctly": false,
  "liveness_score": 0.0,
  "face_partially_obscured": false,
  "notes": ""
}
Rules:
- face_detected: true if a live human face is clearly visible
- document_visible: true if a physical document (card/paper) is visible in the image
- document_held_correctly: true if the person is visibly holding the document next to their face
- liveness_score: 0.0–1.0 (1.0 = clearly live person with document, 0.0 = no person/document)
- face_partially_obscured: true if mask/hand/object covers face
- return ONLY the JSON, no explanation`

	default:
		return `Extract all text from this document image and return a JSON object with field "raw_text" containing all extracted text. Return ONLY the JSON.`
	}
}

// confidenceFromResult derives a numeric confidence from the extracted data.
func confidenceFromResult(docType string, data map[string]interface{}) float64 {
	switch docType {
	case "selfie_with_document":
		if score, ok := data["liveness_score"].(float64); ok {
			faceOk, _ := data["face_detected"].(bool)
			docOk, _ := data["document_visible"].(bool)
			heldOk, _ := data["document_held_correctly"].(bool)
			if faceOk && docOk && heldOk {
				return score * 100
			}
			if faceOk && docOk {
				return score * 80
			}
			return score * 50
		}
		return 40.0
	case "drivers_license_front":
		required := []string{"last_name", "first_name", "date_of_birth", "license_number", "expiry_date"}
		return fieldFillRate(data, required)
	case "drivers_license_back":
		line1, _ := data["mrz_line1"].(string)
		line2, _ := data["mrz_line2"].(string)
		line3, _ := data["mrz_line3"].(string)
		if len(line1) >= 25 && len(line2) >= 25 && len(line3) >= 20 {
			if ValidateMRZ(line1, line2) {
				return 96.0
			}
			return 85.0
		}
		if line1 != "" || line2 != "" {
			return 72.0
		}
		return 45.0
	case "vehicle_registration":
		required := []string{"plate_number", "make", "model", "owner_name"}
		return fieldFillRate(data, required)
	case "vehicle_insurance":
		required := []string{"policy_number", "provider", "start_date", "expiry_date", "vehicle_plate"}
		return fieldFillRate(data, required)
	case "national_id":
		required := []string{"id_number", "last_name", "first_name", "date_of_birth", "expiry_date"}
		return fieldFillRate(data, required)
	}
	return 60.0
}

func fieldFillRate(data map[string]interface{}, required []string) float64 {
	filled := 0
	for _, k := range required {
		v, ok := data[k]
		if !ok {
			continue
		}
		switch val := v.(type) {
		case string:
			if strings.TrimSpace(val) != "" {
				filled++
			}
		case []interface{}:
			if len(val) > 0 {
				filled++
			}
		}
	}
	base := float64(filled) / float64(len(required))
	return 50.0 + base*46.0 // range 50–96
}

// ValidateMRZ validates the check digits of an Algerian biometric driving licence MRZ.
func ValidateMRZ(line1, line2 string) bool {
	if len(line1) < 10 || len(line2) < 8 {
		return false
	}
	// card number check digit is at position 9 (0-indexed), covers positions 0-8 of line1 after "DLDZA"
	cardNum := line1[5:14]
	expectedCD, _ := mrzCheckDigit(cardNum)
	if len(line1) > 14 && string(line1[14]) != fmt.Sprintf("%d", expectedCD) {
		return false
	}
	// DOB check digit
	dob := line2[0:6]
	dobCD, _ := mrzCheckDigit(dob)
	if len(line2) > 6 && string(line2[6]) != fmt.Sprintf("%d", dobCD) {
		return false
	}
	return true
}

func mrzCheckDigit(s string) (int, error) {
	weights := []int{7, 3, 1}
	total := 0
	for i, ch := range s {
		var v int
		switch {
		case ch >= '0' && ch <= '9':
			v = int(ch - '0')
		case ch >= 'A' && ch <= 'Z':
			v = int(ch-'A') + 10
		case ch == '<':
			v = 0
		default:
			return 0, fmt.Errorf("invalid MRZ character: %c", ch)
		}
		total += v * weights[i%3]
	}
	return total % 10, nil
}

// CallGeminiVision sends the image + prompt to Gemini and returns extracted JSON map.
func CallGeminiVision(apiKey, docType, mimeType, base64Data string) (map[string]interface{}, error) {
	prompt := promptForDocType(docType)

	reqBody := geminiRequest{
		Contents: []geminiContent{{
			Parts: []geminiPart{
				{InlineData: &geminiInlineData{MimeType: mimeType, Data: base64Data}},
				{Text: prompt},
			},
		}},
		GenerationConfig: geminiGenConfig{
			ResponseMimeType: "application/json",
			Temperature:      0.1,
			MaxOutputTokens:  512,
		},
	}

	bodyBytes, err := json.Marshal(reqBody)
	if err != nil {
		return nil, fmt.Errorf("marshal request: %w", err)
	}

	url := fmt.Sprintf("%s?key=%s", geminiapi.GenerateContentURL(), apiKey)
	client := &http.Client{Timeout: 30 * time.Second}
	resp, err := client.Post(url, "application/json", bytes.NewReader(bodyBytes))
	if err != nil {
		return nil, fmt.Errorf("gemini request: %w", err)
	}
	defer resp.Body.Close()

	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("gemini status %d: %s", resp.StatusCode, string(raw))
	}

	var gemResp geminiResponse
	if err := json.Unmarshal(raw, &gemResp); err != nil {
		return nil, fmt.Errorf("unmarshal gemini response: %w", err)
	}

	if len(gemResp.Candidates) == 0 || len(gemResp.Candidates[0].Content.Parts) == 0 {
		return nil, fmt.Errorf("empty gemini response")
	}

	jsonText := gemResp.Candidates[0].Content.Parts[0].Text

	// Strip markdown code fences if present
	jsonText = strings.TrimSpace(jsonText)
	jsonText = strings.TrimPrefix(jsonText, "```json")
	jsonText = strings.TrimPrefix(jsonText, "```")
	jsonText = strings.TrimSuffix(jsonText, "```")
	jsonText = strings.TrimSpace(jsonText)

	var result map[string]interface{}
	if err := json.Unmarshal([]byte(jsonText), &result); err != nil {
		return nil, fmt.Errorf("parse extracted JSON: %w — raw: %s", err, jsonText)
	}

	return result, nil
}
