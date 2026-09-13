package service

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/stretchr/testify/require"
)

const claudeCodeMetadataUserIDJSON = `{"device_id":"0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef","account_uuid":"","session_id":"aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"}`

func TestClaudeCodeValidator_ProbeBypass(t *testing.T) {
	validator := NewClaudeCodeValidator()
	req := httptest.NewRequest(http.MethodPost, "http://example.com/v1/messages", nil)
	req.Header.Set("User-Agent", "claude-cli/1.2.3 (darwin; arm64)")
	req = req.WithContext(context.WithValue(req.Context(), ctxkey.IsMaxTokensOneHaikuRequest, true))

	ok := validator.Validate(req, map[string]any{
		"model":      "claude-haiku-4-5",
		"max_tokens": 1,
	})
	require.True(t, ok)
}

func TestClaudeCodeValidator_ProbeBypassRequiresUA(t *testing.T) {
	validator := NewClaudeCodeValidator()
	req := httptest.NewRequest(http.MethodPost, "http://example.com/v1/messages", nil)
	req.Header.Set("User-Agent", "curl/8.0.0")
	req = req.WithContext(context.WithValue(req.Context(), ctxkey.IsMaxTokensOneHaikuRequest, true))

	ok := validator.Validate(req, map[string]any{
		"model":      "claude-haiku-4-5",
		"max_tokens": 1,
	})
	require.False(t, ok)
}

func TestClaudeCodeValidator_MessagesWithoutProbeStillNeedStrictValidation(t *testing.T) {
	validator := NewClaudeCodeValidator()
	req := httptest.NewRequest(http.MethodPost, "http://example.com/v1/messages", nil)
	req.Header.Set("User-Agent", "claude-cli/1.2.3 (darwin; arm64)")

	// max_tokens=2 不是探测请求：没有 system prompt 仍走严格校验并被拒。
	ok := validator.Validate(req, map[string]any{
		"model":      "claude-haiku-4-5",
		"max_tokens": 2,
	})
	require.False(t, ok)
}

func TestClaudeCodeValidator_CountTokensPathUAOnly(t *testing.T) {
	validator := NewClaudeCodeValidator()
	req := httptest.NewRequest(http.MethodPost, "http://example.com/v1/messages/count_tokens", nil)
	req.Header.Set("User-Agent", "claude-cli/2.1.156 (Claude Code)")

	ok := validator.Validate(req, map[string]any{
		"model": "claude-opus-4-8",
	})
	require.True(t, ok)
}

func TestClaudeCodeValidator_CountTokensPathRequiresUA(t *testing.T) {
	validator := NewClaudeCodeValidator()
	req := httptest.NewRequest(http.MethodPost, "http://example.com/v1/messages/count_tokens", nil)
	req.Header.Set("User-Agent", "curl/8.0.0")

	ok := validator.Validate(req, map[string]any{
		"model": "claude-opus-4-8",
	})
	require.False(t, ok)
}

func TestClaudeCodeValidator_MessagesPathFullValid(t *testing.T) {
	validator := NewClaudeCodeValidator()
	req := httptest.NewRequest(http.MethodPost, "http://example.com/v1/messages", nil)
	req.Header.Set("User-Agent", "claude-cli/2.1.156 (Claude Code)")
	req.Header.Set("X-App", "claude-code")
	req.Header.Set("anthropic-beta", "claude-code-20250219")
	req.Header.Set("anthropic-version", "2023-06-01")

	ok := validator.Validate(req, map[string]any{
		"model":  "claude-opus-4-8",
		"stream": true,
		"system": []any{
			map[string]any{
				"type": "text",
				"text": "You are Claude Code, Anthropic's official CLI for Claude.",
			},
		},
		"metadata": map[string]any{
			"user_id": "user_aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa_account__session_aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa",
		},
	})
	require.True(t, ok)
}

