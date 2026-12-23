package main

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/cxjava/open-xiaoai/pkg/music"
	"gopkg.in/yaml.v3"
)

type ServerConfig struct {
	Host string `yaml:"host"`
	Port int    `yaml:"port"`
}

// AuthUser 单用户凭证
type AuthUser struct {
	Username string `yaml:"username"`
	Password string `yaml:"password"`
}

// AuthConfig 多用户认证。users 为空则跳过验证
type AuthConfig struct {
	Users []AuthUser `yaml:"users"`
}

// InterruptConfig 打断配置：仅当关键词或唤醒词匹配时才打断
type InterruptConfig struct {
	Keywords     []string `yaml:"keywords"`      // 关键词列表，空则使用 call_ai_keywords
	MatchMode    string   `yaml:"match_mode"`    // exact, prefix, contains
	KwsInterrupt bool     `yaml:"kws_interrupt"` // 唤醒词(kws事件)也触发打断
}

// LLMConfig LLM API 配置，支持 OpenAI / Claude(OpenRouter) / DeepSeek 等
type LLMConfig struct {
	BaseURL string `yaml:"base_url"`
	APIKey  string `yaml:"api_key"`
	Model   string `yaml:"model"`
}

type PromptConfig struct {
	System     string `yaml:"system"`
	InjectTime bool   `yaml:"inject_time"`
	Timezone   string `yaml:"timezone"`
}

type ContextConfig struct {
	HistoryMaxLength int `yaml:"history_max_length"`
}

type CustomReply struct {
	Match string `yaml:"match"`
	Text  string `yaml:"text,omitempty"`
	URL   string `yaml:"url,omitempty"`
}

type AppConfig struct {
	Server         ServerConfig    `yaml:"server"`
	Auth           AuthConfig      `yaml:"auth"`
	Proxy          string          `yaml:"proxy"` // HTTP/SOCKS5 代理，如 http://127.0.0.1:7890
	LLM            LLMConfig       `yaml:"llm"`
	Prompt         PromptConfig    `yaml:"prompt"`
	Context        ContextConfig   `yaml:"context"`
	Interrupt      InterruptConfig `yaml:"interrupt"`
	CallAIKeywords []string        `yaml:"call_ai_keywords"`
	CustomReplies      []CustomReply   `yaml:"custom_replies"`
	Greeting           string          `yaml:"greeting"`
	GreetingQuietHours string          `yaml:"greeting_quiet_hours"`
	SpeakerName        string          `yaml:"speaker_name,omitempty"`
	ErrorMessage       string          `yaml:"error_message"`
	// ReplyPrefix 在 AI 第一句 TTS 之前播一段固定前缀，用于让用户区分
	// "这是 AI 在说" vs "这是小爱原生回复 / 音乐 / 系统提示音"。
	// 空字符串 = 关闭该前缀。配置文件未设置时使用默认值（见 defaultConfig）。
	// 注意：只在通过 LLM 走完整流程的 AI 回复前插入；自定义回复(custom_replies)、
	// 错误回退提示(error_message) 都不挂前缀——那些不是 AI 真正生成的内容。
	ReplyPrefix string            `yaml:"reply_prefix"`
	RequestLog  RequestLogConfig  `yaml:"request_log"`
	PWA         PWAConfig         `yaml:"pwa"`
	Music       music.MusicConfig `yaml:"music"`
}

var defaultInterruptKeywords = []string{"闭嘴", "停止", "暂停", "停一下", "不要说了", "别说了"}

type instructionDecision int

const (
	instructionDecisionIgnore instructionDecision = iota
	instructionDecisionInterruptOnly
	instructionDecisionCallAI
)

// GetLLM 返回 LLM 配置
func (c *AppConfig) GetLLM() LLMConfig {
	return c.LLM
}

func defaultConfig() *AppConfig {
	return &AppConfig{
		Server: ServerConfig{
			Host: "0.0.0.0",
			Port: 4399,
		},
		LLM: LLMConfig{
			BaseURL: "https://api.openai.com/v1",
			Model:   "gpt-4.1-mini",
		},
		Prompt:  PromptConfig{InjectTime: true, Timezone: "Asia/Shanghai"},
		Context: ContextConfig{HistoryMaxLength: 10},
		Interrupt: InterruptConfig{
			Keywords:     append([]string(nil), defaultInterruptKeywords...),
			MatchMode:    "prefix",
			KwsInterrupt: true,
		},
		CallAIKeywords:     []string{"请", "你"},
		Greeting:           "已连接",
		GreetingQuietHours: "21:00-08:00",
		ErrorMessage:       "出错了，请稍后再试吧！",
		ReplyPrefix:        "AI回复",
	}
}

