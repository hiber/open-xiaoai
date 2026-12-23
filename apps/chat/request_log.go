package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/cxjava/open-xiaoai/apps/client/services/connect"
)

const (
	defaultRequestLogFile = "logs/requests.jsonl"
	maxDialogCacheSize    = 128
)

// RequestLogConfig 控制用户语音请求持久化日志（JSONL）。
type RequestLogConfig struct {
	Enabled *bool  `yaml:"enabled,omitempty"`
	File    string `yaml:"file,omitempty"`
}

func (c RequestLogConfig) IsEnabled() bool {
	if c.Enabled == nil {
		return true
	}
	return *c.Enabled
}

func (c RequestLogConfig) LogFile() string {
	if strings.TrimSpace(c.File) == "" {
		return defaultRequestLogFile
	}
	return strings.TrimSpace(c.File)
}

type voiceprintInfo struct {
	ID       string
	NickName string
}

// RequestLogEntry 为单条 JSONL 日志结构，便于后续使用 jq/Python/DuckDB 统计分析。
type RequestLogEntry struct {
	Timestamp    string `json:"ts"`
	Event        string `json:"event"` // "request" 或 "voiceprint"
	DialogID     string `json:"dialog_id,omitempty"`
	Text         string `json:"text,omitempty"`
	SpeakerID    string `json:"speaker_id,omitempty"`
	SpeakerName  string `json:"speaker_name,omitempty"`
	Route        string `json:"route,omitempty"` // "music" | "chat_ai" | "interrupt" | "native_xiaoai"
	Keyword      string `json:"keyword,omitempty"`
	MusicHandled bool   `json:"music_handled,omitempty"`
}

type instructionEnvelope struct {
	Type    string `json:"Type"`
	Line    string `json:"Line"`
	NewLine string `json:"NewLine"`
}

type rawInstructionLog struct {
	Header struct {
		Namespace string `json:"namespace"`
		Name      string `json:"name"`
		DialogID  string `json:"dialog_id"`
	} `json:"header"`
	Payload struct {
		IsFinal bool `json:"is_final"`
		Results []struct {
			Text string `json:"text"`
		} `json:"results"`
		Result struct {
			ID       string `json:"id"`
			NickName string `json:"nick_name"`
		} `json:"result"`
	} `json:"payload"`
}

// RequestLogger 将所有最终识别的用户请求与声纹事件写入 JSONL 文件。
type RequestLogger struct {
	mu             sync.Mutex
	enabled        bool
	filePath       string
	voiceprints    map[string]voiceprintInfo
	loggedDialog   map[string]struct{}
	dialogOrder    []string
	lastVoiceprint voiceprintInfo
}

func NewRequestLogger(cfg RequestLogConfig) *RequestLogger {
	return &RequestLogger{
		enabled:      cfg.IsEnabled(),
		filePath:     cfg.LogFile(),
		voiceprints:  make(map[string]voiceprintInfo),
		loggedDialog: make(map[string]struct{}),
	}
}

func (l *RequestLogger) UpdateConfig(cfg RequestLogConfig) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.enabled = cfg.IsEnabled()
	l.filePath = cfg.LogFile()
}

func (l *RequestLogger) FilePath() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.filePath
}

func (l *RequestLogger) Enabled() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.enabled
}

func (l *RequestLogger) LatestVoiceprint() (id, nickName string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.lastVoiceprint.ID, l.lastVoiceprint.NickName
}