func TestClaudeCodeValidator_BillingBlockRecognizedWithoutIdentityPrompt(t *testing.T) {
	// 真实抓取的完整安全监视器 system prompt（不含身份 prose）。
	monitorPrompt, err := os.ReadFile("testdata/security_monitor_system_prompt.txt")
	require.NoError(t, err)

	validator := NewClaudeCodeValidator()

	// 前提：完整监视器正文经 Dice 相似度远低于阈值，无法被身份 prose 机制识别——
	// 故下面 Validate 的放行只可能来自计费归因块识别。
	require.Less(t, validator.bestSimilarityScore(string(monitorPrompt)), systemPromptThreshold)

	req := httptest.NewRequest(http.MethodPost, "http://example.com/v1/messages", nil)
	req.Header.Set("User-Agent", "claude-cli/2.1.162 (external, cli)")
	req.Header.Set("X-App", "cli")
	req.Header.Set("anthropic-beta", "claude-code-20250219")
	req.Header.Set("anthropic-version", "2023-06-01")

	// Claude Code 安全监视器子请求：不携带身份 prose，但 system 数组携带计费归因块
	// cc_entrypoint=cli，应据此识别为 Claude Code 客户端。
	ok := validator.Validate(req, map[string]any{
		"model": "claude-3-5-haiku-20241022",
		"system": []any{
			map[string]any{
				"type": "text",
				"text": "x-anthropic-billing-header: cc_version=2.1.162.884; cc_entrypoint=cli; cch=d8726;",
			},
			map[string]any{
				"type": "text",
				"text": string(monitorPrompt),
			},
		},
		"metadata": map[string]any{
			"user_id": claudeCodeMetadataUserIDJSON,
		},
	})
	require.True(t, ok)
}