func loadConfig(path string) (*AppConfig, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read config: %w", err)
	}

	return loadConfigFromBytes(data)
}

func loadConfigFromBytes(data []byte) (*AppConfig, error) {
	cfg := defaultConfig()

	if err := yaml.Unmarshal(data, cfg); err != nil {
		return nil, fmt.Errorf("parse config: %w", err)
	}
	return cfg, nil
}

// RequiresAuth 是否启用认证（users 非空）
func (c *AuthConfig) RequiresAuth() bool {
	return len(c.Users) > 0
}

// ValidateAuth 校验用户名密码
func (c *AuthConfig) ValidateAuth(username, password string) bool {
	for _, u := range c.Users {
		if u.Username == username && u.Password == password {
			return true
		}
	}
	return false
}

func (c *AppConfig) shouldCallAI(text string) bool {
	return c.callAIKeyword(text) != ""
}

func (c *AppConfig) callAIKeyword(text string) string {
	if len(c.CallAIKeywords) == 0 {
		return "*"
	}
	for _, kw := range c.CallAIKeywords {
		if strings.HasPrefix(text, kw) {
			return kw
		}
	}
	return ""
}

func (c *AppConfig) instructionDecision(text string) (instructionDecision, string) {
	if c.hasCustomReply(text) {
		return instructionDecisionCallAI, "custom_reply"
	}
	if kw := c.callAIKeyword(text); kw != "" {
		return instructionDecisionCallAI, kw
	}
	if kw := c.interruptKeyword(text); kw != "" {
		return instructionDecisionInterruptOnly, kw
	}
	return instructionDecisionIgnore, ""
}

func (c *AppConfig) hasCustomReply(text string) bool {
	for _, r := range c.CustomReplies {
		if r.Match == text {
			return true
		}
	}
	return false
}

func (c *AppConfig) shouldStopTTSBeforeHandling(text string) bool {
	return c.hasCustomReply(text)
}

// ShouldInterrupt 是否应打断：instruction 文本匹配关键词时返回 true
func (c *AppConfig) ShouldInterrupt(userText string) bool {
	return c.interruptKeyword(userText) != ""
}

func (c *AppConfig) interruptKeyword(userText string) string {
	keywords := append([]string(nil), c.Interrupt.Keywords...)
	keywords = append(keywords, c.CallAIKeywords...)
	if len(keywords) == 0 {
		return ""
	}
	text := strings.TrimSpace(userText)
	if text == "" {
		return ""
	}
	mode := strings.ToLower(c.Interrupt.MatchMode)
	if mode == "" {
		mode = "prefix"
	}
	for _, kw := range keywords {
		kw = strings.TrimSpace(kw)
		if kw == "" {
			continue
		}
		switch mode {
		case "exact":
			if text == kw {
				return kw
			}
		case "prefix":
			if strings.HasPrefix(text, kw) {
				return kw
			}
		case "contains":
			if strings.Contains(text, kw) {
				return kw
			}
		default:
			if strings.HasPrefix(text, kw) {
				return kw
			}
		}
	}
	return ""
}

// IsGreetingQuietAt 判断给定时间是否落在欢迎语静默时段内（按 prompt.timezone 计算，默认 Asia/Shanghai）。
func (c *AppConfig) IsGreetingQuietAt(now time.Time) bool {
	if c == nil || strings.TrimSpace(c.GreetingQuietHours) == "" {
		return false
	}
	tz := strings.TrimSpace(c.Prompt.Timezone)
	if tz == "" {
		tz = "Asia/Shanghai"
	}
	if loc, err := time.LoadLocation(tz); err == nil {
		now = now.In(loc)
	}
	return isInQuietHours(now, c.GreetingQuietHours)
}

func isInQuietHours(now time.Time, spec string) bool {
	parts := strings.Split(strings.TrimSpace(spec), "-")
	if len(parts) != 2 {
		return false
	}
	startMin, ok1 := parseHHMM(parts[0])
	endMin, ok2 := parseHHMM(parts[1])
	if !ok1 || !ok2 || startMin == endMin {
		return false
	}
	cur := now.Hour()*60 + now.Minute()
	if startMin < endMin {
		return cur >= startMin && cur < endMin
	}
	// 跨午夜时段，如 21:00-08:00
	return cur >= startMin || cur < endMin
}

func parseHHMM(s string) (int, bool) {
	parts := strings.Split(strings.TrimSpace(s), ":")
	if len(parts) != 2 {
		return 0, false
	}
	h, err1 := strconv.Atoi(parts[0])
	m, err2 := strconv.Atoi(parts[1])
	if err1 != nil || err2 != nil || h < 0 || h > 23 || m < 0 || m > 59 {
		return 0, false
	}
	return h*60 + m, true
}
