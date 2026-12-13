package translators

import (
	"errors"
	"log/slog"
	"os"
	"strconv"
	"sync"
	"time"
	"unicode/utf8"

	"yaskur.com/chat-translator/utils"
)

type translateFunc func(targetLanguage string, text string, sourceLanguage string) (string, string, error)

type namedTranslator struct {
	name      string
	translate translateFunc
}

// Azure Translator is used first until this many characters are sent in a month
// (the first 2M are free on F0), then Google Translate (the first 500k are free),
// then MyMemory takes over to keep costs down.
const (
	defaultAzureMonthlyCharLimit  = 1800000
	defaultGoogleMonthlyCharLimit = 400000
)

var (
	azure    translateFunc = meteredAzureTranslate
	google   translateFunc = meteredGoogleTranslate
	myMemory translateFunc = myMemoryTranslate

	azureConfigured  = isAzureConfigured
	azureUsage       = func() int64 { return monthlyUsage("azure_translate_chars") }
	recordAzureUsage = func(chars int) { addMonthlyUsage("azure_translate_chars", chars) }

	googleUsage       = func() int64 { return monthlyUsage("google_translate_chars") }
	recordGoogleUsage = func(chars int) { addMonthlyUsage("google_translate_chars", chars) }

	now = time.Now

	// MyMemory is skipped until this time after its daily quota runs out.
	myMemoryPausedUntil   time.Time
	myMemoryPausedUntilMu sync.Mutex
)

func TranslateText(targetLanguage string, text string, sourceLanguage string) (string, string, error) {
	var errs []error
	for _, t := range translatorsFor(text) {
		result, detectedLanguage, err := t.translate(targetLanguage, text, sourceLanguage)
		if err == nil {
			slog.Info("translated text", "translator", t.name, "source", detectedLanguage, "target", targetLanguage)
			return result, detectedLanguage, nil
		}
		slog.Warn("translator failed, trying next", "translator", t.name, "error", err)
		if errors.Is(err, errMyMemoryQuota) {
			pauseMyMemory()
		}
		errs = append(errs, err)
	}
	return "", "", errors.Join(errs...)
}

// translatorsFor returns the translators to try in order for text.
func translatorsFor(text string) []namedTranslator {
	var primary, fallback []namedTranslator

	if azureConfigured() && utf8.RuneCountInString(text) <= azureMaxChars {
		t := namedTranslator{name: "azure", translate: azure}
		if azureUsage() < azureMonthlyCharLimit() {
			primary = append(primary, t)
		} else {
			fallback = append(fallback, t)
		}
	}

	g := namedTranslator{name: "google", translate: google}
	if googleUsage() < googleMonthlyCharLimit() {
		primary = append(primary, g)
	} else {
		fallback = append(fallback, g)
	}

	if len(text) <= myMemoryMaxBytes && !myMemoryPaused() {
		primary = append(primary, namedTranslator{name: "mymemory", translate: myMemory})
	}

	return append(primary, fallback...)
}

func meteredAzureTranslate(targetLanguage string, text string, sourceLanguage string) (string, string, error) {
	result, detectedLanguage, err := azureTranslate(targetLanguage, text, sourceLanguage)
	if err == nil {
		recordAzureUsage(utf8.RuneCountInString(text))
	}
	return result, detectedLanguage, err
}

func meteredGoogleTranslate(targetLanguage string, text string, sourceLanguage string) (string, string, error) {
	result, detectedLanguage, err := googleTranslate(targetLanguage, text, sourceLanguage)
	if err == nil {
		recordGoogleUsage(utf8.RuneCountInString(text))
	}
	return result, detectedLanguage, err
}

func azureMonthlyCharLimit() int64 {
	return monthlyCharLimit("AZURE_MONTHLY_CHAR_LIMIT", defaultAzureMonthlyCharLimit)
}

func googleMonthlyCharLimit() int64 {
	return monthlyCharLimit("GOOGLE_MONTHLY_CHAR_LIMIT", defaultGoogleMonthlyCharLimit)
}

func monthlyCharLimit(envVar string, defaultLimit int64) int64 {
	if limit, err := strconv.ParseInt(os.Getenv(envVar), 10, 64); err == nil {
		return limit
	}
	return defaultLimit
}

func monthlyUsageKey(prefix string) string {
	return prefix + ":" + time.Now().UTC().Format("2006-01")
}

func monthlyUsage(prefix string) int64 {
	value, err := utils.GetCache(monthlyUsageKey(prefix))
	if err != nil {
		// no usage recorded yet this month, or Redis is unavailable
		return 0
	}
	usage, _ := strconv.ParseInt(value, 10, 64)
	return usage
}

func addMonthlyUsage(prefix string, chars int) {
	if _, err := utils.IncrementCounter(monthlyUsageKey(prefix), int64(chars), 40*24*time.Hour); err != nil {
		slog.Warn("failed to record translator usage", "prefix", prefix, "error", err)
	}
}

// pauseMyMemory skips MyMemory until the next UTC midnight, when its daily
// quota resets.
func pauseMyMemory() {
	myMemoryPausedUntilMu.Lock()
	defer myMemoryPausedUntilMu.Unlock()
	myMemoryPausedUntil = now().UTC().Truncate(24 * time.Hour).Add(24 * time.Hour)
}

func myMemoryPaused() bool {
	myMemoryPausedUntilMu.Lock()
	defer myMemoryPausedUntilMu.Unlock()
	return now().Before(myMemoryPausedUntil)
}