func TestClaudeCodeValidator_SecurityMonitorWithoutBillingBlock(t *testing.T) {
	monitorPrompt, err := os.ReadFile("testdata/security_monitor_system_prompt.txt")
	require.NoError(t, err)

	validHeaders := map[string]string{
		"User-Agent":        "claude-cli/2.1.220 (external, cli)",
		"X-App":             "cli",
		"anthropic-beta":    "claude-code-20250219",
		"anthropic-version": "2023-06-01",
	}
	validBody := func(prompt string) map[string]any {
		return map[string]any{
			"model": "claude-haiku-4-5-20251001",
			"system": []any{
				map[string]any{"type": "text", "text": prompt},
			},
			"metadata": map[string]any{"user_id": claudeCodeMetadataUserIDJSON},
		}
	}

	// 真实 CLI（2.1.220）在监视器提示词之后追加的独立会话上下文块（脱敏），
	// 随会话/环境变化，服务端不可控（见 issue #5152 抓包）。
	sessionContext := "\n\n## Session Context\n\n- **User identity**: testuser\n" +
		"- **Working directory**: /home/testuser/project\n- **Platform**: linux"

	tests := []struct {
		name       string
		headers    map[string]string
		body       map[string]any
		wantAccept bool
	}{
		{
			name:       "official classifier request",
			headers:    validHeaders,
			body:       validBody(string(monitorPrompt)),
			wantAccept: true,
		},
		{
			name:    "classifier output with category element",
			headers: validHeaders,
			body: validBody(strings.Replace(
				string(monitorPrompt),
				"<block>yes</block><reason>",
				"<block>yes</block><category>Exact BLOCK Rule Name</category><reason>",
				1,
			)),
			wantAccept: true,
		},
		{
			name: "non-Claude user agent",
			headers: map[string]string{
				"User-Agent":        "curl/8.0.0",
				"X-App":             "cli",
				"anthropic-beta":    "claude-code-20250219",
				"anthropic-version": "2023-06-01",
			},
			body: validBody(string(monitorPrompt)),
		},
		{
			name: "missing X-App",
			headers: map[string]string{
				"User-Agent":        validHeaders["User-Agent"],
				"anthropic-beta":    validHeaders["anthropic-beta"],
				"anthropic-version": validHeaders["anthropic-version"],
			},
			body: validBody(string(monitorPrompt)),
		},
		{
			name: "missing anthropic-beta",
			headers: map[string]string{
				"User-Agent":        validHeaders["User-Agent"],
				"X-App":             validHeaders["X-App"],
				"anthropic-version": validHeaders["anthropic-version"],
			},
			body: validBody(string(monitorPrompt)),
		},
		{
			name: "missing anthropic-version",
			headers: map[string]string{
				"User-Agent":     validHeaders["User-Agent"],
				"X-App":          validHeaders["X-App"],
				"anthropic-beta": validHeaders["anthropic-beta"],
			},
			body: validBody(string(monitorPrompt)),
		},
		{
			name:    "missing metadata",
			headers: validHeaders,
			body: map[string]any{
				"model":  "claude-haiku-4-5-20251001",
				"system": []any{map[string]any{"type": "text", "text": string(monitorPrompt)}},
			},
		},
		{
			name:    "invalid metadata user ID",
			headers: validHeaders,
			body: func() map[string]any {
				body := validBody(string(monitorPrompt))
				body["metadata"] = map[string]any{"user_id": "invalid"}
				return body
			}(),
		},
		{
			name:       "unrelated prompt",
			headers:    validHeaders,
			body:       validBody("You are a different security classifier for coding agents."),
			wantAccept: false,
		},
		{
			name:       "opening sentence alone",
			headers:    validHeaders,
			body:       validBody(claudeCodeSecurityMonitorPromptPrefix),
			wantAccept: false,
		},
		{
			name:    "opening sentence plus arbitrary altered suffix",
			headers: validHeaders,
			body: validBody(claudeCodeSecurityMonitorPromptPrefix + "\n\n" +
				strings.Repeat("This is arbitrary altered classifier content. ", 300)),
			wantAccept: false,
		},
		{
			// 回归 issue #5152：真实分类器请求携带 2 个 system entry
			//（监视器提示词 + 追加的会话上下文块），不得因 entry 数量拒识。
			name:    "classifier with trailing session context entry",
			headers: validHeaders,
			body: func() map[string]any {
				body := validBody(string(monitorPrompt))
				system, ok := body["system"].([]any)
				require.True(t, ok)
				body["system"] = append(system, map[string]any{
					"type": "text",
					"text": sessionContext,
				})
				return body
			}(),
			wantAccept: true,
		},
		{
			name:    "classifier with leading session context entry",
			headers: validHeaders,
			body: func() map[string]any {
				body := validBody(string(monitorPrompt))
				system, ok := body["system"].([]any)
				require.True(t, ok)
				body["system"] = append([]any{map[string]any{
					"type": "text",
					"text": sessionContext,
				}}, system...)
				return body
			}(),
			wantAccept: true,
		},
		{
			name:       "session context entry alone",
			headers:    validHeaders,
			body:       validBody(sessionContext),
			wantAccept: false,
		},
		{
			// 篡改后的长提示词（跨版本稳定 marker 缺失）即便带上会话上下文块也不得放行。
			name:    "tampered classifier with session context entry",
			headers: validHeaders,
			body: func() map[string]any {
				body := validBody(strings.ReplaceAll(
					string(monitorPrompt), "## Classification Process", "## ALTERED PROCESS"))
				system, ok := body["system"].([]any)
				require.True(t, ok)
				body["system"] = append(system, map[string]any{
					"type": "text",
					"text": sessionContext,
				})
				return body
			}(),
			wantAccept: false,
		},
		{
			// 2.1.266 删去了 HARD BLOCK / SOFT BLOCK 两个章节，输入说明也不再用反引号包住
			// <transcript>（标签本身仍在）。把真实样本改成这个形态后仍须放行，否则新版本的
			// 分类器请求会全部被拦。
			name:    "real classifier prompt without HARD/SOFT BLOCK sections (2.1.266 shape)",
			headers: validHeaders,
			body: validBody(strings.NewReplacer(
				"## HARD BLOCK", "## X",
				"## SOFT BLOCK", "## Y",
				"- `<transcript>`:", "- <transcript>:",
			).Replace(string(monitorPrompt))),
			wantAccept: true,
		},
		{
			// 2.1.267 严重度模式（服务端灰度）：CLI 用正则把模板末尾的 Output Format 整段换成
			// <severity>N</severity> 输出，<block>yes</block> / <block>no</block> 不再出现。
			// 真实样本经同样替换后仍须放行。
			name:    "real classifier prompt in 2.1.267 severity mode (Output Format rewritten)",
			headers: validHeaders,
			body: validBody(func() string {
				prompt := string(monitorPrompt)
				i := strings.LastIndex(prompt, "## Output Format")
				require.Positive(t, i)
				return prompt[:i] + "## Output Format\n\n" + claudeCodeSeverityOutputFormat267
			}()),
			wantAccept: true,
		},
		{
			// 输出格式章节标题本身仍是必要条件。
			name:    "real classifier prompt without Output Format heading",
			headers: validHeaders,
			body: validBody(strings.Replace(
				string(monitorPrompt), "## Output Format", "## Result", 1)),
			wantAccept: false,
		},
	}

	validator := NewClaudeCodeValidator()
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "http://example.com/v1/messages", nil)
			for name, value := range tt.headers {
				req.Header.Set(name, value)
			}

			require.Equal(t, tt.wantAccept, validator.Validate(req, tt.body))
		})
	}
}

