package services

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"
)

type LLMConfig struct {
	BaseURL       string
	Model         string
	Token         string
	OllamaBaseURL string
	OllamaModel   string
}

type LLMService struct {
	config         LLMConfig
	client         *http.Client
	semaphore      chan struct{}
	embedSemaphore chan struct{} // Ollama 单独限并发，搜索刷量时不会拖住付费 LLM 的名额，反之亦然
}

type ChatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type ChatRequest struct {
	Model    string        `json:"model,omitempty"`
	Messages []ChatMessage `json:"messages"`
}

type ChatResponse struct {
	Choices []struct {
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
	} `json:"choices"`
}

var (
	llmService *LLMService
	llmOnce    sync.Once
)

func GetLLMService() *LLMService {
	llmOnce.Do(func() {
		config := LLMConfig{
			BaseURL:       os.Getenv("LLM_BASE_URL"),
			Model:         os.Getenv("LLM_MODEL"),
			Token:         os.Getenv("LLM_TOKEN"),
			OllamaBaseURL: os.Getenv("OLLAMA_BASE_URL"),
			OllamaModel:   os.Getenv("OLLAMA_MODEL"),
		}

		if config.BaseURL == "" {
			config.BaseURL = "https://generativelanguage.googleapis.com/v1beta/openai/"
		}
		if config.Model == "" {
			config.Model = "gemini-1.5-flash"
		}
		if config.OllamaBaseURL == "" {
			config.OllamaBaseURL = "http://localhost:11434"
		}
		if config.OllamaModel == "" {
			config.OllamaModel = "quentinz/bge-base-zh-v1.5"
		}

		llmService = &LLMService{
			config: config,
			client: &http.Client{
				Timeout: 30 * time.Second,
			},
			semaphore:      make(chan struct{}, 5),
			embedSemaphore: make(chan struct{}, 3),
		}
	})
	return llmService
}

// callLLM 通用 OpenAI 兼容 HTTP 调用（CF Gateway / 原接口均适用），最多重试 3 次
func (s *LLMService) callLLM(baseURL, model, token, prompt string) (string, error) {
	s.semaphore <- struct{}{}
	defer func() { <-s.semaphore }()

	retryDelays := []time.Duration{3 * time.Second, 5 * time.Second, 8 * time.Second}
	maxAttempts := 1 + len(retryDelays) // 首次 + 3次重试

	reqBody := ChatRequest{
		Model: model,
		Messages: []ChatMessage{
			{Role: "user", Content: prompt},
		},
	}

	jsonData, err := json.Marshal(reqBody)
	if err != nil {
		return "", fmt.Errorf("marshal request failed: %v", err)
	}

	apiURL := strings.TrimSuffix(baseURL, "/") + "/chat/completions"

	var lastErr error
	for attempt := 0; attempt < maxAttempts; attempt++ {
		if attempt > 0 {
			delay := retryDelays[attempt-1]
			log.Printf("[LLM] 第 %d 次重试，等待 %v", attempt, delay)
			time.Sleep(delay)
		}

		req, err := http.NewRequest("POST", apiURL, bytes.NewBuffer(jsonData))
		if err != nil {
			return "", fmt.Errorf("create request failed: %v", err)
		}

		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+token)

		resp, err := s.client.Do(req)
		if err != nil {
			lastErr = fmt.Errorf("api request failed: %v", err)
			log.Printf("[LLM] 请求失败 (attempt %d/%d): %v", attempt+1, maxAttempts, err)
			continue
		}

		if resp.StatusCode != http.StatusOK {
			resp.Body.Close()
			lastErr = fmt.Errorf("api returned non-200 status: %s", resp.Status)
			log.Printf("[LLM] 非 200 状态码 (attempt %d/%d): %s", attempt+1, maxAttempts, resp.Status)
			continue
		}

		var chatResp ChatResponse
		if err := json.NewDecoder(resp.Body).Decode(&chatResp); err != nil {
			resp.Body.Close()
			lastErr = fmt.Errorf("decode response failed: %v", err)
			log.Printf("[LLM] 解析响应失败 (attempt %d/%d): %v", attempt+1, maxAttempts, err)
			continue
		}
		resp.Body.Close()

		if len(chatResp.Choices) > 0 {
			return strings.TrimSpace(chatResp.Choices[0].Message.Content), nil
		}

		return "", nil
	}

	return "", fmt.Errorf("LLM 调用失败（已重试 %d 次）: %v", len(retryDelays), lastErr)
}

// ==================== GenerateSEOMetadata ====================

// SEOMetadata 包含生成的 SEO 元数据
type SEOMetadata struct {
	Keywords    string `json:"keywords"`     // 逗号分隔的关键词列表
	Description string `json:"description"`  // 150 字以内的页面描述
	IsAd        bool   `json:"is_ad"`        // 是否为广告内容
	IndexStatus string `json:"index_status"` // indexable, noindex, blocked
}

