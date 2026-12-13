package translators

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func serveAzure(t *testing.T, status int, body string, check func(r *http.Request, items []azureRequestItem)) {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var items []azureRequestItem
		_ = json.NewDecoder(r.Body).Decode(&items)
		if check != nil {
			check(r, items)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(server.Close)

	original := azureAPIURL
	azureAPIURL = server.URL
	t.Cleanup(func() { azureAPIURL = original })
	t.Setenv("AZURE_TRANSLATOR_ENDPOINT", "")
}

func TestAzureTranslateAutodetect(t *testing.T) {
	t.Setenv("AZURE_TRANSLATOR_KEY", "test-key")
	t.Setenv("AZURE_TRANSLATOR_REGION", "southeastasia")
	serveAzure(t, http.StatusOK, `[{"detectedLanguage":{"language":"id","score":1.0},"translations":[{"text":"我饿了","to":"zh-Hans"}]}]`,
		func(r *http.Request, items []azureRequestItem) {
			if r.Method != http.MethodPost {
				t.Errorf("method: %s", r.Method)
			}
			if got := r.Header.Get("Ocp-Apim-Subscription-Key"); got != "test-key" {
				t.Errorf("key header: %s", got)
			}
			if got := r.Header.Get("Ocp-Apim-Subscription-Region"); got != "southeastasia" {
				t.Errorf("region header: %s", got)
			}
			if got := r.URL.Query().Get("api-version"); got != "3.0" {
				t.Errorf("api-version: %s", got)
			}
			if got := r.URL.Query().Get("to"); got != "zh-Hans" {
				t.Errorf("to: %s", got)
			}
			if got := r.URL.Query().Get("from"); got != "" {
				t.Errorf("expected empty from, got: %s", got)
			}
			if len(items) != 1 || items[0].Text != "saya lapar" {
				t.Errorf("body items: %+v", items)
			}
		})

	result, source, err := azureTranslate("zh", "saya lapar", "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result != "我饿了" || source != "id" {
		t.Errorf("got %q, %q", result, source)
	}
}

func TestAzureTranslateKeepsGivenSource(t *testing.T) {
	t.Setenv("AZURE_TRANSLATOR_KEY", "test-key")
	t.Setenv("AZURE_TRANSLATOR_REGION", "")
	serveAzure(t, http.StatusOK, `[{"translations":[{"text":"hello","to":"en"}]}]`,
		func(r *http.Request, _ []azureRequestItem) {
			if got := r.URL.Query().Get("from"); got != "id" {
				t.Errorf("from: %s", got)
			}
			if got := r.URL.Query().Get("to"); got != "en" {
				t.Errorf("to: %s", got)
			}
			if got := r.Header.Get("Ocp-Apim-Subscription-Region"); got != "" {
				t.Errorf("expected no region header, got: %s", got)
			}
		})

	result, source, err := azureTranslate("en", "halo", "id")
	if err != nil || result != "hello" || source != "id" {
		t.Errorf("got %q, %q, %v", result, source, err)
	}
}

func TestAzureTranslateCustomEndpoint(t *testing.T) {
	t.Setenv("AZURE_TRANSLATOR_KEY", "test-key")
	var gotPath string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[{"translations":[{"text":"hello","to":"en"}]}]`))
	}))
	t.Cleanup(server.Close)
	t.Setenv("AZURE_TRANSLATOR_ENDPOINT", server.URL+"/")

	result, _, err := azureTranslate("en", "halo", "id")
	if err != nil || result != "hello" {
		t.Fatalf("got %q, %v", result, err)
	}
	if gotPath != "/translate" {
		t.Errorf("path: %s", gotPath)
	}
}

func TestAzureTranslateErrors(t *testing.T) {
	t.Setenv("AZURE_TRANSLATOR_KEY", "test-key")

	cases := map[string]struct {
		status int
		body   string
		source string
	}{
		"unauthorized":         {http.StatusUnauthorized, `{"error":{"code":401000,"message":"The request is not authorized."}}`, "id"},
		"quota exceeded":       {http.StatusForbidden, `{"error":{"code":403001,"message":"The operation is not allowed because the subscription has exceeded its free quota."}}`, "id"},
		"empty translations":   {http.StatusOK, `[{"translations":[]}]`, "id"},
		"empty text":           {http.StatusOK, `[{"translations":[{"text":"","to":"en"}]}]`, "id"},
		"missing detected":     {http.StatusOK, `[{"translations":[{"text":"hello","to":"en"}]}]`, ""},
		"invalid json":         {http.StatusOK, `not-json`, "id"},
		"server error no json": {http.StatusInternalServerError, `internal error`, "id"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			serveAzure(t, tc.status, tc.body, nil)
			if _, _, err := azureTranslate("en", "halo", tc.source); err == nil {
				t.Error("expected error")
			}
		})
	}
}

func TestAzureTranslateMissingKey(t *testing.T) {
	t.Setenv("AZURE_TRANSLATOR_KEY", "")
	if _, _, err := azureTranslate("en", "halo", "id"); err == nil {
		t.Error("expected error when key is missing")
	}
}

func TestAzureTranslateRejectsLongText(t *testing.T) {
	t.Setenv("AZURE_TRANSLATOR_KEY", "test-key")
	long := strings.Repeat("a", azureMaxChars+1)
	if _, _, err := azureTranslate("en", long, "id"); err == nil {
		t.Error("expected error")
	}
}

func TestAzureLanguageMapping(t *testing.T) {
	for in, want := range map[string]string{
		"zh":       "zh-Hans",
		"zh-TW":    "zh-Hant",
		"iw":       "he",
		"jw":       "jv",
		"tl":       "fil",
		"no":       "nb",
		"sr":       "sr-Cyrl",
		"mn":       "mn-Cyrl",
		"hmn":      "mww",
		"ny":       "nya",
		"ku":       "kmr",
		"ckb":      "ku",
		"mni-Mtei": "mni",
		"lg":       "lug",
		"en":       "en",
	} {
		if got := azureLanguageCode(in); got != want {
			t.Errorf("azureLanguageCode(%s): got %s, want %s", in, got, want)
		}
	}

	for in, want := range map[string]string{
		"id":       "id",
		"zh-Hans":  "zh",
		"zh-Hant":  "zh-TW",
		"nb":       "no",
		"mww":      "hmn",
		"nya":      "ny",
		"kmr":      "ku",
		"ku":       "ckb",
		"mni":      "mni-Mtei",
		"mni-Mtei": "mni-Mtei",
		"lug":      "lg",
		"en-US":    "en",
		"sr-Cyrl":  "sr",
	} {
		if got := normalizeAzureDetectedLanguage(in); got != want {
			t.Errorf("normalizeAzureDetectedLanguage(%s): got %s, want %s", in, got, want)
		}
	}
}
