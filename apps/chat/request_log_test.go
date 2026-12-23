package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cxjava/open-xiaoai/apps/client/services/connect"
)

func makeInstructionEvent(t *testing.T, payload any) connect.Event {
	t.Helper()
	lineBytes, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal line: %v", err)
	}
	envBytes, err := json.Marshal(map[string]string{
		"Type": "NewLine",
		"Line": string(lineBytes),
	})
	if err != nil {
		t.Fatalf("marshal envelope: %v", err)
	}
	raw := json.RawMessage(envBytes)
	return connect.Event{
		Event: "instruction",
		Data:  &raw,
	}
}

func readLogEntries(t *testing.T, path string) []RequestLogEntry {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read log file: %v", err)
	}
	var entries []RequestLogEntry
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var e RequestLogEntry
		if err := json.Unmarshal([]byte(line), &e); err != nil {
			t.Fatalf("unmarshal entry %q: %v", line, err)
		}
		entries = append(entries, e)
	}
	return entries
}

func TestRequestLoggerRoutesAndVoiceprint(t *testing.T) {
	logPath := filepath.Join(t.TempDir(), "logs", "requests.jsonl")
	logger := NewRequestLogger(RequestLogConfig{File: logPath})

	cfg := defaultConfig()
	cfg.CallAIKeywords = []string{"豆包", "小度"}

	// 1. Interim ASR (is_final=false) should be ignored.
	logger.RecordEvent(makeInstructionEvent(t, map[string]any{
		"header":  map[string]any{"namespace": "SpeechRecognizer", "name": "RecognizeResult", "dialog_id": "d1"},
		"payload": map[string]any{"is_final": false, "results": []map[string]any{{"text": "豆"}}},
	}), false, cfg)

	// 2. Voiceprint arrives BEFORE RecognizeResult -> attached inline.
	logger.RecordEvent(makeInstructionEvent(t, map[string]any{
		"header":  map[string]any{"namespace": "SpeechRecognizer", "name": "VoiceprintRecognizeResult", "dialog_id": "d1"},
		"payload": map[string]any{"result": map[string]any{"id": "vp-1", "nick_name": "爸爸"}},
	}), false, cfg)
	logger.RecordEvent(makeInstructionEvent(t, map[string]any{
		"header":  map[string]any{"namespace": "SpeechRecognizer", "name": "RecognizeResult", "dialog_id": "d1"},
		"payload": map[string]any{"is_final": true, "results": []map[string]any{{"text": "豆包今天天气怎么样"}}},
	}), false, cfg)

	// 3. Music-handled request.
	logger.RecordEvent(makeInstructionEvent(t, map[string]any{
		"header":  map[string]any{"namespace": "SpeechRecognizer", "name": "RecognizeResult", "dialog_id": "d2"},
		"payload": map[string]any{"is_final": true, "results": []map[string]any{{"text": "放一个稻香"}}},
	}), true, cfg)

	// 4. Native XiaoAI request + late voiceprint update.
	logger.RecordEvent(makeInstructionEvent(t, map[string]any{
		"header":  map[string]any{"namespace": "SpeechRecognizer", "name": "RecognizeResult", "dialog_id": "d3"},
		"payload": map[string]any{"is_final": true, "results": []map[string]any{{"text": "打开客厅灯"}}},
	}), false, cfg)
	logger.RecordEvent(makeInstructionEvent(t, map[string]any{
		"header":  map[string]any{"namespace": "SpeechRecognizer", "name": "VoiceprintRecognizeResult", "dialog_id": "d3"},
		"payload": map[string]any{"result": map[string]any{"id": "vp-2", "nick_name": "妈妈"}},
	}), false, cfg)

	// 5. Interrupt-only request.
	logger.RecordEvent(makeInstructionEvent(t, map[string]any{
		"header":  map[string]any{"namespace": "SpeechRecognizer", "name": "RecognizeResult", "dialog_id": "d4"},
		"payload": map[string]any{"is_final": true, "results": []map[string]any{{"text": "闭嘴"}}},
	}), false, cfg)

	entries := readLogEntries(t, logPath)
	if len(entries) != 5 {
		t.Fatalf("expected 5 entries, got %d: %+v", len(entries), entries)
	}

	if entries[0].Route != "chat_ai" || entries[0].Keyword != "豆包" || entries[0].SpeakerName != "爸爸" || entries[0].SpeakerID != "vp-1" {
		t.Fatalf("unexpected entry[0]: %+v", entries[0])
	}
	if entries[1].Route != "music" || !entries[1].MusicHandled || entries[1].Text != "放一个稻香" {
		t.Fatalf("unexpected entry[1]: %+v", entries[1])
	}
	if entries[2].Route != "native_xiaoai" || entries[2].Text != "打开客厅灯" {
		t.Fatalf("unexpected entry[2]: %+v", entries[2])
	}
	if entries[3].Event != "voiceprint" || entries[3].DialogID != "d3" || entries[3].SpeakerName != "妈妈" {
		t.Fatalf("unexpected entry[3]: %+v", entries[3])
	}
	if entries[4].Route != "interrupt" || entries[4].Keyword != "闭嘴" {
		t.Fatalf("unexpected entry[4]: %+v", entries[4])
	}

	// Verify ReadRecentRequests returns reverse-chronological request-only entries.
	recent, err := logger.ReadRecentRequests(10)
	if err != nil || len(recent) != 4 {
		t.Fatalf("ReadRecentRequests: err=%v len=%d", err, len(recent))
	}
	if recent[0].Text != "闭嘴" || recent[3].SpeakerName != "爸爸" {
		t.Fatalf("unexpected recent order: %+v", recent)
	}
}