// GenerateSEOMetadata 生成 SEO 关键词、描述和收录判定。优先走 Cloudflare AI Gateway，未配置时用 LLM_* 配置的接口
func (s *LLMService) GenerateSEOMetadata(title, content string) (*SEOMetadata, error) {
	baseURL, model, token := s.chatEndpoint()
	if token == "" {
		return nil, fmt.Errorf("未配置 CF_API_TOKEN 或 LLM_TOKEN")
	}
	resp, err := s.callLLM(baseURL, model, token, buildSEOPrompt(title, content))
	if err != nil {
		return nil, err
	}
	return parseSEOResponse(resp)
}

// chatEndpoint 返回要调用的对话接口：配置了 CF_GATEWAY_URL 和 CF_API_TOKEN 时用 Cloudflare AI Gateway
// （CF_GATEWAY_MODEL 为空时沿用 LLM_MODEL），否则用 LLM_BASE_URL / LLM_MODEL / LLM_TOKEN
func (s *LLMService) chatEndpoint() (baseURL, model, token string) {
	if url, tok := os.Getenv("CF_GATEWAY_URL"), os.Getenv("CF_API_TOKEN"); url != "" && tok != "" {
		model = os.Getenv("CF_GATEWAY_MODEL")
		if model == "" {
			model = s.config.Model
		}
		return url, model, tok
	}
	return s.config.BaseURL, s.config.Model, s.config.Token
}

// 送去做 SEO 和广告判定的正文长度：开头 800 字 + 结尾 400 字
const (
	seoPromptHeadRunes = 800
	seoPromptTailRunes = 400
)

func buildSEOPrompt(title, content string) string {
	// 取开头和结尾各一段：只看开头的话，把广告放在正文靠后的位置就能躲过检测
	contentForPrompt := content
	if runes := []rune(content); len(runes) > seoPromptHeadRunes+seoPromptTailRunes {
		contentForPrompt = string(runes[:seoPromptHeadRunes]) + "\n...（中间省略）...\n" + string(runes[len(runes)-seoPromptTailRunes:])
	}

	return fmt.Sprintf(`
# Role
你是 ZhuLink 的搜索结果编辑，不是营销文案写手。你的任务是给搜索引擎和读者提供准确、克制、页面专属的元信息。

# Tasks
1. 评估内容属性。当内容纯粹且明显属于【纯垃圾推广广告】（如：纯博彩引流、灰产拉群、纯 SEO 堆砌、无任何有效信息增量的商业硬广等）时，将 is_ad 标记为 true。
   - **核心判定**：如果内容旨在"诱导点击/消费特定违规平台为唯一目的"，且无任何信息增量，判定为 "AD"；如果内容是"中立地报道行业动态（包括敏感行业平台等新闻）、技术解析或事件说明、正常的优质站点/平台推荐"，则**不属于**广告，应正常处理。
   - **存疑从宽**：若内容有实质信息，包含行业新闻、平台动态、技术原理分析、客观事件描述、正常的优质站点推荐等信息价值，即使提及敏感平台，**一律不按广告处理**，正常生成关键词和描述。
2. 评估该帖子是否适合进入搜索引擎索引，返回 index_status：
   - "indexable"：原创度或人工推荐价值较高，有清晰信息增量，适合被搜索引擎索引。
   - "noindex"：页面可在站内展示，但不适合搜索引擎索引，例如普通 RSS 摘要搬运、短内容、重复优惠信息、低原创聚合、普通账号/套餐/薅羊毛教程、时效性很短的信息、仅转述外站且缺少个人判断。
   - "blocked"：应自动拦截的违规内容，例如纯垃圾广告、灰产引流、博彩色情、恶意欺诈、严重 NSFW、诱导绕过平台规则或明显违法违规内容。
3. 无论 index_status 是什么，都要基于标题和正文生成可入库的 SEO 关键词和页面描述。

# Output Requirements
- 请严格按照以下 JSON 格式返回，不要包含任何其他文字：
{"keywords":"关键词1,关键词2,关键词3,...","description":"页面描述","is_ad":false,"index_status":"indexable"}
- 如果判定为广告或需要拦截，将 is_ad 设置为 true，index_status 设置为 "blocked"，keywords 和 description 仍然必须正常生成。
- 如果内容正常但低原创/低搜索价值，将 is_ad 设置为 false，index_status 设置为 "noindex"。

## Keywords 要求:
1. 生成 5-8 个与文章高度相关的中文关键词
2. 关键词之间用英文逗号分隔
3. 包含文章的核心主题、技术栈、行业术语

## Description 要求:
1. 70-120 个中文字符，最多不超过 150 个中文字符。
2. 像人工编辑写给搜索结果的一句话：准确说明这页具体讲什么，不要替页面吹嘘价值。
3. 优先使用标题和正文里真实出现的专有名词、产品名、技术名词、事件名；不要编造正文没有的信息。
4. 可以自然提到作者视角、推荐理由、问题背景、实现方法、讨论对象，但必须来自正文可见内容。
5. 内容很短或只是外链推荐时，不要硬凑“深度分析/完整指南/全面解读”，只做朴素描述。
6. 不要包含 emoji 或特殊符号。
7. 禁止 AI 味和营销味表达，包括但不限于：
   - "本文介绍了"、"本文深入探讨"、"本文全面解析"、"本文将带你了解"
   - "帮助用户"、"为读者提供"、"具有重要意义"、"值得关注"、"不容错过"
   - "核心价值"、"关键亮点"、"深度剖析"、"全面了解"、"一文看懂"
   - "通过...实现..."、"显著提升"、"赋能"、"助力"、"生态"
8. 不要堆关键词，不要写成标题党，不要使用问句或感叹句。
9. 每个 description 必须页面专属。不要输出可套用到任何技术文章的空话。

## Description 风格示例:
❌ 差: "本文深入分析了 OAuth 协议的核心原理和实践价值，帮助开发者全面了解认证授权机制。"
✅ 好: "梳理 OAuth 临时令牌、回调地址和授权码交换流程，重点说明实际接入时容易踩坑的配置。"
❌ 差: "本文介绍了一款高效工具，能够显著提升用户的工作效率，值得开发者关注。"
✅ 好: "分享一款本地身份证扫描工具，重点说明离线处理、打印尺寸和隐私数据不上传的实现取舍。"

# Input Data
### Title: %s
### Content: %s

# Reminder
- 只返回 JSON，不要有任何其他文字。
- is_ad 必须是布尔值 true 或 false，不能是字符串。
- index_status 必须是 "indexable"、"noindex"、"blocked" 三者之一。
`, title, contentForPrompt)
}

