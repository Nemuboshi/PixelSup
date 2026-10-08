package ocr

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestExtractTextContent(t *testing.T) {
	tests := []struct {
		name    string
		content any
		want    string
	}{
		{name: "plain string", content: "hello", want: "hello"},
		{name: "text parts joined", content: []any{
			map[string]any{"type": "text", "text": "第一行"},
			map[string]any{"type": "text", "text": "第二行"},
		}, want: "第一行\n第二行"},
		{name: "non-text parts skipped", content: []any{
			map[string]any{"type": "image_url"},
			"garbage",
			map[string]any{"type": "text", "text": "ok"},
		}, want: "ok"},
		{name: "fallback stringify number", content: 42, want: "42"},
		{name: "fallback stringify nil", content: nil, want: "<nil>"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := extractTextContent(tt.content); got != tt.want {
				t.Fatalf("extractTextContent(%v) = %q, want %q", tt.content, got, tt.want)
			}
		})
	}
}

func TestNormalizeOCRContentText(t *testing.T) {
	tests := []struct {
		name  string
		input string
		want  string
	}{
		{name: "plain trimmed", input: "  hello  ", want: "hello"},
		{name: "fenced block", input: "```\nhello\n```", want: "hello"},
		{name: "fenced json block", input: "```json\n{\"text\":\"x\"}\n```", want: "{\"text\":\"x\"}"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := normalizeOCRContentText(tt.input); got != tt.want {
				t.Fatalf("normalizeOCRContentText(%q) = %q, want %q", tt.input, got, tt.want)
			}
		})
	}
}

func TestAlignLineCount(t *testing.T) {
	tests := []struct {
		name     string
		lines    []string
		expected int
		want     []string
	}{
		{name: "pads missing lines", lines: []string{"a", "b"}, expected: 3, want: []string{"a", "b", ""}},
		{name: "exact count untouched", lines: []string{"a", "b"}, expected: 2, want: []string{"a", "b"}},
		{name: "zero expected drops all", lines: []string{"a"}, expected: 0, want: []string{}},
		{name: "single expected joins all", lines: []string{"a", "b", "c"}, expected: 1, want: []string{"a b c"}},
		{name: "overflow merged into last line", lines: []string{"a", "b", "c", "d"}, expected: 2, want: []string{"a", "b c d"}},
		{name: "trims whitespace", lines: []string{" a "}, expected: 1, want: []string{"a"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := alignLineCount(tt.lines, tt.expected)
			if len(got) != len(tt.want) {
				t.Fatalf("alignLineCount(%v, %d) = %v, want %v", tt.lines, tt.expected, got, tt.want)
			}
			for i := range got {
				if got[i] != tt.want[i] {
					t.Fatalf("alignLineCount(%v, %d)[%d] = %q, want %q", tt.lines, tt.expected, i, got[i], tt.want[i])
				}
			}
		})
	}
}

func TestParseTextFromResponse(t *testing.T) {
	tests := []struct {
		name  string
		input string
		want  string
	}{
		{name: "json text field", input: `{"text":"你好"}`, want: "你好"},
		{name: "json lines field rejoined with separator", input: `{"lines":["a","b"]}`, want: "a 0123456789 b"},
		{name: "empty json object treated as empty", input: `{}`, want: ""},
		{name: "plain text passthrough", input: "第一行 0123456789 第二行", want: "第一行 0123456789 第二行"},
		{name: "fenced json", input: "```json\n{\"text\":\"x\"}\n```", want: "x"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := parseTextFromResponse(tt.input); got != tt.want {
				t.Fatalf("parseTextFromResponse(%q) = %q, want %q", tt.input, got, tt.want)
			}
		})
	}
}