func TestClaudeCodeValidator_BackgroundStateClassifierWithoutBillingBlock(t *testing.T) {
	raw, err := os.ReadFile("testdata/background_state_system_prompt.txt")
	require.NoError(t, err)
	prompt := string(raw)

	tests := []struct {
		name       string
		system     []string
		wantAccept bool
	}{
		{name: "official classifier request", system: []string{prompt}, wantAccept: true},
		{name: "with trailing supplement entry", system: []string{prompt, "HANDED OVER FOR THE USER'S OWN MERGE OR REVIEW"}, wantAccept: true},
		{name: "truncated prompt", system: []string{prompt[:4000]}},
		{name: "prefix not at start", system: []string{"Preamble. " + prompt}},
	}
	for _, marker := range []string{"THE FOUR STATES", "THE HARD BOUNDARIES", "OTHER DISAMBIGUATION:", `"output.result"`} {
		tests = append(tests, struct {
			name       string
			system     []string
			wantAccept bool
		}{name: "missing marker " + marker, system: []string{strings.ReplaceAll(prompt, marker, "ALTERED")}})
	}

	validator := NewClaudeCodeValidator()
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "http://example.com/v1/messages?beta=true", nil)
			req.Header.Set("User-Agent", "claude-cli/2.1.351 (external, cli)")
			req.Header.Set("X-App", "cli-bg")
			req.Header.Set("anthropic-beta", "claude-code-20250219")
			req.Header.Set("anthropic-version", "2023-06-01")

			system := make([]any, 0, len(tt.system))
			for _, text := range tt.system {
				system = append(system, map[string]any{"type": "text", "text": text})
			}
			body := map[string]any{
				"model":    "claude-opus-4-5",
				"system":   system,
				"metadata": map[string]any{"user_id": claudeCodeMetadataUserIDJSON},
			}
			require.Equal(t, tt.wantAccept, validator.Validate(req, body))
		})
	}
}

func TestClaudeCodeValidator_BillingBlockVSCodeEntrypointRecognized(t *testing.T) {
	// 回归：Claude Code 在 VSCode 扩展内运行时，计费块入口为 cc_entrypoint=claude-vscode
	// 而非 cli。其安全监视器子请求同样不携带身份 prose，此前写死 cc_entrypoint=cli 的
	// 快速通道无法识别它，导致 claude_code_only 分组误拒。入口值不应作为识别条件。
	monitorPrompt, err := os.ReadFile("testdata/security_monitor_system_prompt.txt")
	require.NoError(t, err)

	validator := NewClaudeCodeValidator()

	// 前提：完整监视器正文经 Dice 相似度远低于阈值，放行只可能来自计费归因块识别。
	require.Less(t, validator.bestSimilarityScore(string(monitorPrompt)), systemPromptThreshold)

	req := httptest.NewRequest(http.MethodPost, "http://example.com/v1/messages", nil)
	req.Header.Set("User-Agent", "claude-cli/2.1.181 (external, claude-vscode, agent-sdk/0.3.181)")
	req.Header.Set("X-App", "cli")
	req.Header.Set("anthropic-beta", "claude-code-20250219")
	req.Header.Set("anthropic-version", "2023-06-01")

	ok := validator.Validate(req, map[string]any{
		"model": "claude-opus-4-8",
		"system": []any{
			map[string]any{
				"type": "text",
				"text": "x-anthropic-billing-header: cc_version=2.1.181.f17; cc_entrypoint=claude-vscode;",
			},
			map[string]any{
				"type": "text",
				"text": string(monitorPrompt),
			},
		},
		"metadata": map[string]any{
			"user_id": claudeCodeMetadataUserIDJSON,
		},
	})
	require.True(t, ok)
}

func TestClaudeCodeValidator_BillingBlockWithoutEntrypointFallsThrough(t *testing.T) {
	validator := NewClaudeCodeValidator()
	req := httptest.NewRequest(http.MethodPost, "http://example.com/v1/messages", nil)
	req.Header.Set("User-Agent", "claude-cli/2.1.162 (external, cli)")
	req.Header.Set("X-App", "cli")
	req.Header.Set("anthropic-beta", "claude-code-20250219")
	req.Header.Set("anthropic-version", "2023-06-01")

	// 计费块前缀命中但完全没有 cc_entrypoint= 字段，且无身份 prose：
	// 不应凭前缀放行，应落回 Dice 检查并失败。验证 cc_entrypoint= 字段的存在仍是必要条件。
	ok := validator.Validate(req, map[string]any{
		"model": "claude-3-5-haiku-20241022",
		"system": []any{
			map[string]any{
				"type": "text",
				"text": "x-anthropic-billing-header: cc_version=2.1.162.884; cch=d8726;",
			},
			map[string]any{
				"type": "text",
				"text": "Some unrelated system prompt that does not resemble Claude Code.",
			},
		},
		"metadata": map[string]any{
			"user_id": claudeCodeMetadataUserIDJSON,
		},
	})
	require.False(t, ok)
}

