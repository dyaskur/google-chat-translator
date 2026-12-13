package translators

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
	"unicode/utf8"
)

// Azure AI Translator free tier (F0) includes 2M characters/month.
// Spec: https://learn.microsoft.com/en-us/azure/ai-services/translator/reference/v3-0-translate
var azureAPIURL = "https://api.cognitive.microsofttranslator.com/translate"

const (
	azureMaxChars = 50000 // single request text limit in Translator v3.0
	azureTimeout  = 5 * time.Second
)

type azureRequestItem struct {
	Text string `json:"Text"`
}

type azureResponseItem struct {
	DetectedLanguage *struct {
		Language string  `json:"language"`
		Score    float64 `json:"score"`
	} `json:"detectedLanguage,omitempty"`
	Translations []struct {
		Text string `json:"text"`
		To   string `json:"to"`
	} `json:"translations"`
}

type azureErrorResponse struct {
	Error struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

func isAzureConfigured() bool {
	return os.Getenv("AZURE_TRANSLATOR_KEY") != ""
}

func azureEndpointURL() string {
	if ep := strings.TrimSpace(os.Getenv("AZURE_TRANSLATOR_ENDPOINT")); ep != "" {
		ep = strings.TrimRight(ep, "/")
		if !strings.HasSuffix(ep, "/translate") {
			ep += "/translate"
		}
		return ep
	}
	return azureAPIURL
}

func azureTranslate(targetLanguage string, text string, sourceLanguage string) (string, string, error) {
	key := os.Getenv("AZURE_TRANSLATOR_KEY")
	if key == "" {
		return "", "", fmt.Errorf("azure: AZURE_TRANSLATOR_KEY is not set")
	}
	if utf8.RuneCountInString(text) > azureMaxChars {
		return "", "", fmt.Errorf("azure: text longer than %d characters", azureMaxChars)
	}

	params := url.Values{}
	params.Set("api-version", "3.0")
	params.Set("to", azureLanguageCode(targetLanguage))

	source := azureLanguageCode(sourceLanguage)
	autoDetect := source == "" || source == "auto"
	if !autoDetect {
		params.Set("from", source)
	}

	payload, err := json.Marshal([]azureRequestItem{{Text: text}})
	if err != nil {
		return "", "", fmt.Errorf("azure: marshal request: %w", err)
	}

	req, err := http.NewRequest(http.MethodPost, azureEndpointURL()+"?"+params.Encode(), bytes.NewReader(payload))
	if err != nil {
		return "", "", fmt.Errorf("azure: create request: %w", err)
	}
	req.Header.Set("Ocp-Apim-Subscription-Key", key)
	if region := os.Getenv("AZURE_TRANSLATOR_REGION"); region != "" {
		req.Header.Set("Ocp-Apim-Subscription-Region", region)
	}
	req.Header.Set("Content-Type", "application/json; charset=UTF-8")

	client := &http.Client{Timeout: azureTimeout}
	resp, err := client.Do(req)
	if err != nil {
		return "", "", fmt.Errorf("azure: request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		var errResp azureErrorResponse
		if err := json.NewDecoder(resp.Body).Decode(&errResp); err == nil && errResp.Error.Message != "" {
			return "", "", fmt.Errorf("azure: status %d (code %d): %s", resp.StatusCode, errResp.Error.Code, errResp.Error.Message)
		}
		return "", "", fmt.Errorf("azure: unexpected status code: %d", resp.StatusCode)
	}

	var response []azureResponseItem
	if err := json.NewDecoder(resp.Body).Decode(&response); err != nil {
		return "", "", fmt.Errorf("azure: parsing response: %w", err)
	}
	if len(response) == 0 || len(response[0].Translations) == 0 {
		return "", "", fmt.Errorf("azure: empty translation")
	}

	result := response[0].Translations[0].Text
	if result == "" {
		return "", "", fmt.Errorf("azure: empty translation")
	}

	detected := sourceLanguage
	if autoDetect {
		if response[0].DetectedLanguage == nil || response[0].DetectedLanguage.Language == "" {
			return "", "", fmt.Errorf("azure: no detected language")
		}
		detected = normalizeAzureDetectedLanguage(response[0].DetectedLanguage.Language)
	}

	return result, detected, nil
}

// azureLanguageCode maps the app's language codes to ones Azure Translator accepts.
func azureLanguageCode(code string) string {
	switch code {
	case "zh":
		return "zh-Hans"
	case "zh-TW":
		return "zh-Hant"
	case "iw":
		return "he"
	case "jw":
		return "jv"
	case "tl":
		return "fil"
	case "no":
		return "nb"
	case "sr":
		return "sr-Cyrl"
	case "mn":
		return "mn-Cyrl"
	case "hmn":
		return "mww"
	case "ny":
		return "nya"
	case "ku":
		return "kmr"
	case "ckb":
		return "ku"
	case "mni-Mtei":
		return "mni"
	case "lg":
		return "lug"
	}
	return code
}

// normalizeAzureDetectedLanguage maps Azure's detected language codes back to the app's codes.
func normalizeAzureDetectedLanguage(code string) string {
	switch code {
	case "zh-Hans":
		return "zh"
	case "zh-Hant":
		return "zh-TW"
	case "nb":
		return "no"
	case "mww":
		return "hmn"
	case "nya":
		return "ny"
	case "kmr":
		return "ku"
	case "ku":
		return "ckb"
	case "mni", "mni-Mtei":
		return "mni-Mtei"
	case "lug":
		return "lg"
	}
	if base, _, found := strings.Cut(code, "-"); found {
		return base
	}
	return code
}