func TestDataURIMissingFile(t *testing.T) {
	_, err := dataURI(filepath.Join(t.TempDir(), "missing.png"))
	if err == nil || !strings.Contains(err.Error(), "read image") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestGetHTTPClientZeroTimeoutUsesDefault(t *testing.T) {
	client := getHTTPClient(0)
	if int(client.Timeout/1e9) != defaultTimeoutSeconds {
		t.Fatalf("unexpected default timeout: %v", client.Timeout)
	}
}

func TestOCROpenAIDigitsTextParsesEnvelope(t *testing.T) {
	root := t.TempDir()
	imagePath := filepath.Join(root, "sheet_0001.png")
	writeTinyPNG(t, imagePath)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"choices":[{"message":{"content":"{\"text\":\"识别结果\"}"}}]}`)
	}))
	defer server.Close()

	cfg := OpenAILLMConfig{APIBase: server.URL, APIKey: "k", Model: "m", TimeoutSeconds: 10}
	got, err := ocrOpenAIDigitsText(cfg, imagePath, 1)
	if err != nil {
		t.Fatalf("ocrOpenAIDigitsText: %v", err)
	}
	if got != "识别结果" {
		t.Fatalf("unexpected text: %q", got)
	}
}

func TestOpenAIChatCompletionErrorBranches(t *testing.T) {
	root := t.TempDir()
	imagePath := filepath.Join(root, "sheet_0001.png")
	writeTinyPNG(t, imagePath)

	newServer := func(body string, status int) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			if status != 0 {
				w.WriteHeader(status)
			}
			_, _ = io.WriteString(w, body)
		}))
	}

	t.Run("http status error", func(t *testing.T) {
		server := newServer(`{"error":"bad request"}`, http.StatusBadRequest)
		defer server.Close()
		cfg := OpenAILLMConfig{APIBase: server.URL, APIKey: "k", Model: "m", TimeoutSeconds: 10}
		_, err := openAIChatCompletion(cfg, imagePath, 1)
		if err == nil || !strings.Contains(err.Error(), "OCR API request failed (400)") {
			t.Fatalf("unexpected error: %v", err)
		}
	})

	t.Run("invalid response json", func(t *testing.T) {
		server := newServer("not-json", 0)
		defer server.Close()
		cfg := OpenAILLMConfig{APIBase: server.URL, APIKey: "k", Model: "m", TimeoutSeconds: 10}
		_, err := openAIChatCompletion(cfg, imagePath, 1)
		if err == nil || !strings.Contains(err.Error(), "decode OCR response JSON") {
			t.Fatalf("unexpected error: %v", err)
		}
	})

	t.Run("empty choices", func(t *testing.T) {
		server := newServer(`{"choices":[]}`, 0)
		defer server.Close()
		cfg := OpenAILLMConfig{APIBase: server.URL, APIKey: "k", Model: "m", TimeoutSeconds: 10}
		_, err := openAIChatCompletion(cfg, imagePath, 1)
		if err == nil || !strings.Contains(err.Error(), "choices is empty") {
			t.Fatalf("unexpected error: %v", err)
		}
	})

	t.Run("missing image file", func(t *testing.T) {
		server := newServer(`{}`, 0)
		defer server.Close()
		cfg := OpenAILLMConfig{APIBase: server.URL, APIKey: "k", Model: "m", TimeoutSeconds: 10}
		_, err := openAIChatCompletion(cfg, filepath.Join(root, "missing.png"), 1)
		if err == nil || !strings.Contains(err.Error(), "read image") {
			t.Fatalf("unexpected error: %v", err)
		}
	})
}

func TestPaddleMarkdownText(t *testing.T) {
	got := paddleMarkdownText("<p>第一行</p><p>&amp;第二行</p>")
	if got != "第一行\n&第二行" {
		t.Fatalf("unexpected markdown text: %q", got)
	}
}

func TestExtractTextFromPaddleResponseGeometryFallbacks(t *testing.T) {
	t.Run("dt_polys fallback when rec_boxes missing", func(t *testing.T) {
		raw := []byte(`{"result":{"ocrResults":[{"prunedResult":{"rec_texts":["a"],"dt_polys":[[[0,0],[10,0],[10,10],[0,10]]]}}]}}`)
		text, err := extractTextFromPaddleResponse(raw)
		if err != nil {
			t.Fatalf("extract: %v", err)
		}
		if text != "a" {
			t.Fatalf("unexpected text: %q", text)
		}
	})

	t.Run("short rec_box without polys is an error", func(t *testing.T) {
		raw := []byte(`{"result":{"ocrResults":[{"prunedResult":{"rec_texts":["a"],"rec_boxes":[[1,2]]}}]}}`)
		_, err := extractTextFromPaddleResponse(raw)
		if err == nil || !strings.Contains(err.Error(), "missing geometry for prunedResult.rec_texts[0]") {
			t.Fatalf("unexpected error: %v", err)
		}
	})

	t.Run("malformed poly points are skipped", func(t *testing.T) {
		raw := []byte(`{"result":{"ocrResults":[{"prunedResult":{"rec_texts":["a"],"dt_polys":[[[0],[10,0],[10,10],[0,10]]]}}]}}`)
		text, err := extractTextFromPaddleResponse(raw)
		if err != nil {
			t.Fatalf("extract: %v", err)
		}
		if text != "a" {
			t.Fatalf("unexpected text: %q", text)
		}
	})
}

func TestAppendPaddleResponseJSONL(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "dump.jsonl")

	if err := appendPaddleResponseJSONL("", "submit", 200, "http://x", []byte(`{"a":1}`)); err != nil {
		t.Fatalf("empty path must be a no-op: %v", err)
	}
	if err := appendPaddleResponseJSONL(path, "submit", 200, "http://x", []byte(`{"a":1}`)); err != nil {
		t.Fatalf("append json: %v", err)
	}
	if err := appendPaddleResponseJSONL(path, "poll", 502, "http://y", []byte("not-json")); err != nil {
		t.Fatalf("append text: %v", err)
	}

	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if len(lines) != 2 {
		t.Fatalf("dump lines = %d, want 2", len(lines))
	}
	var first, second map[string]any
	if err := json.Unmarshal([]byte(lines[0]), &first); err != nil {
		t.Fatalf("decode first line: %v", err)
	}
	if first["stage"] != "submit" || first["body"] == nil {
		t.Fatalf("unexpected first record: %v", first)
	}
	if err := json.Unmarshal([]byte(lines[1]), &second); err != nil {
		t.Fatalf("decode second line: %v", err)
	}
	if second["stage"] != "poll" || second["body_text"] != "not-json" {
		t.Fatalf("unexpected second record: %v", second)
	}
}

func TestDownloadPaddleMarkdownLayoutBranch(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/jsonl")
		_, _ = io.WriteString(w, "{\"result\":{\"layoutParsingResults\":[{\"markdown\":{\"text\":\"<p>第一页</p>\"}}]}}\n")
		_, _ = io.WriteString(w, "{\"result\":{\"layoutParsingResults\":[{\"markdown\":{\"text\":\"<p>第二页</p>\"}}]}}\n")
	}))
	defer server.Close()

	text, err := downloadPaddleMarkdown(context.Background(), server.Client(), server.URL, "")
	if err != nil {
		t.Fatalf("download: %v", err)
	}
	if text != "第一页\n第二页" {
		t.Fatalf("unexpected markdown text: %q", text)
	}
}

func TestRunOCROnOutputWithRealPaddleProviderAndDump(t *testing.T) {
	root := t.TempDir()
	writeTinyPNG(t, filepath.Join(root, "sheet_0001.png"))

	mapping := map[string]any{"items": []map[string]any{
		{"cue_index": 1, "start_ms": 0, "end_ms": 1000, "sheet": "sheet_0001.png", "position_in_sheet": 1},
	}}
	rawMapping, _ := json.Marshal(mapping)
	if err := os.WriteFile(filepath.Join(root, "mapping.json"), rawMapping, 0o644); err != nil {
		t.Fatalf("write mapping: %v", err)
	}

	mux := http.NewServeMux()
	var server *httptest.Server
	mux.HandleFunc("/ocr", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Fatalf("unexpected method: %s", r.Method)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"data":{"jobId":"job-1"}}`)
	})
	mux.HandleFunc("/ocr/job-1", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"data":{"state":"done","resultUrl":{"jsonUrl":"`+server.URL+`/result"}}}`)
	})
	mux.HandleFunc("/result", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/jsonl")
		_, _ = io.WriteString(w, `{"result":{"ocrResults":[{"prunedResult":{"rec_texts":["识别行"],"rec_boxes":[[0,0,10,10]]}}]}}`)
	})
	server = httptest.NewServer(mux)
	defer server.Close()

	cfgPath := writePaddleConfig(t, root, server.URL+"/ocr", nil)
	dumpDir := filepath.Join(root, "dumps")
	outPath, err := RunOCROnOutput(root, cfgPath, false, dumpDir, nil)
	if err != nil {
		t.Fatalf("run ocr: %v", err)
	}

	content, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(content), "识别行") {
		t.Fatalf("timeline missing OCR text: %q", string(content))
	}

	dumpRaw, err := os.ReadFile(filepath.Join(dumpDir, "sheet_0001.jsonl"))
	if err != nil {
		t.Fatalf("read dump: %v", err)
	}
	for _, stage := range []string{`"stage":"submit"`, `"stage":"poll"`, `"stage":"result"`} {
		if !strings.Contains(string(dumpRaw), stage) {
			t.Fatalf("dump missing %s stage:\n%s", stage, string(dumpRaw))
		}
	}
}