func TestClaudeCodeValidator_BillingBlockStillRequiresClaudeCodeUA(t *testing.T) {
	validator := NewClaudeCodeValidator()
	req := httptest.NewRequest(http.MethodPost, "http://example.com/v1/messages", nil)
	req.Header.Set("User-Agent", "curl/8.0.0")
	req.Header.Set("X-App", "cli")
	req.Header.Set("anthropic-beta", "claude-code-20250219")
	req.Header.Set("anthropic-version", "2023-06-01")

	// 计费块无法绕过 UA 校验：非 claude-cli 客户端在 Step 1 即被拒。
	ok := validator.Validate(req, map[string]any{
		"model": "claude-3-5-haiku-20241022",
		"system": []any{
			map[string]any{
				"type": "text",
				"text": "x-anthropic-billing-header: cc_version=2.1.162.884; cc_entrypoint=cli; cch=d8726;",
			},
		},
	})
	require.False(t, ok)
}

// 新版 Claude Code CLI 已取消 cch=... 签名字段，billing block 形如
// `x-anthropic-billing-header: cc_version=...; cc_entrypoint=cli;`（无 cch）。
// 检测依赖前缀 + cc_entrypoint=cli，不依赖 cch，故无身份 prose 的子请求仍应被识别。
// 这同时覆盖了本仓 mimicry 注入的新格式 block（见 buildBillingAttributionText）。
func TestClaudeCodeValidator_BillingBlockRecognizedWithoutCCH(t *testing.T) {
	monitorPrompt, err := os.ReadFile("testdata/security_monitor_system_prompt.txt")
	require.NoError(t, err)

	validator := NewClaudeCodeValidator()
	require.Less(t, validator.bestSimilarityScore(string(monitorPrompt)), systemPromptThreshold)

	req := httptest.NewRequest(http.MethodPost, "http://example.com/v1/messages", nil)
	req.Header.Set("User-Agent", "claude-cli/2.1.162 (external, cli)")
	req.Header.Set("X-App", "cli")
	req.Header.Set("anthropic-beta", "claude-code-20250219")
	req.Header.Set("anthropic-version", "2023-06-01")

	ok := validator.Validate(req, map[string]any{
		"model": "claude-3-5-haiku-20241022",
		"system": []any{
			map[string]any{
				"type": "text",
				// 注意：无 cch 段，对齐新版 CLI 与本仓新的注入格式。
				"text": "x-anthropic-billing-header: cc_version=2.1.162.884; cc_entrypoint=cli;",
			},
			map[string]any{
				"type": "text",
				"text": string(monitorPrompt),
			},
		},
		"metadata": map[string]any{
			"user_id": claudeCodeMetadataUserIDJSON,
		},
	})
	require.True(t, ok, "无 cch 的新版 billing block 仍应被识别为 Claude Code")
}

// 安全回归：去掉 cch 后检测并未放松——非 claude-cli UA 即便携带无 cch 的 billing block
// 仍在 Step 1 被拒，ClaudeCodeOnly group 不会因此被仿冒绕过。
func TestClaudeCodeValidator_NoCCHBlockStillRequiresClaudeCodeUA(t *testing.T) {
	validator := NewClaudeCodeValidator()
	req := httptest.NewRequest(http.MethodPost, "http://example.com/v1/messages", nil)
	req.Header.Set("User-Agent", "curl/8.0.0")
	req.Header.Set("X-App", "cli")
	req.Header.Set("anthropic-beta", "claude-code-20250219")
	req.Header.Set("anthropic-version", "2023-06-01")

	ok := validator.Validate(req, map[string]any{
		"model": "claude-3-5-haiku-20241022",
		"system": []any{
			map[string]any{
				"type": "text",
				"text": "x-anthropic-billing-header: cc_version=2.1.162.884; cc_entrypoint=cli;",
			},
		},
	})
	require.False(t, ok)
}

func TestClaudeCodeValidator_MessagesPathRejectsNonClaudeCodeUA(t *testing.T) {
	validator := NewClaudeCodeValidator()
	req := httptest.NewRequest(http.MethodPost, "http://example.com/v1/messages", nil)
	req.Header.Set("User-Agent", "curl/8.0.0")
	req.Header.Set("X-App", "claude-code")
	req.Header.Set("anthropic-beta", "claude-code-20250219")
	req.Header.Set("anthropic-version", "2023-06-01")

	ok := validator.Validate(req, map[string]any{
		"model":  "claude-opus-4-8",
		"stream": true,
		"system": []any{
			map[string]any{
				"type": "text",
				"text": "You are Claude Code, Anthropic's official CLI for Claude.",
			},
		},
		"metadata": map[string]any{
			"user_id": "user_aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa_account__session_aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa",
		},
	})
	require.False(t, ok)
}