// RecordEvent 解析 instruction 事件并记录最终用户请求及声纹结果。
func (l *RequestLogger) RecordEvent(event connect.Event, musicHandled bool, cfg *AppConfig) {
	if event.Event != "instruction" || event.Data == nil {
		return
	}
	l.mu.Lock()
	enabled := l.enabled
	l.mu.Unlock()
	if !enabled {
		return
	}

	line := extractInstructionLine(*event.Data)
	if line == "" {
		return
	}

	var msg rawInstructionLog
	if err := json.NewDecoder(strings.NewReader(line)).Decode(&msg); err != nil {
		return
	}
	if !strings.EqualFold(msg.Header.Namespace, "SpeechRecognizer") {
		return
	}

	dialogID := msg.Header.DialogID

	switch msg.Header.Name {
	case "VoiceprintRecognizeResult":
		vp := voiceprintInfo{
			ID:       strings.TrimSpace(msg.Payload.Result.ID),
			NickName: strings.TrimSpace(msg.Payload.Result.NickName),
		}
		if dialogID == "" || (vp.ID == "" && vp.NickName == "") {
			return
		}
		l.mu.Lock()
		l.trackDialogLocked(dialogID)
		l.voiceprints[dialogID] = vp
		l.lastVoiceprint = vp
		_, alreadyLogged := l.loggedDialog[dialogID]
		l.mu.Unlock()

		// 若声纹结果晚于 RecognizeResult 到达，补写一条可按 dialog_id 关联的记录。
		if alreadyLogged {
			l.append(RequestLogEntry{
				Timestamp:   time.Now().Format(time.RFC3339),
				Event:       "voiceprint",
				DialogID:    dialogID,
				SpeakerID:   vp.ID,
				SpeakerName: vp.NickName,
			})
		}

	case "RecognizeResult":
		if !msg.Payload.IsFinal || len(msg.Payload.Results) == 0 {
			return
		}
		text := strings.TrimSpace(msg.Payload.Results[0].Text)
		if text == "" {
			return
		}

		route, keyword := classifyRequestRoute(text, musicHandled, cfg)

		var vp voiceprintInfo
		l.mu.Lock()
		if dialogID != "" {
			l.trackDialogLocked(dialogID)
			vp = l.voiceprints[dialogID]
			l.loggedDialog[dialogID] = struct{}{}
		}
		l.mu.Unlock()

		l.append(RequestLogEntry{
			Timestamp:    time.Now().Format(time.RFC3339),
			Event:        "request",
			DialogID:     dialogID,
			Text:         text,
			SpeakerID:    vp.ID,
			SpeakerName:  vp.NickName,
			Route:        route,
			Keyword:      keyword,
			MusicHandled: musicHandled,
		})
	}
}

func classifyRequestRoute(text string, musicHandled bool, cfg *AppConfig) (route, keyword string) {
	if musicHandled {
		return "music", ""
	}
	if cfg != nil {
		decision, kw := cfg.instructionDecision(text)
		switch decision {
		case instructionDecisionCallAI:
			return "chat_ai", kw
		case instructionDecisionInterruptOnly:
			return "interrupt", kw
		}
	}
	return "native_xiaoai", ""
}

func extractInstructionLine(raw json.RawMessage) string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] == '"' || bytes.Equal(trimmed, []byte("null")) {
		return ""
	}
	var env instructionEnvelope
	if err := json.Unmarshal(trimmed, &env); err != nil {
		return ""
	}
	if env.Line != "" {
		return env.Line
	}
	return env.NewLine
}

func (l *RequestLogger) trackDialogLocked(dialogID string) {
	if _, ok := l.voiceprints[dialogID]; ok {
		return
	}
	if _, ok := l.loggedDialog[dialogID]; ok {
		return
	}
	l.dialogOrder = append(l.dialogOrder, dialogID)
	for len(l.dialogOrder) > maxDialogCacheSize {
		evict := l.dialogOrder[0]
		l.dialogOrder = l.dialogOrder[1:]
		delete(l.voiceprints, evict)
		delete(l.loggedDialog, evict)
	}
}

func (l *RequestLogger) append(entry RequestLogEntry) {
	data, err := json.Marshal(entry)
	if err != nil {
		log.Printf("⚠️ [request-log] 序列化失败: %v", err)
		return
	}
	data = append(data, '\n')

	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.enabled || l.filePath == "" {
		return
	}
	if dir := filepath.Dir(l.filePath); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			log.Printf("⚠️ [request-log] 创建日志目录失败 %s: %v", dir, err)
			return
		}
	}
	f, err := os.OpenFile(l.filePath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		log.Printf("⚠️ [request-log] 打开日志文件失败 %s: %v", l.filePath, err)
		return
	}
	defer f.Close()
	if _, err := f.Write(data); err != nil {
		log.Printf("⚠️ [request-log] 写入失败: %v", err)
	}
}

// ReadRecentRequests 倒序读取最近的语音指令记录（仅返回 event=="request" 且有文本的条目）。
func (l *RequestLogger) ReadRecentRequests(limit int) ([]RequestLogEntry, error) {
	if limit <= 0 || limit > 500 {
		limit = 200
	}
	l.mu.Lock()
	path := l.filePath
	l.mu.Unlock()
	if path == "" {
		return []RequestLogEntry{}, nil
	}
	f, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return []RequestLogEntry{}, nil
		}
		return nil, err
	}
	defer f.Close()

	all := make([]RequestLogEntry, 0, limit)
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var ent RequestLogEntry
		if err := json.Unmarshal([]byte(line), &ent); err != nil {
			continue
		}
		if ent.Event != "request" || strings.TrimSpace(ent.Text) == "" {
			continue
		}
		all = append(all, ent)
	}
	if len(all) > limit {
		all = all[len(all)-limit:]
	}
	for i, j := 0, len(all)-1; i < j; i, j = i+1, j-1 {
		all[i], all[j] = all[j], all[i]
	}
	return all, nil
}
