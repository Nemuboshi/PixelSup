package ocr

import (
	"fmt"
	"math"
	"path/filepath"
	"time"
)

// Provider OCRs one composed sheet image into raw text. responseDumpPath is
// honored only by providers that support response dumps (PaddleOCR); others
// ignore it.
type Provider interface {
	SheetText(imagePath string, expectedCount int, responseDumpPath string) (string, error)
}

// ProviderFunc adapts a function into a Provider.
type ProviderFunc func(imagePath string, expectedCount int, responseDumpPath string) (string, error)

// SheetText implements Provider.
func (f ProviderFunc) SheetText(imagePath string, expectedCount int, responseDumpPath string) (string, error) {
	return f(imagePath, expectedCount, responseDumpPath)
}

// newProvider builds the provider selected by the config.
func newProvider(config OCRConfig) (Provider, error) {
	switch config.Provider {
	case ProviderOpenAILLM:
		return newOpenAIProvider(config.OpenAILLM), nil
	case ProviderPaddleOCR:
		return newPaddleProvider(config.PaddleOCR), nil
	default:
		return nil, fmt.Errorf("unsupported ocr provider: %s", config.Provider)
	}
}

// openAIProvider OCRs sheets through an OpenAI-compatible vision API with
// retry/backoff. call and sleep are fields (not globals) so tests inject fakes
// per instance.
type openAIProvider struct {
	config OpenAILLMConfig
	call   func(OpenAILLMConfig, string, int) (string, error)
	sleep  func(time.Duration)
}

func newOpenAIProvider(config OpenAILLMConfig) *openAIProvider {
	return &openAIProvider{config: config, call: ocrOpenAIDigitsText, sleep: time.Sleep}
}

func (p *openAIProvider) SheetText(imagePath string, expectedCount int, _ string) (string, error) {
	attempts := p.config.MaxRetries + 1
	var lastErr error
	for attempt := 0; attempt < attempts; attempt++ {
		text, err := p.call(p.config, imagePath, expectedCount)
		if err == nil {
			return text, nil
		}
		lastErr = err
		if !shouldRetryOCRError(err) || attempt >= attempts-1 {
			break
		}
		if p.config.RetryBackoffSeconds > 0 {
			backoffSeconds := p.config.RetryBackoffSeconds * math.Pow(2, float64(attempt))
			p.sleep(time.Duration(backoffSeconds * float64(time.Second)))
		}
	}
	return "", fmt.Errorf("OCR failed for sheet %s after %d attempts: %w", filepath.Base(imagePath), attempts, lastErr)
}

// paddleProvider OCRs sheets through the PaddleOCR job API with retry/backoff.
type paddleProvider struct {
	config PaddleOCRConfig
	call   func(PaddleOCRConfig, string, string) (string, error)
	sleep  func(time.Duration)
}

func newPaddleProvider(config PaddleOCRConfig) *paddleProvider {
	return &paddleProvider{config: config, call: paddleSheetText, sleep: time.Sleep}
}

func (p *paddleProvider) SheetText(imagePath string, _ int, responseDumpPath string) (string, error) {
	attempts := paddleMaxRetries + 1
	var lastErr error
	for attempt := 0; attempt < attempts; attempt++ {
		text, err := p.call(p.config, imagePath, responseDumpPath)
		if err == nil {
			return text, nil
		}
		lastErr = err
		if !shouldRetryOCRError(err) || attempt >= attempts-1 {
			break
		}
		if paddleRetryBackoffSeconds > 0 {
			backoffSeconds := paddleRetryBackoffSeconds * math.Pow(2, float64(attempt))
			p.sleep(time.Duration(backoffSeconds * float64(time.Second)))
		}
	}
	return "", fmt.Errorf("OCR failed for sheet %s after %d attempts: %w", filepath.Base(imagePath), attempts, lastErr)
}

// strictSheetLines OCRs a sheet until the digit-split line count matches the
// expected count, giving up after strictSplitMaxAttempts.
func strictSheetLines(provider Provider, imagePath string, expectedCount int, responseDumpPath string) ([]string, error) {
	var lastLines []string
	for attempt := 1; attempt <= strictSplitMaxAttempts; attempt++ {
		text, err := provider.SheetText(imagePath, expectedCount, responseDumpPath)
		if err != nil {
			return nil, err
		}
		lines := splitLinesByDigitSeparatorRaw(text)
		lastLines = lines
		if len(lines) == expectedCount {
			return lines, nil
		}
	}
	return nil, &ocrStrictSplitMismatchError{
		SheetBaseName: filepath.Base(imagePath),
		Expected:      expectedCount,
		Got:           len(lastLines),
		Attempts:      strictSplitMaxAttempts,
		LastLines:     append([]string(nil), lastLines...),
	}
}