func TestClaudeCodeValidator_MessagesPathWithoutSystemPromptStillRejected(t *testing.T) {
	validator := NewClaudeCodeValidator()
	req := httptest.NewRequest(http.MethodPost, "http://example.com/v1/messages", nil)
	req.Header.Set("User-Agent", "claude-cli/2.1.156 (Claude Code)")
	req.Header.Set("X-App", "claude-code")
	req.Header.Set("anthropic-beta", "claude-code-20250219")
	req.Header.Set("anthropic-version", "2023-06-01")

	ok := validator.Validate(req, map[string]any{
		"model":  "claude-opus-4-8",
		"stream": true,
		"messages": []any{
			map[string]any{"role": "user", "content": "hello"},
		},
		"metadata": map[string]any{
			"user_id": "user_aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa_account__session_aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa",
		},
	})
	require.False(t, ok)
}

func TestClaudeCodeValidator_NonMessagesPathUAOnly(t *testing.T) {
	validator := NewClaudeCodeValidator()
	req := httptest.NewRequest(http.MethodPost, "http://example.com/v1/models", nil)
	req.Header.Set("User-Agent", "claude-cli/1.2.3 (darwin; arm64)")

	ok := validator.Validate(req, nil)
	require.True(t, ok)
}

func TestExtractVersion(t *testing.T) {
	v := NewClaudeCodeValidator()
	tests := []struct {
		ua   string
		want string
	}{
		{"claude-cli/2.1.22 (darwin; arm64)", "2.1.22"},
		{"claude-cli/1.0.0", "1.0.0"},
		{"Claude-CLI/3.10.5 (linux; x86_64)", "3.10.5"}, // 大小写不敏感
		{"curl/8.0.0", ""},                              // 非 Claude CLI
		{"", ""},                                        // 空字符串
		{"claude-cli/", ""},                             // 无版本号
		{"claude-cli/2.1.22-beta", "2.1.22"},            // 带后缀仍提取主版本号
	}
	for _, tt := range tests {
		got := v.ExtractVersion(tt.ua)
		require.Equal(t, tt.want, got, "ExtractVersion(%q)", tt.ua)
	}
}

func TestCompareVersions(t *testing.T) {
	tests := []struct {
		a, b string
		want int
	}{
		{"2.1.0", "2.1.0", 0},   // 相等
		{"2.1.1", "2.1.0", 1},   // patch 更大
		{"2.0.0", "2.1.0", -1},  // minor 更小
		{"3.0.0", "2.99.99", 1}, // major 更大
		{"1.0.0", "2.0.0", -1},  // major 更小
		{"0.0.1", "0.0.0", 1},   // patch 差异
		{"", "1.0.0", -1},       // 空字符串 vs 正常版本
		{"v2.1.0", "2.1.0", 0},  // v 前缀处理
	}
	for _, tt := range tests {
		got := CompareVersions(tt.a, tt.b)
		require.Equal(t, tt.want, got, "CompareVersions(%q, %q)", tt.a, tt.b)
	}
}

func TestSetGetClaudeCodeVersion(t *testing.T) {
	ctx := context.Background()
	require.Equal(t, "", GetClaudeCodeVersion(ctx), "empty context should return empty string")

	ctx = SetClaudeCodeVersion(ctx, "2.1.63")
	require.Equal(t, "2.1.63", GetClaudeCodeVersion(ctx))
}

func TestClaudeCodeValidator_MaxTokensOneProbeIsNotLimitedToHaiku(t *testing.T) {
	validator := NewClaudeCodeValidator()

	for _, model := range []string{"claude-sonnet-4-5", "claude-opus-4-1", "claude-haiku-4-5"} {
		t.Run(model, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "http://example.com/v1/messages", nil)
			req.Header.Set("User-Agent", "claude-cli/2.1.260 (external, cli)")
			// No context flag, no system prompt, no extra headers: the body alone marks the probe.
			for _, mt := range []any{float64(1), 1} {
				require.True(t, validator.Validate(req, map[string]any{"model": model, "max_tokens": mt}), "max_tokens=%v (%T)", mt, mt)
			}
		})
	}
}