func parseSEOResponse(responseContent string) (*SEOMetadata, error) {
	responseContent = strings.TrimSpace(responseContent)

	if strings.ToUpper(responseContent) == "AD" {
		return &SEOMetadata{Keywords: "AD", IsAd: true, IndexStatus: "blocked"}, nil
	}

	startIdx := strings.Index(responseContent, "{")
	endIdx := strings.LastIndex(responseContent, "}")
	if startIdx == -1 || endIdx == -1 || startIdx > endIdx {
		log.Printf("[LLM-SEO] 无法解析响应: %s", responseContent)
		return nil, fmt.Errorf("invalid JSON response")
	}
	jsonStr := responseContent[startIdx : endIdx+1]

	var seoResult SEOMetadata
	if err := json.Unmarshal([]byte(jsonStr), &seoResult); err != nil {
		log.Printf("[LLM-SEO] JSON 解析失败: %v, 原始内容: %s", err, jsonStr)
		return nil, fmt.Errorf("parse SEO metadata failed: %v", err)
	}

	seoResult.IndexStatus = strings.ToLower(strings.TrimSpace(seoResult.IndexStatus))
	switch seoResult.IndexStatus {
	case "indexable", "noindex", "blocked":
	case "":
		if seoResult.IsAd {
			seoResult.IndexStatus = "blocked"
		} else {
			seoResult.IndexStatus = "indexable"
		}
	default:
		log.Printf("[LLM-SEO] 非法 index_status: %s", seoResult.IndexStatus)
		seoResult.IndexStatus = "noindex"
	}
	if seoResult.IsAd {
		seoResult.IndexStatus = "blocked"
	}

	return &seoResult, nil
}

// ==================== GetEmbedding ====================

// GetEmbedding 调用 Ollama 获取文本向量
func (s *LLMService) GetEmbedding(ctx context.Context, text string) ([]float32, error) {
	if s.config.OllamaBaseURL == "" {
		return nil, fmt.Errorf("OLLAMA_BASE_URL 未配置")
	}

	// 排队也受 ctx 超时约束，搜索等不到名额就直接退化为纯关键词
	select {
	case s.embedSemaphore <- struct{}{}:
		defer func() { <-s.embedSemaphore }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}

	type OllamaEmbeddingRequest struct {
		Model  string `json:"model"`
		Prompt string `json:"prompt"`
	}

	type OllamaEmbeddingResponse struct {
		Embedding []float32 `json:"embedding"`
	}

	reqBody := OllamaEmbeddingRequest{
		Model:  s.config.OllamaModel,
		Prompt: text,
	}

	jsonData, err := json.Marshal(reqBody)
	if err != nil {
		return nil, fmt.Errorf("marshal request failed: %v", err)
	}

	apiURL := strings.TrimSuffix(s.config.OllamaBaseURL, "/") + "/api/embeddings"
	req, err := http.NewRequestWithContext(ctx, "POST", apiURL, bytes.NewBuffer(jsonData))
	if err != nil {
		return nil, fmt.Errorf("create request failed: %v", err)
	}

	req.Header.Set("Content-Type", "application/json")

	resp, err := s.client.Do(req)
	if err != nil {
		log.Printf("[Ollama] API 请求失败: %v", err)
		return nil, fmt.Errorf("ollama api request failed: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		log.Printf("[Ollama] API 返回非 200 状态码: %s", resp.Status)
		return nil, fmt.Errorf("ollama api returned non-200 status: %s", resp.Status)
	}

	var embeddingResp OllamaEmbeddingResponse
	if err := json.NewDecoder(resp.Body).Decode(&embeddingResp); err != nil {
		return nil, fmt.Errorf("decode response failed: %v", err)
	}

	if len(embeddingResp.Embedding) == 0 {
		return nil, fmt.Errorf("received empty embedding from ollama")
	}

	return embeddingResp.Embedding, nil
}