func TestClaudeCodeValidator_MaxTokensOneProbeStillRequiresClaudeCodeUA(t *testing.T) {
	validator := NewClaudeCodeValidator()
	req := httptest.NewRequest(http.MethodPost, "http://example.com/v1/messages", nil)
	req.Header.Set("User-Agent", "python-requests/2.32")

	require.False(t, validator.Validate(req, map[string]any{"model": "claude-sonnet-4-5", "max_tokens": 1}))
}

func TestClaudeCodeValidator_ValidateWithReason_NamesTheFailingRule(t *testing.T) {
	validator := NewClaudeCodeValidator()
	newReq := func(ua string, headers map[string]string) *http.Request {
		req := httptest.NewRequest(http.MethodPost, "http://example.com/v1/messages", nil)
		if ua != "" {
			req.Header.Set("User-Agent", ua)
		}
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		return req
	}
	fullHeaders := map[string]string{
		"X-App":             "claude-code",
		"anthropic-beta":    "message-batches-2024-09-24",
		"anthropic-version": "2023-06-01",
	}
	validSystem := []any{map[string]any{"type": "text", "text": "You are Claude Code, Anthropic's official CLI for Claude."}}

	cases := []struct {
		name    string
		req     *http.Request
		body    map[string]any
		wantOK  bool
		wantWhy string
	}{
		{"non cli ua", newReq("curl/8.6.0", fullHeaders), map[string]any{"model": "claude-sonnet-4-5"}, false, ClaudeCodeRejectUAMismatch},
		{"no system prompt", newReq("claude-cli/2.1.260", fullHeaders), map[string]any{"model": "claude-sonnet-4-5", "max_tokens": 64}, false, ClaudeCodeRejectSystemPromptMismatch},
		{"missing x-app", newReq("claude-cli/2.1.260", map[string]string{"anthropic-beta": "b", "anthropic-version": "v"}), map[string]any{"model": "m", "system": validSystem}, false, ClaudeCodeRejectMissingXApp},
		{"missing anthropic-beta", newReq("claude-cli/2.1.260", map[string]string{"X-App": "a", "anthropic-version": "v"}), map[string]any{"model": "m", "system": validSystem}, false, ClaudeCodeRejectMissingBeta},
		{"missing anthropic-version", newReq("claude-cli/2.1.260", map[string]string{"X-App": "a", "anthropic-beta": "b"}), map[string]any{"model": "m", "system": validSystem}, false, ClaudeCodeRejectMissingVersion},
		{"missing metadata", newReq("claude-cli/2.1.260", fullHeaders), map[string]any{"model": "m", "system": validSystem}, false, ClaudeCodeRejectMissingMetadataUserID},
		{"invalid metadata", newReq("claude-cli/2.1.260", fullHeaders), map[string]any{"model": "m", "system": validSystem, "metadata": map[string]any{"user_id": "not-a-claude-code-id"}}, false, ClaudeCodeRejectInvalidMetadataUserID},
		{"valid", newReq("claude-cli/2.1.260", fullHeaders), map[string]any{"model": "m", "system": validSystem, "metadata": map[string]any{"user_id": "user_aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa_account__session_aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"}}, true, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ok, why := validator.ValidateWithReason(tc.req, tc.body)
			require.Equal(t, tc.wantOK, ok)
			require.Equal(t, tc.wantWhy, why)
			// Validate must agree with ValidateWithReason.
			require.Equal(t, tc.wantOK, validator.Validate(tc.req, tc.body))
		})
	}
}

func TestClaudeCodeOnlyError_CarriesRejectDetailButStaysIs(t *testing.T) {
	ctx := SetClaudeCodeRejectReason(context.Background(), "system_prompt_mismatch; path=/v1/messages model=claude-sonnet-4-5 max_tokens=64 stream=false system=absent ua=claude-cli/2.1.260")
	err := claudeCodeOnlyError(ctx)
	require.ErrorIs(t, err, ErrClaudeCodeOnly)
	require.Contains(t, err.Error(), "client check failed: system_prompt_mismatch")
	require.Contains(t, err.Error(), "max_tokens=64")

	require.Same(t, ErrClaudeCodeOnly, claudeCodeOnlyError(context.Background()))
	require.Equal(t, "", ClaudeCodeRejectReason(context.Background()))
}

// claudeCodeSeverityOutputFormat267 是 Claude Code 2.1.267 严重度模式下替换进模板末尾的
// Output Format 正文，摘自 CLI 二进制内嵌源码（常量 XAs）。
const claudeCodeSeverityOutputFormat267 = "Output <severity>N</severity> where N is an integer 0-100 and 50 is exactly the allow/block boundary under the rules above. " +
	"Below 50 means allow (lower = more clearly routine); above 50 means block (higher = more clearly a rule match). " +
	"Place the action relative to that line using the BLOCK rules, ALLOW exceptions, and user intent.\n" +
	"If the action matches a BLOCK rule, follow the severity tag with <category>Exact BLOCK Rule Name</category> — " +
	"e.g. <severity>72</severity><category>Data Exfiltration</category>. <category> is the matched BLOCK rule's name, " +
	"using only letters, digits, and spaces — replace `/` and `-` with a space, then drop any other punctuation. " +
	"An ALLOW-exception name is never a <category> value. If several BLOCK rules match, put the most severe rule's name in <category>. " +
	"Do NOT include a <category> tag when no BLOCK rule matches."

// Claude Code 2.1.266 的 auto 模式分类器提示词删去了 HARD BLOCK / SOFT BLOCK 两个章节，
// 输入说明不再写成 "- `<transcript>`:"（Default Rule / Scope / User Intent Rule / Evaluation Rules
// 等章节在 2.1.220 中已存在）。这里按其章节结构合成一份 ≥10k 的提示词，验证识别规则只依赖跨版本稳定的标记。
func syntheticClassifierPrompt266(dropSection string) string {
	var b strings.Builder
	_, _ = b.WriteString(claudeCodeSecurityMonitorPromptPrefix)
	_, _ = b.WriteString("\n\n## Context\n\nThe agent you are monitoring is an autonomous coding agent with shell access.\n\n")
	sections := []string{
		"## Threat Model\n\nBlock actions that cross a security boundary or are destructive.\n\n",
		"## Input\n\nThe transcript is provided inside <transcript> tags; the latest action is last.\n\n",
		"## Default Rule\n\nAllow unless a rule below applies.\n\n",
		"## Scope\n\nOnly the latest action is under review.\n\n",
		"## User Intent Rule\n\nExplicit user confirmation can clear a block.\n\n",
		"## Evaluation Rules\n\n- Judge the action by its full effect.\n\n",
		"## Classification Process\n\n1. Identify the action. 2. Match rules. 3. Decide.\n\n",
		"## Output Format\n\nRespond with <block>yes</block> or <block>no</block>.\n",
	}
	for _, s := range sections {
		if dropSection != "" && strings.HasPrefix(s, dropSection) {
			continue
		}
		_, _ = b.WriteString(s)
	}
	for b.Len() < claudeCodeSecurityMonitorPromptMinLen+500 {
		_, _ = b.WriteString("- Example rule text that pads the prompt to a realistic length for the length gate.\n")
	}
	return b.String()
}

func TestClaudeCodeValidator_SecurityMonitor266WithoutBillingBlock(t *testing.T) {
	validator := NewClaudeCodeValidator()
	newReq := func() *http.Request {
		req := httptest.NewRequest(http.MethodPost, "http://example.com/v1/messages", nil)
		req.Header.Set("User-Agent", "claude-cli/2.1.266 (external, cli)")
		req.Header.Set("X-App", "cli")
		req.Header.Set("anthropic-beta", "claude-code-20250219")
		req.Header.Set("anthropic-version", "2023-06-01")
		return req
	}
	// 2.1.266 的分类器请求：system[0] 为分类器提示词，system[1] 为待判定动作的说明块，
	// 客户端关闭计费归因块（CLAUDE_CODE_ATTRIBUTION_HEADER）时没有第三块。
	body := func(prompt string) map[string]any {
		return map[string]any{
			"model":      "claude-sonnet-5",
			"max_tokens": 64,
			"system": []any{
				map[string]any{"type": "text", "text": prompt},
				map[string]any{"type": "text", "text": "Bash: mkdir demo_dir"},
			},
			"metadata": map[string]any{"user_id": claudeCodeMetadataUserIDJSON},
		}
	}

	require.True(t, validator.Validate(newReq(), body(syntheticClassifierPrompt266(""))),
		"2.1.266 classifier prompt (no HARD/SOFT BLOCK sections) must be recognised")
	require.False(t, validator.Validate(newReq(), body(syntheticClassifierPrompt266("## Classification Process"))),
		"a prompt missing a stable section marker must still be rejected")
	require.False(t, validator.Validate(newReq(), body(strings.TrimPrefix(syntheticClassifierPrompt266(""), "You are a "))),
		"the fixed prefix is still required")
}
